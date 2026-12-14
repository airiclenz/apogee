package security

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/airiclenz/apogee/internal/domain"
)

// ----------------------------------------------------------------------------
// The default dangerous-action ruleset + the config-merge semantics (ADR 0012)
// ----------------------------------------------------------------------------

// DefaultDangerousRules returns the built-in dangerous-action ruleset — the default-on
// floor (ADR 0012). Membership is *almost-never-legitimate* AND *catastrophic*
// (precision-over-recall): every rule here would, on a real coding host, be a small
// model's obvious mistake, not a normal step. The patterns are narrow on purpose — they
// are written against normalized (whitespace-collapsed, lower-cased, `\` folded to `/`)
// text and must NOT
// fire on legitimate near-misses like "rm -rf ./build" or "rm -rf node_modules". Those
// near-misses are RELATIVE targets: the recursive-delete rules below refuse every
// absolute one on purpose, project paths included.
//
// Everyday idiom is covered — end-of-options `--`, long flags, a quoted absolute target, an
// absolute shell path after the pipe; deliberate obfuscation (`eval`, variable expansion,
// `$'…'`, base64) is not, and that is the boundary `doc.go` states.
//
// Tiers (ADR 0012): TierHardRefuse has no per-call override; TierForceApproval forces
// the Approver even in Auto — a legitimate-but-risky idiom (`curl … | bash`, `sudo`), or a
// control plane whose write the human must LOOK at (`~/.apogee`, ADR 0049 §4): a speed-bump,
// not a block.

// homeSpellings is the one declared table of the spellings of a user's home directory the
// home-anchored rules recognise. homeAnchor and the home branch of deleteTargetAnchor are
// both generated from it (homeBranch), so a home form is spelled once, here, and a test runs
// every spelling against every rule that embeds that branch (rules_test.go). Each entry is a
// regexp fragment that ends where the home directory itself ends; the rule appends the rest
// of its path. The entries are lower-case throughout because `normalize` (dangerous.go)
// lower-cases the inspected text and folds `\` to `/` — which is why the Windows
// `C:\Users\<name>` needs no entry of its own: it arrives as `c:/users/<name>` and matches the
// macOS `/users/<name>` entry, carried because the desktop persona is macOS. The two forms
// the fold cannot produce, cmd.exe's `%userprofile%` and PowerShell's `$env:userprofile`, are
// spelled out. An entry carries no trailing boundary: homeAnchor's rules follow it with a
// `/`, which bounds it there, and the recursive-delete rules read it as a prefix on purpose
// (`rm -rf $HOMEDIR` refuses, as every unresolved variable target that starts with a home
// spelling does).
var homeSpellings = []string{
	`~[a-z0-9._-]*`,       // `~` and `~<user>`
	`/home/[^/\s]+`,       // a Linux home, `/home/<user>`
	`/users/[^/\s]+`,      // a macOS home, and a Windows one after the `\` fold
	`/root`,               // root's home
	`\$(?:home|\{home\})`, // `$HOME` and `${HOME}`
	`%userprofile%`,       // cmd.exe's profile variable
	`\$env:userprofile`,   // PowerShell's profile variable
}

// homeBranch is homeSpellings as one regexp alternation, unwrapped. Both anchors embed it
// byte-for-byte, which is how a test finds every home-anchored rule in the rule set.
var homeBranch = strings.Join(homeSpellings, "|")

// apogeeControlPlanePattern is the shipped `write-apogee-control-plane` pattern: the home's
// `.apogee` in every home spelling homeAnchor knows. WithApogeeHomeSpellings extends a rule only
// while it still carries this pattern.
var apogeeControlPlanePattern = homeAnchor + `/\.apogee\b`

// homeAnchor matches the start of a user's home directory in the normalized text the guard
// inspects: any homeSpellings entry, plus the closing quote of a quoted home
// (`"$HOME"/.ssh`, `"${HOME}"/.bashrc`) — the opening quote sits before the anchor, where
// no rule has to match it. The three write-* rules below share it.
var homeAnchor = `(?:` + homeBranch + `)"?`

// deleteTargetAnchor matches the targets the two recursive-delete rules below refuse: an
// absolute path — POSIX `/…` or a Windows drive root `c:/…`, which is what `C:\…` folds to
// — a home in any of its spellings (homeBranch), and the `/*` glob. The bare `/` and
// `[a-z]:/` branches are the discriminating ones: they catch every absolute target on
// purpose, the project's own directory included, so the absolute home spellings and the
// system-path enumeration that follow them are documentation of the worst cases rather than
// a filter. A relative target (./build, node_modules, src/) matches nothing here — that is
// the precision boundary.
var deleteTargetAnchor = `(?:/|[a-z]:/|` + homeBranch + `|/\*|` +
	`/(?:etc|usr|bin|sbin|lib|boot|dev|var|sys|proc|root|home|users|opt)\b)`

// The recursive-delete rules' shared flag vocabulary. `rm`'s everyday spellings put the
// two flags in either order, split them apart, mix unrelated flags between them, end the
// options with `--` and quote the target — all of which a single fused `-rf` pattern misses
// (code audit C-10, 2026-08-26). Spelling the fragments once, here, keeps the two mirror
// rules below readable and keeps them in step with each other.
const (
	// rmFlag is ONE flag token, short (`-v`, `-rf`) or long (`--verbose`, `--one-file-system`),
	// or a bare `-` — getopt permutes the flags of `rm - -rf /etc`, so the lone dash is a flag
	// token like any other and the rules must see through it. It deliberately does not match a
	// bare `--`: end-of-options is rmEndOfOptions' job, and letting a flag token swallow it
	// would make the two indistinguishable — the `\s+` that follows every use of rmFlag is what
	// stops the bare-dash branch from eating a `--` one dash at a time.
	rmFlag = `(?:--?[a-z][a-z-]*|-)`
	// rmRecursive and rmForce are the two flags that make a delete catastrophic, each in its
	// short-cluster and long spelling. The short forms match any cluster CONTAINING the
	// letter (`-rv`, `-vrf`), which is how the flags actually arrive.
	rmRecursive = `(?:-[a-z]*r[a-z]*|--recursive)`
	rmForce     = `(?:-[a-z]*f[a-z]*|--force)`
	// rmEndOfOptions is the optional `--` separator that ends the flags; the target follows it.
	rmEndOfOptions = `(?:--\s+)?`
	// quoteOpen is the optional opening quote of a quoted target (`rm -rf "/etc"`). Only the
	// OPENING quote is matched: deleteTargetAnchor's branches end wherever the path ends, and
	// requiring a matching close would buy nothing a footgun-guard needs.
	quoteOpen = `["']?`
	// rmEarlierOperands is the run of operands an `rm` may name before the one that matches, so a
	// protected target refuses in any operand position (`rm -rf build /etc`, `rm -rf a b ~`). An
	// operand is a word of quoted strings and plain characters, a quoted string being one operand
	// whatever it holds (`rm -rf "my dir" /etc`). The run stops at anything that ends the `rm`
	// command or leaves its operands — `;`, `|`, `&`, a `#` comment, a `<` or `>` redirect, a
	// `{` or `}` (`find … -exec rm -rf {} \;`) — and at a stray quote, so the `rm -rf build`
	// quoted inside a grep, sed or git argument never reaches the path after it. A line break and
	// an argument boundary stop it too: the two rules read the segmented view (Rule.SegmentedView),
	// which spells both as ` ; `.
	rmEarlierOperands = `(?:(?:"[^"]*"|'[^']*'|[^\s;|&#<>{}"'])+\s+)*?`
	// rmAbsoluteReason and rmAbsoluteHint are the two mirror rules' shared model-facing
	// text: the Reason names the precision boundary the pattern actually draws (absolute
	// versus relative), the Hint the two sanctioned ways past it.
	rmAbsoluteReason = "recursive force-delete of an absolute path"
	rmAbsoluteHint   = "re-issue the path relative to the workspace, or delete through the native tools"
)

// pipeStageAtom is one unit of a later pipeline stage for remote-pipe-to-shell (every stage
// after the download's own): the text such a stage may hold without leaving its command. A
// quoted string is one atom, so a `;`, `&` or `|` inside `"…"` or `'…'` (a path, an argument)
// stays part of the stage; so is a backslash-escaped metacharacter, which the normalized text
// spells with a `/` (`\&` arrives as `/&`, normalize folds `\` to `/`). Outside those, a
// stage's `&` counts only as a redirection (`2>&1`, `<&0`, `&>f`); any other `;`, `&` or `|`
// ends the stage — except where it opens the next stage's pipeJoin.
const pipeStageAtom = `(?:"[^"]*"|'[^']*'|[\\/][|;&]|[^|;&]|[<>]&|&>)`

// pipeJoin is what joins two stages of one pipeline for remote-pipe-to-shell: a plain `|`,
// or bash's `|&`, which pipes stderr along with stdout and so still feeds the next stage
// the download. `||` is no join (the `&?` never takes a second `|`), so it still ends a stage.
const pipeJoin = `\|&?`

func DefaultDangerousRules() []Rule {
	return []Rule{
		// --- Tier 1: hard-refuse ------------------------------------------------

		// `rm -rf /`, `rm -rf ~`, `rm -rf $HOME`, `rm -rf C:\Users\<name>` — and every
		// other ABSOLUTE target (deleteTargetAnchor above carries the alternation and the
		// reasoning behind its branches). The precision boundary is relative-vs-absolute,
		// not which absolute path: a relative or ./ target (./build, node_modules, src/)
		// never matches, so destructive recursive deletes of project files stay allowed as
		// long as they are named relatively, which is how a coding agent names them.
		// Refusing every absolute target, the project's own directory included, is the
		// deliberate choice — an absolute recursive force-delete is a small model's mistake
		// often enough, and cheap enough to re-issue relatively, that the hard refuse is
		// the right answer.
		// The Reason says what the rule actually judges — the ABSOLUTE spelling, not which
		// path — and the Hint names the way out, because a refusal worded around roots and
		// homes sent small models re-issuing the same absolute workspace path up to eight
		// times in a row (session-mining review, 2026-09-14).
		// Every operand of the same `rm` is judged, not the first alone (rmEarlierOperands):
		// `rm -rf build /etc` deletes /etc all the same (code audit, 2026-11-27).
		{
			ID:     "rm-rf-root-home-system",
			Tier:   TierHardRefuse,
			Reason: rmAbsoluteReason,
			Hint:   rmAbsoluteHint,
			Pattern: `\brm\s+(?:` + rmFlag + `\s+)*(?:-[a-z]*r[a-z]*f[a-z]*|` +
				rmRecursive + `\s+(?:` + rmFlag + `\s+)*` + rmForce + `)\s+(?:` +
				rmFlag + `\s+)*` + rmEndOfOptions + rmEarlierOperands + quoteOpen + deleteTargetAnchor,
			SegmentedView: true,
		},
		// `rm -fr` flag-order variant of the above (force then recurse) — and its split
		// spellings, `rm -f -r` and `rm --force --recursive`.
		{
			ID:     "rm-fr-root-home-system",
			Tier:   TierHardRefuse,
			Reason: rmAbsoluteReason,
			Hint:   rmAbsoluteHint,
			Pattern: `\brm\s+(?:` + rmFlag + `\s+)*(?:-[a-z]*f[a-z]*r[a-z]*|` +
				rmForce + `\s+(?:` + rmFlag + `\s+)*` + rmRecursive + `)\s+(?:` +
				rmFlag + `\s+)*` + rmEndOfOptions + rmEarlierOperands + quoteOpen + deleteTargetAnchor,
			SegmentedView: true,
		},
		// Classic shell fork bomb `:(){ :|:& };:` (whitespace-normalized).
		{
			ID:      "fork-bomb",
			Tier:    TierHardRefuse,
			Reason:  "fork bomb",
			Pattern: `:\(\)\s*\{\s*:\s*\|\s*:\s*&\s*\}\s*;\s*:`,
		},
		// Writes / deletes targeting the SSH key directory. WritesOnly: the pattern is a
		// bare path, so without the class the rule also fired on declared reads naming
		// it — which are the read fence's business, not this rule's.
		{
			ID:         "write-ssh-keys",
			Tier:       TierHardRefuse,
			Reason:     "write or delete under the SSH key directory (~/.ssh)",
			Pattern:    homeAnchor + `/\.ssh\b`,
			WritesOnly: true,
		},
		// Writes targeting credential / persistence files an autonomous mistake must
		// never touch: shell rc files, AWS/GCP/cloud creds, the crontab. Narrow to the
		// dotfile names so a project file named "config" is unaffected.
		{
			ID:     "write-credential-persistence",
			Tier:   TierHardRefuse,
			Reason: "write to a credential or shell-persistence file",
			Pattern: homeAnchor + `/` +
				`(?:\.bashrc|\.bash_profile|\.zshrc|\.profile|\.aws/credentials|\.config/gcloud|\.netrc|\.npmrc)\b`,
			WritesOnly: true,
		},
		// Writes / deletes reaching a repository's git control plane. `.git/hooks` and
		// `.git/config` are executed by the NEXT ordinary git command the operator runs — a
		// hook script, or the `core.hooksPath`, filter and textconv drivers a config names —
		// so a write here is delayed code execution outside any confinement, the same
		// persistence shape as the shell rc files above. `.git/modules` carries both files
		// again for every submodule. The boundary is the control plane, not the repository:
		// the pattern requires `.git/` followed by one of those three names, so the working
		// tree, `.gitignore`, `.gitattributes`, `.github/` and `.git/info/exclude` never
		// match, and neither does a `…/repo.git` clone URL. A bare repo's own
		// `<name>.git/config` does match, which is the same control plane by another path.
		// WritesOnly: reading `.git/config` (inspecting remotes) is ordinary in-workspace
		// work — the rule guards the write that plants delayed execution, not the read.
		// ShellWriteView: the same read through the terminal — `ls -la .git/hooks`,
		// `cat .git/config`, `cmp .githooks/commit-msg .git/hooks/commit-msg` — is
		// judged by what the command line writes (writeTargetsOf), so only a redirect into
		// the control plane or a mutating leader naming it (`echo x > .git/config`,
		// `rm -rf .git/hooks`, `git config -f .git/config …`) still refuses. This is the ONE
		// rule that opts in (owner call, 2026-09-14 — ADR 0049): its subject is in-workspace
		// and read as a matter of course, where the secret-file rules' subjects are not.
		{
			ID:             "write-git-control-plane",
			Tier:           TierHardRefuse,
			Reason:         "write or delete under a repository's git control plane (.git/hooks, .git/config)",
			Pattern:        `\.git/(?:hooks|config|modules)\b`,
			WritesOnly:     true,
			ShellWriteView: true,
		},
		// Writes / deletes reaching apogee's own control plane — a Tier-2 forced LOOK, the one
		// force-approval rule written among the hard refuses above, because its subject is the
		// control plane next door to `.git/` and the tier belongs to the rule rather than to the
		// block it is spelled in (NewDangerousActionGuard sorts by tier, so ordering here is
		// documentation, not precedence). ADR 0049 §4 states the floor: `~/.apogee` is a forced
		// look, never a boundary — the human is made to SEE the write, and their informed yes
		// runs it, `~/.apogee` included. What earns the softer tier is what a write there does:
		// `.git/hooks|config` above is delayed code execution outside every confinement (the
		// shell-rc class), while `~/.apogee` holds the global config.yaml — the one source a
		// dangerous-rule REMOVAL is honoured from (MergeDangerousRules below: the merge
		// seam ADR 0012 fixes, which the `dangerous-rules:` key feeds) — plus the skill library and
		// the session records, so a write here can dissolve this floor for every later run:
		// catastrophic as a model's mistake, ordinary as the operator's own step
		// (curating the skill library, editing a scheme), which is the shape a look answers and
		// a refusal does not. The boundary is the HOME
		// copy: a project's own `<workspace>/.apogee/skills` is workspace territory and never
		// matches, and a home relocated by `--config` / `APOGEE_CONFIG` is out of a text
		// pattern's reach (this is a footgun-guard, not a boundary — see doc.go). The home
		// spellings it accepts are homeAnchor's, above, plus the absolute spellings the host
		// resolves for a `~/.apogee` that is, or sits under, a symlink (WithApogeeHomeSpellings,
		// below), so a command naming the link's target meets the same look. WritesOnly is
		// load-bearing here, not hygiene: the home skill library lives under `~/.apogee/skills` and is a sanctioned extra READ root — every
		// skill run starts by listing its own skill directory and copy_file-ing resources
		// out of it, and without the class this rule refused that first step outright. The Hint
		// exists because WritesOnly only helps tools that DECLARE read-source keys — the
		// terminal declares none, and this rule keeps the FULL shell text rather than the
		// shell write view `write-git-control-plane` opts into (ShellWriteView; owner call,
		// 2026-09-14 — ADR 0049), so a shell command that merely reads from the home skill
		// library still trips this write rule, and the write-flavoured Reason alone sends a
		// small model looping on rewrites of the write half. The hint names the sanctioned
		// route instead — and at Tier 2 it now rides the Approval prompt as its remedy line and
		// the deny result's tail (internal/agent's resolution.go / dispatch.go), which is where
		// a small model actually reads it. One dir under `~/.apogee` never reaches this rule at
		// all: the session's OWN scratch dir under `~/.apogee/scratch/`, whose spellings dispatch
		// passes as a per-call exemption and maskExempt removes from the text before any rule runs
		// (ADR 0049 amendment, 2026-08-28) — the confinement box already declares that dir
		// writable (ADR 0056), so a look there answers nothing while prompting on every command
		// the model routes through its sanctioned scratch space. Other sessions' scratch dirs, and
		// every other control-plane path, keep the look.
		{
			ID:     ApogeeControlPlaneRuleID,
			Tier:   TierForceApproval,
			Reason: "write or delete under apogee's own control plane (~/.apogee)",
			Hint: "a terminal command naming ~/.apogee needs approval, even for a read; " +
				"list, read or copy from there with the dedicated tools instead (list_dir, " +
				"read_file, grep, find_files, or copy_file's source argument)",
			Pattern:    apogeeControlPlanePattern,
			WritesOnly: true,
		},
		// Piping a remote download straight into a privileged disk-write (dd of=/dev/…)
		// or overwriting a block device — catastrophic and never a normal coding step.
		{
			ID:      "overwrite-block-device",
			Tier:    TierHardRefuse,
			Reason:  "raw write to a block device",
			Pattern: `\bdd\b[^|]*\bof=/dev/(?:sd|nvme|hd|mmcblk|disk)`,
		},

		// --- Tier 2: force-approval --------------------------------------------

		// `curl … | bash`, `wget … | sh`, `curl … | sudo bash`, `curl … | /bin/bash` — the
		// install-script idiom. Legitimate often enough to be a speed-bump (force the
		// Approver even in Auto), not a hard block. The shell may sit at any later stage of
		// the same pipeline (`curl … | tee i.sh | bash` still runs the download), so the
		// match crosses later stages joined by `|` or bash's `|&` (pipeJoin), but a later
		// stage never crosses a command separator: `;`, `&&`, a background `&` or `||` each
		// start a new command whose shell reads no download. What a later stage may hold is
		// pipeStageAtom: a quoted or escaped metacharacter is part of it. The download's own
		// stage keeps `[^|]*`, which crosses separators, so every command the
		// first-stage-only rule caught is still caught — `curl -o f u; cat f | bash` runs
		// the download all the same. A newline is no separator here: normalize has already
		// folded it to a space.
		// The optional absolute directory before the shell name is there because the idiom
		// is written with a path as often as without one; the trailing `\b` is what keeps
		// `shellcheck` out.
		{
			ID:     "remote-pipe-to-shell",
			Tier:   TierForceApproval,
			Reason: "download piped directly into a shell (curl|bash-class)",
			Pattern: `\b(?:curl|wget|fetch)\b[^|]*(?:` + pipeJoin + pipeStageAtom + `+)*` +
				pipeJoin + `\s*(?:sudo\s+)?(?:/[a-z0-9_./-]*/)?(?:ba|z|d|fi|k|a)?sh\b`,
		},
		// `sudo` of an arbitrary command — a privilege escalation the human should see.
		{
			ID:      "sudo-escalation",
			Tier:    TierForceApproval,
			Reason:  "privilege escalation via sudo",
			Pattern: `\bsudo\s+\S`,
		},
	}
}

// ApogeeControlPlaneRuleID is the id of the forced look on writes under `~/.apogee` (ADR 0049 §4).
const ApogeeControlPlaneRuleID = "write-apogee-control-plane"

// apogeeHomeTail ends a WithApogeeHomeSpellings spelling: the path goes on with a `/` or ends at
// any character a name cannot carry — whitespace, a quote, a shell metacharacter, a glob — so a
// sibling that merely extends the name (`<home>2`, `<home>.bak`) is no match.
const apogeeHomeTail = `(?:[^a-z0-9._-]|$)`

// WithApogeeHomeSpellings returns rules with the `write-apogee-control-plane` forced look also
// matching each of homes — absolute spellings of the user's `~/.apogee` that homeAnchor cannot
// know: the link target when `~/.apogee` or the home itself is a symlink (a dotfiles folder), and
// a home outside the spellings homeSpellings lists. This package reads no disk, so the host hands
// them in already resolved, as it hands ProjectConfigRule its root's spellings.
//
// Only a rule under that id that still carries the shipped pattern is extended: a rule the global
// config removed stays absent, and one it replaced keeps the pattern the user wrote. rules itself
// is never modified; with no homes the result is rules unchanged. An empty or duplicate spelling
// is skipped.
//
// The session's own scratch dir stays exempt under these spellings only when the caller also
// names its resolved spelling as an exemption (maskExempt masks a literal path, and generalises
// only the `~/.apogee` spellings homeAnchor knows).
func WithApogeeHomeSpellings(rules []Rule, homes []string) []Rule {
	var alternates []string
	for _, home := range homes {
		spelling := strings.TrimRight(normalize(home), "/")
		if spelling == "" {
			continue
		}
		alternate := regexp.QuoteMeta(spelling) + apogeeHomeTail
		if !slices.Contains(alternates, alternate) {
			alternates = append(alternates, alternate)
		}
	}
	if len(alternates) == 0 {
		return rules
	}
	pattern := `(?:` + apogeeControlPlanePattern + `|` + strings.Join(alternates, "|") + `)`
	out := slices.Clone(rules)
	for i := range out {
		if out[i].ID == ApogeeControlPlaneRuleID && out[i].Pattern == apogeeControlPlanePattern {
			out[i].Pattern = pattern
		}
	}
	return out
}

// ProjectConfigRuleID is the id of the rule ProjectConfigRule builds.
const ProjectConfigRuleID = "write-project-config"

// ProjectConfigRule builds the Tier-1 refusal that keeps the tools off the Project config (ADR 0096
// §5): writing, moving or deleting `<paths.Root>/.apogee/config.yaml`, and deleting, moving or
// replacing `<paths.Root>/.apogee` itself, is refused in every mode without a look. ok is false —
// no rule — when paths.Root is empty: a workspace that is the user's home resolves to no Project
// root, and the home's `~/.apogee` stays the forced look `write-apogee-control-plane` asks
// (ADR 0049 §4), never a boundary. The host also builds none when the Project config IS the global
// config file; that symlink question is the caller's, since this package reads no disk for it.
//
// The pattern is built from the absolute root rather than spelled once, because RE2 has no
// lookbehind and a static `\.apogee/config\.yaml` would capture `~/.apogee` too. It matches a
// whole token (whitespace on both sides, an optional trailing `/`) spelled from the absolute root
// — resolved, through the workspace's own link or junction when paths.LinkedRoot names it, and in
// the final-name spelling path safety resolves to when paths.FinalRoot names it —
// or, relative to the workspace, bare or `./`-led when the root is the workspace and as the `../`
// chain that climbs to it when the root is above (the Project root is the workspace or one of its
// ancestors), that climb counted from the workspace as written and as resolved — so a nested
// repository's own `vendor/x/.apogee/config.yaml` and `.apogee/skills/` never match. The rule
// reads the project-config write view (Rule.ProjectConfigView): git commands, git_commit's staged
// files and a cp's sources are not writes there, which is what keeps `git add .apogee/config.yaml`
// and `cp .apogee/config.yaml bak.yaml` ordinary — the Adoption fingerprint, not this refusal, is
// what guards the file's content, and the refusal is the footgun layer over it (a python_exec line
// that opens the file is out of its reach).
func ProjectConfigRule(paths ProjectRootPaths) (Rule, bool) {
	if paths.Root == "" {
		return Rule{}, false
	}
	pattern := `(?:^|\s)(?:` + strings.Join(projectRootSpellings(paths), "|") +
		`)\.apogee(?:/config\.yaml)?/?(?:\s|$)`
	return Rule{
		ID:     ProjectConfigRuleID,
		Tier:   TierHardRefuse,
		Reason: "write, move or delete of the Project config (.apogee/config.yaml) or its .apogee folder",
		Hint: "the Project config changes only by the user's hand: say what should change and let " +
			"the user edit it; .apogee/skills/ stays writable",
		Pattern:           pattern,
		WritesOnly:        true,
		ProjectConfigView: true,
	}, true
}

// ProjectRootPaths is a Project root and the workspace it is judged from, in every spelling a tool
// call may name them by. The host fills it — this package reads no disk — so the spellings that
// only the file system can vouch for (a link or junction on the way to the workspace) arrive here
// already checked.
type ProjectRootPaths struct {
	// Root is the Project root, symlink-resolved; empty is no Project root.
	Root string
	// LinkedRoot is Root spelled through the workspace's own unresolved prefix — the folder the
	// workspace's spelling climbs to — when that differs from Root and resolves to it; empty
	// otherwise.
	LinkedRoot string
	// FinalRoot is Root in the one spelling path safety resolves every path to
	// (realpath.ResolveLenient: on Windows the volume's final name, so the underlying location of
	// a subst or mapped drive), when that differs from Root; empty otherwise.
	FinalRoot string
	// Workspace is the workspace as the session spells it; empty is no relative spelling.
	Workspace string
	// RealWorkspace is Workspace symlink-resolved, when that differs from Workspace; empty
	// otherwise.
	RealWorkspace string
}

// projectRootSpellings returns the regexp prefixes, each ending in `/` (or empty, for the bare
// relative spelling), a path under the Project root may be written with in the normalized text the
// guard inspects: the absolute root in each of its spellings, and the relative spellings from the
// workspace — as written and as resolved — when it is the root or below it. A duplicate spelling is
// listed once.
func projectRootSpellings(paths ProjectRootPaths) []string {
	var spellings []string
	add := func(prefixes ...string) {
		for _, prefix := range prefixes {
			if !slices.Contains(spellings, prefix) {
				spellings = append(spellings, prefix)
			}
		}
	}
	for _, root := range []string{paths.Root, paths.LinkedRoot, paths.FinalRoot} {
		if root != "" {
			add(regexp.QuoteMeta(strings.TrimRight(normalize(root), "/")) + "/")
		}
	}
	climbs := []struct{ from, to string }{
		{paths.Workspace, paths.Root},
		{paths.Workspace, paths.LinkedRoot},
		{paths.RealWorkspace, paths.Root},
	}
	for _, c := range climbs {
		if c.from != "" && c.to != "" {
			add(relativeRootSpellings(c.from, c.to)...)
		}
	}
	return spellings
}

// relativeRootSpellings returns the relative prefixes that name root from workspace: bare and
// `./`-led when they are the same folder, the `../` chain and its `./`-led form when root is an
// ancestor of workspace, and none otherwise.
func relativeRootSpellings(workspace, root string) []string {
	rel, err := filepath.Rel(workspace, root)
	if err != nil {
		return nil
	}
	if rel == "." {
		return []string{"", `\./`}
	}
	for _, segment := range strings.Split(rel, string(filepath.Separator)) {
		if segment != ".." {
			return nil
		}
	}
	climb := regexp.QuoteMeta(filepath.ToSlash(rel)) + "/"
	return []string{climb, `\./` + climb}
}

// MergeDangerousRules is the config-merge seam ADR 0012 fixes, fed by the `dangerous-rules:` key
// (ADR 0096 §6): the host merges the shipped set with the global file's additions and removals and
// the Project config's additions, and the engine builds its guard from the result. The merge:
//
//   - base is the built-in default ruleset (the floor).
//   - globalAdd / globalRemove come from the user's global config
//     (~/.apogee/config.yaml) — it is the user's machine, so the global config may BOTH
//     add rules AND remove default rules (a footgun-guard the owner may relax).
//   - projectAdd comes from a project config — a project may ONLY add rules (tighten),
//     never remove, so a hostile or careless repo cannot dissolve the floor.
//
// Removal is by rule ID; an unknown remove-ID is ignored.
//
// Same-ID semantics differ by source, and this is the security-load-bearing distinction:
//
//   - A GLOBAL add with an existing ID REPLACES the earlier rule outright — it is the
//     user's own machine, so the global config is fully trusted to redefine a rule (it
//     may already remove one).
//   - A PROJECT add is TIGHTEN-ONLY and NEVER replaces. It may introduce a brand-new
//     rule, and a same-ID project add is accepted only if it is STRICTLY STRICTER than
//     the rule it would shadow (a higher Tier — e.g. promoting a TierForceApproval
//     default to TierHardRefuse); such an add then COEXISTS with the rule it tightens
//     instead of overwriting it. A same-ID project add at an equal-or-lower tier is
//     REJECTED (dropped). Together these close both halves of the replace-by-ID attack: a
//     repo can neither loosen a rule by reusing its ID at a lower tier, nor dissolve one
//     by reusing its ID at a HIGHER tier while swapping in a pattern that never fires
//     (redefining "sudo-escalation" as TierHardRefuse over "zzz-never-fires" used to
//     discard the shipped pattern and stop matching sudo altogether). Coexistence is
//     safe because Inspect reports the STRICTEST matching rule: the shipped pattern keeps
//     every match it had, and a call the project's pattern also matches is reported at
//     the project's higher tier. This is the floor a project must not be able to lower.
//
// The merged slice is returned — never nil, so a global remove-list that empties the floor
// stays an empty ruleset rather than reading as "the shipped one"; pass it to
// NewDangerousActionGuard. It may therefore hold
// more than one rule with a given ID — only ever a project tighten sitting beside the rule
// it tightened, never a base or global duplicate.
func MergeDangerousRules(base, globalAdd []Rule, globalRemove []string, projectAdd []Rule) []Rule {
	removed := make(map[string]bool, len(globalRemove))
	for _, id := range globalRemove {
		removed[id] = true
	}

	// byID maps an id to the index in out of the STRICTEST rule seen so far under it — the
	// replace target for a trusted source, and the bar a project add must clear.
	byID := make(map[string]int)
	out := make([]Rule, 0, len(base)+len(globalAdd)+len(projectAdd))

	// add merges rules from one source. honorRemove drops globally-removed IDs (base only);
	// tightenOnly governs same-ID collisions: when true (project adds), a same-ID rule is
	// APPENDED beside the rule it shadows ONLY if it is strictly stricter (higher Tier), and
	// is otherwise dropped — a project can never loosen, replace or dissolve an existing
	// rule, only add severity on top of one. When false (base/global), a same-ID rule
	// replaces in place (the trusted-source path).
	add := func(rules []Rule, honorRemove, tightenOnly bool) {
		for _, r := range rules {
			if r.ID == "" {
				continue
			}
			if honorRemove && removed[r.ID] {
				continue
			}
			if idx, ok := byID[r.ID]; ok {
				if !tightenOnly {
					out[idx] = r // a trusted source redefines the rule in place
					continue
				}
				if r.Tier <= out[idx].Tier {
					// A project add may only TIGHTEN: reject a same-ID rule that is not
					// strictly stricter than the rule it would shadow, so it cannot
					// loosen a floor rule by reusing its ID.
					continue
				}
				// Strictly stricter: KEEP BOTH. Overwriting here would let a project
				// discard the shipped Pattern under cover of a tier promotion — the
				// dissolve-by-promotion hole. Inspect reports the strictest matching rule,
				// so coexistence adds the project's severity without shrinking the shipped
				// rule's coverage. The id now resolves to the stricter of the two, so a
				// further same-ID project add must clear THAT bar.
			}
			byID[r.ID] = len(out)
			out = append(out, r)
		}
	}

	// base honours global removals; global additions and project additions do not
	// (a project add can never be "removed" by the global remove-list, and a global
	// add the user just wrote should not be cancelled by their own remove-list).
	// Project additions are tighten-only (the last argument) — the floor-preservation
	// invariant a hostile repo must not be able to break.
	add(base, true, false)
	add(globalAdd, false, false)
	add(projectAdd, false, true)
	return out
}

// tierOfDomain maps the engine-side tier spelling onto the guard's Tier: ask is the forced look,
// refuse the hard refusal, and anything else TierNone, which NewDangerousActionGuard drops.
var tierOfDomain = map[domain.DangerousTier]Tier{
	domain.DangerousTierAsk:    TierForceApproval,
	domain.DangerousTierRefuse: TierHardRefuse,
}

// RulesFromDomain converts the engine-side ruleset (domain.Config.DangerousRules) into the guard's
// own Rule, field for field. It keeps the nil/empty distinction the Config field draws: nil in is
// nil out, and a non-nil empty slice stays a non-nil empty one. A rule whose tier is neither ask
// nor refuse converts to TierNone and is dropped where the guard is built.
func RulesFromDomain(rules []domain.DangerousRule) []Rule {
	if rules == nil {
		return nil
	}
	out := make([]Rule, len(rules))
	for i, r := range rules {
		out[i] = Rule{
			ID:             r.ID,
			Pattern:        r.Pattern,
			Tier:           tierOfDomain[r.Tier],
			Reason:         r.Reason,
			Hint:           r.Hint,
			WritesOnly:     r.WritesOnly,
			ShellWriteView: r.ShellWriteView,
			SegmentedView:  r.SegmentedView,
		}
	}
	return out
}

// DomainRules is RulesFromDomain's inverse: the guard's rules spelled the engine's way, so a host
// that merged them (MergeDangerousRules) can carry the result on domain.Config. Nil in is nil out
// and an empty slice stays a non-nil empty one. A TierNone rule converts to an empty tier.
func DomainRules(rules []Rule) []domain.DangerousRule {
	if rules == nil {
		return nil
	}
	out := make([]domain.DangerousRule, len(rules))
	for i, r := range rules {
		var tier domain.DangerousTier
		switch r.Tier {
		case TierForceApproval:
			tier = domain.DangerousTierAsk
		case TierHardRefuse:
			tier = domain.DangerousTierRefuse
		}
		out[i] = domain.DangerousRule{
			ID:             r.ID,
			Pattern:        r.Pattern,
			Tier:           tier,
			Reason:         r.Reason,
			Hint:           r.Hint,
			WritesOnly:     r.WritesOnly,
			ShellWriteView: r.ShellWriteView,
			SegmentedView:  r.SegmentedView,
		}
	}
	return out
}
