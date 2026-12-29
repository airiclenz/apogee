package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"net/url"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/mcp"
	"github.com/airiclenz/apogee/internal/platform"
	"github.com/airiclenz/apogee/internal/processing"
	"github.com/airiclenz/apogee/internal/profiles"
	"github.com/airiclenz/apogee/internal/prompt"
	"github.com/airiclenz/apogee/internal/scheme"
	"github.com/airiclenz/apogee/internal/tools"
	"gopkg.in/yaml.v3"
)

// ----------------------------------------------------------------------------
// Config precedence (phase-2 detail plan §4 P2.5: flag > env > file > default)
// ----------------------------------------------------------------------------

// The settable upstream/autonomy values resolve from four sources, highest priority
// first: an explicitly-set command-line flag, then an APOGEE_* environment variable,
// then the config file (<apogee-home>/config.yaml), then the built-in default. There is no
// carrier between those sources and the [Options] the composition root builds everything from:
// each source is applied straight onto that struct, lowest priority first, so applying them in
// order IS the precedence rule (ResolveOptions). The sources are injected — a parsed file, a
// getenv, a flag set — so the rule stays table-testable without cobra, an environment, or a real
// file (the P2.5 acceptance).

// PresentSettings is the resolved `present:` block (ADR 0019), in the form the composition root
// turns into the host-side mechanisms themselves (wire.go's presentationRungs).
//
// It is one struct rather than four fields on [Options] because the four describe ONE subsystem
// and travel together — from the on-disk block, through resolution, to the wire that builds the
// ladder out of them. Nothing in here can switch presentation off: rung 0, the transcript line
// carrying the path, needs no configuration and is never skipped. These keys only change WHICH
// mechanism above it carries the document.
type PresentSettings struct {
	// autoOpen gates rungs 1 and 3 — handing the document to a desktop application, on a LOCAL
	// session. Default true. False wires no opener at all, which covers the command override too:
	// present.command says which application shows a document, not whether one is opened.
	AutoOpen bool
	// command is the present.command template (e.g. `zed {path}`), which replaces the built-in OS
	// opener on every OS. Empty ⇒ the per-OS default (open / start / xdg-open).
	Command string
	// commandOnModelDocuments is the opt-in that lets a configured command run on a document the
	// MODEL named — the only path on which present.command becomes execution of a model-chosen
	// argument (`sh {path}` over a file the model just wrote). Default FALSE, unlike auto-open:
	// absent means the ladder degrades to the transcript rung rather than launching the command,
	// and says so. It changes nothing when no command is configured — rung 1's OS opener hands a
	// document to its associated application either way.
	CommandOnModelDocuments bool
	// port is the TCP port the doc server (rung 2) binds. Default 0 ⇒ an ephemeral port, which
	// costs nothing: the URL is printed fresh per presentation, so a stable port buys the user
	// nothing to remember.
	Port int
	// host overrides the address the served URL advertises. Empty ⇒ present.AdvertiseHost's own
	// chain ($SSH_CONNECTION's server IP, then an outbound-dial probe, then loopback). It is the
	// fallback for topologies SSH cannot describe rather than a true override — SSH_CONNECTION,
	// when present, is a live and verified-routable address and still wins (see AdvertiseHost).
	Host string
}

// validate rejects a present block that cannot be honoured. The port is the only checkable key:
// a command template is a statement about the user's own machine (an unresolvable program is a
// fail-visible opener error at presentation time, ADR 0019 §4 — not a startup error), and the
// host is a display string this process cannot verify. An out-of-range port, by contrast, would
// fail deep inside the first presentation, where all the user sees is a degraded rung — so it is
// caught here, where the message can name the key that is wrong.
func (p PresentSettings) Validate() error {
	if p.Port < 0 || p.Port > 65535 {
		return fmt.Errorf("apogee: invalid present.port %d: want a TCP port in 0-65535 "+
			"(0 — the default — takes an ephemeral port)", p.Port)
	}
	return nil
}

// PromptSource is one configured system prompt (ADR 0023) as the user wrote it: the template
// inline (text) or the path of a file holding it (file). The two are mutually exclusive
// spellings of one prompt — a level that sets both is a startup error (validate below) — and a
// source with neither set configures no prompt.
type PromptSource struct {
	Text string
	File string
}

// SystemPromptLayer is one entry of `system-prompt-layers:` (ADR 0067) as the user wrote it: a
// fragment of standing instruction, inline (text) or in a file (file). It is deliberately NOT a
// PromptSource: a source is a RUNG of the prompt ladder — one of the candidates whole-entry
// replacement chooses between — while a layer is never chosen, it is appended to whichever rung
// won. Sharing the type would invite the two to be selected alike.
//
// A layer states exactly one of the two spellings; zero or both is a startup error (validate
// below), because a layer is opt-in prose the user asked to be sent, and an entry that says
// nothing is a YAML slip rather than a deliberate blank.
type SystemPromptLayer struct {
	Text string
	File string
}

// SystemPromptSettings is the resolved system-prompt block (ADR 0023): the global prompt plus
// the per-model overrides, keyed by the RESOLVED model name (the label the Library files its
// observations under too). It is one struct rather than three fields on [Options] for the same reason
// PresentSettings is: the keys describe ONE subsystem and travel together, from the on-disk block
// through resolution to the composition root, where ResolveSystemPrompt collapses them into the
// single template domain.Config carries.
//
// Selection is WHOLE-ENTRY replacement: an entry whose key is this session's model replaces the
// global prompt entirely, so a per-model `system-prompt-file` does not inherit a global
// `system-prompt-text`. An entry naming any other model is inert — the `unconfined-hosts`
// posture: it describes a machine/model this run is not, so it is never selected and its file is
// never read (it may only exist elsewhere).
//
// Layers are the one part that does not take part in that selection: whatever the ladder settled
// on, the enabled layers are APPENDED to it in listed order (ADR 0067). They are not a rung, so
// they never stand in for a missing prompt and never suppress the embedded default.
type SystemPromptSettings struct {
	Global PromptSource
	Models map[string]PromptSource
	Layers []SystemPromptLayer
}

// Clone returns s with its per-model map and its layer list copied, so the copy shares no backing
// storage with s. A nil map or list stays nil.
func (s SystemPromptSettings) Clone() SystemPromptSettings {
	s.Models = maps.Clone(s.Models)
	s.Layers = slices.Clone(s.Layers)
	return s
}

// validate rejects a system-prompt block that is structurally impossible, at EVERY level —
// including entries this host will never select. Setting both spellings at one level is a
// contradiction (which prompt was meant?), and an entry setting neither is far more likely a YAML
// indentation slip than a deliberate "this model gets nothing"; both are machine-independent
// defects in the file itself, so they are caught at config time where the message can name the key.
//
// What is deliberately NOT checked here: whether a file reads, and whether a template's
// placeholders are known. Those are properties of the SELECTED source only (ResolveSystemPrompt),
// because a non-matching per-model entry may name a file that exists on another machine — refusing
// to start over it would make one global config unusable everywhere else.
//
// The entries are walked in sorted order so the entry a message names is the same one on every
// run, rather than whichever the map happened to yield first. The layers need no such ordering —
// the list is already the order the file states them in, and their index is how a message names
// them (ADR 0067).
func (sp SystemPromptSettings) Validate() error {
	if sp.Global.Text != "" && sp.Global.File != "" {
		return errors.New("apogee: system-prompt-text and system-prompt-file are both set: " +
			"they are two spellings of one prompt — keep the inline text or the file, not both")
	}
	for _, model := range slices.Sorted(maps.Keys(sp.Models)) {
		src := sp.Models[model]
		switch {
		case src.Text != "" && src.File != "":
			return fmt.Errorf("apogee: system-prompt-models[%q] sets both system-prompt-text and "+
				"system-prompt-file: keep the inline text or the file, not both", model)
		case src.Text == "" && src.File == "":
			return fmt.Errorf("apogee: system-prompt-models[%q] sets neither system-prompt-text nor "+
				"system-prompt-file: give the entry a prompt, or remove it", model)
		}
	}
	// The layers face the same structural question, named by POSITION rather than by key: the list
	// has no names to quote, and the index is what a reader counts down the file to find.
	for i, layer := range sp.Layers {
		switch {
		case layer.Text != "" && layer.File != "":
			return fmt.Errorf("apogee: system-prompt-layers[%d] sets both text and file: keep the "+
				"inline text or the file, not both", i)
		case layer.Text == "" && layer.File == "":
			return fmt.Errorf("apogee: system-prompt-layers[%d] sets neither text nor file: give the "+
				"layer a prompt, or remove it", i)
		}
	}
	return nil
}

// defaultContextFileName is the ONE name the `context-files:` block looks for when the config
// names none: the cross-tool agent guide a repo already keeps for other agents. It is the whole
// reason the feature needs no configuration in the common case.
const defaultContextFileName = "AGENTS.md"

// contextFilesSettings is the `context-files:` block as the file states it: whether workspace
// context files are folded into the standing system content at all, and which names are looked for
// in the workspace root, in inclusion order. It is one struct rather than two fields for the same
// reason PresentSettings is — the keys describe ONE subsystem and travel together — but it is the
// one such block that does NOT land on [Options] whole: resolved() collapses it into the single
// name list domain.Config carries, which is all the composition root has a use for. It stays a
// struct because the two keys are also what validate() has to see, off-switch included.
//
// The list is an INCLUSION set, not a priority chain — every listed name that EXISTS is included —
// and whether any of them exists is deliberately not a config-time question: discovery is the
// feature, and the default name will not exist in every repo.
type contextFilesSettings struct {
	// enable is the block's off-switch, default TRUE: a repo carrying an AGENTS.md is picked up
	// with nothing configured, and `enable: false` opts out.
	enable bool
	// names are the workspace-relative names to look for, in inclusion order. Default the one
	// AGENTS.md; an explicitly EMPTY list means "no names", which is the other way to switch the
	// feature off.
	names []string
}

// defaultContextFilesSettings is the resolved block with nothing configured: on, looking for the
// one default name.
func defaultContextFilesSettings() contextFilesSettings {
	return contextFilesSettings{enable: true, names: []string{defaultContextFileName}}
}

// validate rejects a name the workspace lookup must never be handed, at config time where the
// message can name the key that is wrong: an empty entry, a name that is not workspace-relative,
// one that climbs out of the workspace with "..", and one listed twice (which would fold the same
// file into the prompt twice — always a mistake, never an intent).
//
// It runs whatever `enable` says: a bad name is a defect in the FILE, and a block that is off
// today gets switched on months later — by which time the typo has lost its context. This is the
// SystemPromptSettings.Validate posture (every level is checked, including entries this run will
// never select).
//
// What is deliberately NOT checked: whether any named file EXISTS. Discovery is the feature — a
// missing name is skipped silently by the engine's loader, because one global config is expected
// to travel across repos that carry different files (or none).
//
// Every check is MACHINE-INDEPENDENT (ADR 0023 §3's posture): the same config file is refused on
// every OS, so a Windows-shaped escape (`..\x`, a `C:` drive prefix, a leading `\`) is named on
// Linux too rather than lying dormant until the file travels. The rule itself is domain's
// (workspacename.go) — the same one the engine's construction-time gate applies, so a name refused
// here is refused there and the two cannot drift apart.
func (cf contextFilesSettings) validate() error {
	seen := make(map[string]struct{}, len(cf.names))
	for _, name := range cf.names {
		if strings.TrimSpace(name) == "" {
			return errors.New("apogee: context-files.names: an entry is empty — name a file to look " +
				"for in the workspace root, or remove the entry")
		}
		if !domain.IsWorkspaceRelative(name) {
			return fmt.Errorf("apogee: context-files.names: %q is not workspace-relative: the names are "+
				"looked up in the workspace root, so give a plain name like %q", name, defaultContextFileName)
		}
		if domain.EscapesWorkspace(name) {
			return fmt.Errorf("apogee: context-files.names: %q climbs out of the workspace: context files "+
				"are read from the workspace only (a standing prompt from elsewhere is system-prompt-file)", name)
		}
		// The duplicate check compares NORMAL FORMS, so "AGENTS.md" and "./AGENTS.md" are one name.
		cleaned := domain.CleanWorkspaceName(name)
		if _, dup := seen[cleaned]; dup {
			return fmt.Errorf("apogee: context-files.names: %q is listed twice: each name is included "+
				"once, in list order", name)
		}
		seen[cleaned] = struct{}{}
	}
	return nil
}

// resolved collapses the block into the list domain.Config.ContextFiles carries: nil — the feature
// off — when the switch is off or the list resolved empty, and otherwise the names in list order.
// The two spellings of "off" are deliberately one value downstream: the engine's contract is that
// an empty list IS the feature being off, so nothing below has to know which spelling was used.
func (cf contextFilesSettings) resolved() []string {
	if !cf.enable || len(cf.names) == 0 {
		return nil
	}
	return cf.names
}

// SessionSettings is the resolved `sessions:` block — the retention policy the session store is
// swept against, and who else may watch it: the other homes this apogee watches and the group its
// session files are shared with. It is one struct rather than loose fields on [Options] for
// [domain.UIPrefs]' reason: the keys describe ONE subsystem and travel together, from the on-disk
// block through resolution to whichever Driver reads them.
//
// The two retention keys are OFF at their zero value, and off is the shipped default: a session store that never
// forgets is what apogee has always done, so neither key changes anything for a config that does not
// name it. The two are also INDEPENDENT rules rather than one policy with two spellings — an age cut
// and a count cut answer different questions ("how long is this worth keeping" and "how many is too
// many"), so naming one says nothing about the other and a store may be swept by either, both, or
// neither.
type SessionSettings struct {
	// maxAge is how old a session record may get before a sweep discards it, as time.ParseDuration
	// spells one (`720h`, `30m`). Zero — the default, and what an absent key resolves to — turns the
	// age rule off entirely: no record is ever too old. It is resolved to a DURATION here, the
	// posture ui.stall-after takes, because every consumer wants a duration and nothing downstream
	// would gain from a second parse of the same text.
	MaxAge time.Duration
	// maxCount is how many session records a sweep may leave standing, newest first. Zero — the
	// default, and what an absent key resolves to — turns the count rule off entirely: no number of
	// records is too many.
	MaxCount int
	// unparsedMaxAge is a `max-age:` value time.ParseDuration could make nothing of, kept as it was
	// written so Validate can name the text the human typed rather than the value it failed to
	// become. Empty on every config that resolves — including one that never named the key — because
	// the yaml seam applies no judgement of its own (toSessionSettings) and Validate is the one place
	// a sessions block is refused.
	unparsedMaxAge string
	// WatchHomes are the OTHER apogee homes whose live sessions this one may watch, read-only, in
	// the order `sessions.watch-homes:` lists them — each a label the session browser tags its rows
	// with and the absolute path of the home. Empty, the default, watches only this apogee's own
	// home. A watched home is never resumable and is never written to.
	WatchHomes []WatchHome
	// ShareGroup is the group name — or numeric gid — `sessions.share-group:` names: the group this
	// apogee's session files are made readable by, so its members can watch them. Empty, the
	// default, keeps every session file the owner's alone. It is carried as written; whether this
	// machine has the group and the user is in it is ValidateHost's question, asked at startup.
	ShareGroup string
}

// Clone returns s with its watched-home list copied, so the copy shares no backing array with s.
// A nil list stays nil.
func (s SessionSettings) Clone() SessionSettings {
	s.WatchHomes = slices.Clone(s.WatchHomes)
	return s
}

// WatchHome is one entry of `sessions.watch-homes:` — a label and the absolute path of an apogee
// home other than this process's own.
type WatchHome struct {
	// Label names the home where its sessions are listed (`· <label>` in the session browser).
	Label string
	// Path is the home's absolute path — the directory another apogee keeps its sessions under.
	Path string
}

// defaultSessionSettings is the resolved `sessions:` block with nothing configured: both rules off,
// which is a store that keeps everything. The off-state is a true ZERO — a sweep asked for it does
// nothing and removes nothing — so the block costs a config that leaves it alone exactly nothing.
func defaultSessionSettings() SessionSettings { return SessionSettings{} }

// Validate rejects a `sessions:` block whose age is not a length of time to keep a record for, or
// whose count is not a number of records to keep. Catching them here makes a typo a startup error
// that names the key; left to the sweep they would silently resolve to "off" and the user would be
// left wondering why their retention policy did nothing — and, unlike a cosmetic key, a retention
// policy that quietly did nothing is only discovered by the disk filling up.
//
// It also refuses a `watch-homes:` entry with no label, a label two entries share, or a path that
// is not absolute: defects in the FILE, whatever machine reads it. What only this machine can
// answer — whether a path is this apogee's own home, whether the share group exists and the user
// is in it — is ValidateHost's.
func (s SessionSettings) Validate() error {
	if err := validateWatchHomes(s.WatchHomes); err != nil {
		return err
	}
	if s.unparsedMaxAge != "" {
		return fmt.Errorf("apogee: invalid sessions.max-age %q: want a length of time like 720h or 30m, "+
			"or 0 to keep sessions for ever", s.unparsedMaxAge)
	}
	if s.MaxAge < 0 {
		return fmt.Errorf("apogee: invalid sessions.max-age %s: want 0 or more, where 0 keeps sessions "+
			"for ever", s.MaxAge)
	}
	if s.MaxCount < 0 {
		return fmt.Errorf("apogee: invalid sessions.max-count %d: want 0 or more, where 0 keeps every "+
			"session", s.MaxCount)
	}
	return nil
}

// validateWatchHomes is Validate's judgement of the `watch-homes:` entries: each needs a label, no
// two may share one — the label is how a watched row says which home it came from — and each path
// must be absolute, because a relative one would be read against whatever directory apogee happened
// to start in.
func validateWatchHomes(homes []WatchHome) error {
	seen := make(map[string]bool, len(homes))
	for _, h := range homes {
		if h.Label == "" {
			return fmt.Errorf("apogee: invalid sessions.watch-homes entry %q: want a non-empty label "+
				"naming the home", h.Path)
		}
		if seen[h.Label] {
			return fmt.Errorf("apogee: invalid sessions.watch-homes label %q: it names two homes; "+
				"want each label once", h.Label)
		}
		seen[h.Label] = true
		if !filepath.IsAbs(h.Path) {
			return fmt.Errorf("apogee: invalid sessions.watch-homes.%s %q: want the absolute path of "+
				"another apogee home", h.Label, h.Path)
		}
	}
	return nil
}

// ValidateHost refuses what only this machine can judge about a `sessions:` block that Validate
// has already accepted: a `watch-homes:` path that is this process's own apogee home (ownHome; ""
// when it could not be resolved, which skips that check — resolveRoots reports the failure), and a
// `share-group:` this machine cannot honour (ResolveShareGroup). Each refusal is a startup error
// naming the key and the value.
func (s SessionSettings) ValidateHost(ownHome string) error {
	if ownHome != "" {
		for _, h := range s.WatchHomes {
			if samePath(h.Path, ownHome) {
				return fmt.Errorf("apogee: invalid sessions.watch-homes.%s %q: that is this apogee's own "+
					"home, whose sessions are listed already; want another user's home", h.Label, h.Path)
			}
		}
	}
	if s.ShareGroup != "" {
		if _, err := ResolveShareGroup(s.ShareGroup); err != nil {
			return err
		}
	}
	return nil
}

// samePath says whether two absolute paths name one directory: equal once cleaned, or one folder
// by file identity (os.SameFile), whatever symbolic links or Windows NTFS junctions either passes
// through. A path that does not exist is compared as written.
func samePath(a, b string) bool {
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	return sameFileIdentity(a, b)
}

// ResolveShareGroup answers the gid `sessions.share-group:` names on this machine, or the startup
// error that names the key and the value: a group that does not exist, one the user is not a
// member of, or any group at all on Windows, whose files carry no POSIX group.
func ResolveShareGroup(group string) (int, error) {
	return resolveShareGroup(group, runtime.GOOS, user.LookupGroup, os.Getgroups, os.Getegid())
}

// resolveShareGroup is ResolveShareGroup with the machine injected: the OS, the group-name lookup,
// the supplementary groups and the effective gid. A numeric value is taken as the gid itself, with
// no lookup, so a group a directory service holds can still be named: release builds are
// CGO_ENABLED=0, and the pure-Go lookup reads /etc/group alone. Membership is the gid being the
// process's effective gid or one of its supplementary groups (os.Getgroups) — the groups a file
// it creates may be handed to.
func resolveShareGroup(group, goos string, lookup func(string) (*user.Group, error),
	groups func() ([]int, error), egid int) (int, error) {
	if goos == "windows" {
		return 0, fmt.Errorf("apogee: invalid sessions.share-group %q: Windows files have no POSIX group, "+
			"so sessions cannot be shared through one; remove the key", group)
	}
	gid, err := strconv.Atoi(group)
	if err != nil {
		found, lookupErr := lookup(group)
		if lookupErr != nil {
			return 0, fmt.Errorf("apogee: invalid sessions.share-group %q: no group of that name in "+
				"/etc/group (apogee looks group names up there only; write the numeric gid for a group "+
				"another directory holds)", group)
		}
		if gid, err = strconv.Atoi(found.Gid); err != nil {
			return 0, fmt.Errorf("apogee: invalid sessions.share-group %q: its gid %q is not a number",
				group, found.Gid)
		}
	}
	if gid < 0 {
		return 0, fmt.Errorf("apogee: invalid sessions.share-group %q: want a group name or a gid of "+
			"0 or more", group)
	}
	member, err := groups()
	if err != nil {
		return 0, fmt.Errorf("apogee: invalid sessions.share-group %q: read this process's groups: %w",
			group, err)
	}
	if gid != egid && !slices.Contains(member, gid) {
		return 0, fmt.Errorf("apogee: invalid sessions.share-group %q: you are not a member of that "+
			"group (gid %d); want a group you belong to", group, gid)
	}
	return gid, nil
}

// The hand-written file projections: resolution's file pass (Key.fromFile) for every registry row
// that carries no field (keyfield.go) — the structured and list rows whose value is more than one
// typed copy, and the keys that share a carrier. Each is named here, beside the fileConfig shape
// it reads, and referenced from its row, so the compiler still checks every projection and the row
// stays the one place that says how its key travels.
//
// None of these keys has a variable or a flag: a list that names MACHINES, a host acknowledgement
// or a per-model block is a config act rather than an invocation one. What the rows do NOT carry is
// the raw startup overrides (`--endpoint`, `APOGEE_ENDPOINT`, `APOGEE_API_KEY`, `--model`,
// `APOGEE_MODEL`): since ADR 0036 those name no config key at all — they build or overlay a startup
// server entry — so they are resolved on their own, off the registry (startupOverrideSources). And
// confine-to-workspace's row carries the file's own value only: the EFFECTIVE one also depends on
// whether a Host acknowledgement names this machine, which needs the host identity — a fact no row
// holds, so that collapse stays in ResolveOptions (resolveConfineToWorkspace).

// fileServers projects the `servers:` list. File-only: the list names MACHINES, which is a config
// act rather than an invocation one — its invocation-settable neighbour is the `server:` pointer.
func fileServers(o *Options, fc fileConfig) error {
	o.Servers = nil
	if len(fc.Servers) > 0 {
		o.Servers = fc.Servers
	}
	return nil
}

// fileSubAgentsServer projects `sub-agents-server:`. File-only, unlike the `server:` pointer: which
// machine takes the DELEGATIONS is a config act — `/sub-agents-server` records the choice back into
// the file — not something one invocation overrides, so the key has neither a variable nor a flag.
func fileSubAgentsServer(o *Options, fc fileConfig) error {
	o.SubAgentsServer = fc.SubAgentsServer
	return nil
}

// fileUnconfinedHosts projects `unconfined-hosts:`. Global-config-only — a hostile repo must not be
// able to name your host — and carried past resolution so the session can report the list back
// and extend it.
func fileUnconfinedHosts(o *Options, fc fileConfig) error {
	o.UnconfinedHosts = nil
	if len(fc.UnconfinedHosts) > 0 {
		o.UnconfinedHosts = fc.UnconfinedHosts
	}
	return nil
}

// fileMCPServers projects `mcp-servers:`. The on-disk entries are mapped across one by one, as they
// are everywhere else in this package: the schema shape and the resolved one stay independently
// evolvable. An entry whose `name:` would make two servers' tool names ambiguous (it holds `__` or
// ends in `_`; mcp.ServerConfig.ValidateName owns the rule) is a startup refusal naming it. So is
// an entry whose `headers:` / `headers-env:` could not be sent as written is a startup
// refusal (mcp.ServerConfig.ValidateHeaders owns the rule), so a reserved or malformed header is
// never a request that fails later, per connect, with nothing in the config pointing at it. So is
// an `auth:` / `client-id:` / `client-secret-env:` / `issuer:` combination that could not do what
// it says (mcp.ServerConfig.ValidateAuth) — including `auth: oauth` on a stdio or sse server, which is
// refused rather than noticed like the other transport-mismatched keys below: ignored, it would
// leave the server connecting unauthenticated while the user believes it authorised.
func fileMCPServers(o *Options, fc fileConfig) error {
	o.MCPServers = nil
	if len(fc.MCPServers) > 0 {
		servers := make([]mcp.ServerConfig, len(fc.MCPServers))
		for i, m := range fc.MCPServers {
			servers[i] = m.toServerConfig()
			if err := servers[i].ValidateName(); err != nil {
				return fmt.Errorf("apogee: mcp-servers.%s: %w", m.Name, err)
			}
			if err := servers[i].ValidateHeaders(); err != nil {
				return fmt.Errorf("apogee: mcp-servers.%s: %w", m.Name, err)
			}
			if err := servers[i].ValidateAuth(); err != nil {
				return fmt.Errorf("apogee: mcp-servers.%s: %w", m.Name, err)
			}
		}
		o.MCPServers = servers
	}
	return nil
}

// fileDangerousRules projects `dangerous-rules:` — the file's added rules and the shipped ids it
// removes. A rule the guard could not run as written is a startup refusal naming it: the guard
// itself drops an empty, tierless or uncompilable rule without a word (NewDangerousActionGuard),
// which for a rule the human wrote to stop something would be a floor that silently is not there.
// The Project config's additions are not read here: the layered load carries them apart
// (DangerousRuleSet.ProjectAdd), and a project file reaches this pass only to be checked alone.
func fileDangerousRules(o *Options, fc fileConfig) error {
	o.DangerousRules = DangerousRuleSet{}
	if fc.DangerousRules == nil {
		return nil
	}
	add, err := fc.DangerousRules.rules()
	if err != nil {
		return err
	}
	o.DangerousRules = DangerousRuleSet{Add: add, Remove: slices.Clone(fc.DangerousRules.Remove)}
	return nil
}

// dangerousTiers maps a rule's `tier:` spelling onto the engine's.
var dangerousTiers = map[string]domain.DangerousTier{
	string(domain.DangerousTierAsk):    domain.DangerousTierAsk,
	string(domain.DangerousTierRefuse): domain.DangerousTierRefuse,
}

// rules validates the block's `add:` entries and converts them, in file order. An entry needs an id,
// a pattern that compiles as a Go regexp, and a tier of ask or refuse; the reason is optional. The
// error names the entry by its id where it has one and by its position where it does not.
func (dc *dangerousRulesConfig) rules() ([]domain.DangerousRule, error) {
	if len(dc.Add) == 0 {
		return nil, nil
	}
	out := make([]domain.DangerousRule, 0, len(dc.Add))
	for i, r := range dc.Add {
		id := strings.TrimSpace(r.ID)
		if id == "" {
			return nil, fmt.Errorf("apogee: dangerous-rules.add entry %d has no id", i+1)
		}
		if r.Pattern == "" {
			return nil, fmt.Errorf("apogee: dangerous-rules.add %q has no pattern", id)
		}
		if _, err := regexp.Compile(r.Pattern); err != nil {
			return nil, fmt.Errorf("apogee: dangerous-rules.add %q: pattern does not compile: %w", id, err)
		}
		tier, ok := dangerousTiers[strings.TrimSpace(r.Tier)]
		if !ok {
			return nil, fmt.Errorf("apogee: dangerous-rules.add %q: tier %q is not one of ask, refuse", id, r.Tier)
		}
		out = append(out, domain.DangerousRule{ID: id, Pattern: r.Pattern, Tier: tier, Reason: r.Reason})
	}
	return out, nil
}

// fileModelProfiles projects `model-profiles:`, ordered by pattern on the way in
// (toProfileEntries) so the same file always resolves to the same slice; the map is carried whole
// rather than merged pattern by pattern (ADR 0044).
func fileModelProfiles(o *Options, fc fileConfig) error {
	o.ModelProfiles = nil
	if len(fc.ModelProfiles) > 0 {
		o.ModelProfiles = toProfileEntries(fc.ModelProfiles)
	}
	return nil
}

// The file projections shared by the key groups that resolve into ONE carrier: four system-prompt
// keys and two context-files keys. Every key of a block writes the whole block — the Options field
// IS the block, and the block's mapper defaults whatever the file left out — so the rows of one
// block differ in nothing but the key they are described by, and a named function is the honest
// way to say that. context-files is the one that is not a plain copy: Options carries the RESOLVED
// name list rather than the block, because the composition root has no use for the switch that
// produced it. The four system-prompt keys are ONE prompt (ADR 0023, ADR 0067) whose zero value is
// no prompt at all — the promptless request apogee sent before the ADR — so the block needs no
// default beyond what the file states. The `present:`, `ui:` and `sessions:` blocks have no shared
// projection: each of their keys carries a field (keyfield.go) that lands its own member of the
// block. The user-origin `reactions:` lane projects through its resolver itself (projectReactions):
// a list of blocks is a shape no field writes, and the row's own value is a count.
func fileSystemPrompt(o *Options, fc fileConfig) error {
	o.SystemPrompt = fc.toSystemPromptSettings()
	return nil
}

func fileContextFiles(o *Options, fc fileConfig) error {
	o.ContextFiles = fc.contextFiles().resolved()
	return nil
}

// contextFiles is the optional block as the file leaves it: the block it carries, or — where it
// names no block at all — the block its own mapper builds from nothing, which is that block's
// defaults. Reaching the defaults through the mapper rather than restating them keeps one home for
// "what an unconfigured `context-files:` resolves to".
func (fc fileConfig) contextFiles() contextFilesSettings {
	var c contextFilesConfig
	if fc.ContextFiles != nil {
		c = *fc.ContextFiles
	}
	return c.toContextFilesSettings()
}

// UnknownToolNames returns the entries of a roster list — either half of the global `tools:` block
// or of a `model-profiles:` entry's `tools:` axis — that name no tool this build offers, in the
// order they were listed and trimmed as the filter trims them. The catalogue is internal/tools' own
// (tools.KnownToolNames), which reads the BUILD rung and therefore still spells a default-off tool:
// the name that lifts one is exactly the name `tools.enabled:` has to accept.
func UnknownToolNames(names []string) []string {
	if len(names) == 0 {
		return nil
	}
	catalogue := tools.KnownToolNames()
	known := make(map[string]bool, len(catalogue))
	for _, name := range catalogue {
		known[name] = true
	}
	var unknown []string
	for _, name := range names {
		if name = strings.TrimSpace(name); name != "" && !known[name] {
			unknown = append(unknown, name)
		}
	}
	return unknown
}

// unknownToolNotice is the ONE line an unrecognised roster entry produces at startup, or "" when
// every listed name is a tool. key is the config key the list was written under — `tools.disabled`,
// `tools.enabled`, or `model-profiles.<pattern>.tools.<half>` — because a config can now spell the
// same list in several places, and a notice that does not say WHICH one has the typo sends the user
// looking through all of them.
//
// It is a notice and not an error on purpose: the list is how a roster is tuned on evidence, so a
// typo in it costs the user the tool they meant to turn off or on — never the session. Every name
// that IS a tool still applies.
func unknownToolNotice(key string, names []string) string {
	unknown := UnknownToolNames(names)
	if len(unknown) == 0 {
		return ""
	}
	return fmt.Sprintf("apogee: %s names %s, which apogee has no tool for — check the "+
		"spelling; the rest of the list applies", key, strings.Join(quoteAll(unknown), ", "))
}

// rosterConflictNotice is the ONE line a tool named in BOTH halves of one roster block produces at
// startup, or "" when the two lists disagree about nothing. key is the block — `tools` or
// `model-profiles.<pattern>.tools` — for unknownToolNotice's reason: the same clash can be written
// in several places.
//
// Disabled wins, because a roster the user is tuning must fail CLOSED: the two lists cannot both be
// honoured, and the reading that takes a tool away is the one that cannot surprise a model with a
// capability its operator tried to remove (ADR 0057 decision 4). Like every other roster complaint
// this is a notice, never a refusal.
func rosterConflictNotice(key string, roster domain.ToolRosterDelta) string {
	clashing := conflictingToolNames(roster)
	if len(clashing) == 0 {
		return ""
	}
	return fmt.Sprintf("apogee: %s lists %s under both disabled: and enabled: — disabled wins, so "+
		"%s stays off the menu; drop the name from one list to say which you meant", key,
		strings.Join(quoteAll(clashing), ", "), pluralSubject(len(clashing)))
}

// conflictingToolNames returns the names one roster block writes in both directions, asked of
// internal/tools rather than compared here: the ladder that ACTS on the lists owns how a name is
// trimmed and how a repeat is folded (tools.RosterConflicts), so a notice computed any other way
// could come to describe a different set than the roster the session actually runs.
//
// The pair is handed over in the Global slot whichever rung it came from. The scope is immaterial
// to the question — a clash is a property of ONE block's two lists — and the caller, which knows the
// config key, is what names the offending place.
func conflictingToolNames(roster domain.ToolRosterDelta) []string {
	conflicts := tools.RosterConflicts(tools.RosterDeltas{Global: roster})
	names := make([]string, 0, len(conflicts))
	for _, c := range conflicts {
		names = append(names, c.Tool)
	}
	return names
}

// pluralSubject is the pronoun the conflict line's second clause takes, so one clashing name reads
// as a sentence about that tool and several as a sentence about the list.
func pluralSubject(n int) string {
	if n == 1 {
		return "it"
	}
	return "they"
}

// rosterNotices is every complaint this configuration's roster lists produce, in the order the file
// spells them: the global block first, then each `model-profiles:` entry's axis in pattern order
// (toProfileEntries already sorts, so the same file reports the same lines on every run).
//
// EVERY configured entry is checked, not only the one the bound model matches: a typo in the profile
// a user will switch to in ten minutes is worth reporting while they are still looking at the file
// they typed it in.
func rosterNotices(global domain.ToolRosterDelta, entries []profiles.Entry) []string {
	var notices []string
	add := func(key string, roster domain.ToolRosterDelta) {
		if n := unknownToolNotice(key+".disabled", roster.Disabled); n != "" {
			notices = append(notices, n)
		}
		if n := unknownToolNotice(key+".enabled", roster.Enabled); n != "" {
			notices = append(notices, n)
		}
		if n := rosterConflictNotice(key, roster); n != "" {
			notices = append(notices, n)
		}
	}
	add("tools", global)
	for _, e := range entries {
		add("model-profiles."+e.Pattern+".tools", e.Profile.Tools)
	}
	return notices
}

// quoteAll quotes each name so a list of them reads as names rather than as prose.
func quoteAll(names []string) []string {
	quoted := make([]string, 0, len(names))
	for _, name := range names {
		quoted = append(quoted, strconv.Quote(name))
	}
	return quoted
}

// mcpEnvAllowlistNotices is one line per `mcp-servers:` entry that sets `env-allowlist:` on a
// transport that cannot read it, in the order the file lists them, or nil when nothing does.
// `env-allowlist:` narrows what a stdio server INHERITS from apogee's own environment
// (internal/mcp's stdio transport); an `sse` or `streamable-http` entry is dialled over http and
// launches no process, so it inherits nothing there is anything to narrow — the key is read by
// nobody and the entry behaves exactly as if it had been left out.
//
// It is a notice and never a refusal, for the roster complaints' reason above: the server still
// loads and its tools still arrive, and the only thing wrong is that a line the user wrote does
// nothing. Silence is the whole defect here.
//
// The predicate is the two NAMED remote transports rather than "not stdio". An entry that omits
// `transport:` is not a third case to report: it loads here and is refused at connect, and naming
// it would print this sentence with an empty transport word. And the trigger is the key's
// PRESENCE, which is exactly what the pointer encodes — `env-allowlist: []`, the explicitly empty
// list that hands a stdio child the platform floor alone, is a key the user set and notices like
// any other, while an entry that omits the key never does.
func mcpEnvAllowlistNotices(servers []mcp.ServerConfig) []string {
	var notices []string
	for _, server := range servers {
		if server.EnvAllowlist == nil {
			continue
		}
		switch server.Transport {
		case mcp.TransportSSE, mcp.TransportStreamableHTTP:
			notices = append(notices, fmt.Sprintf("apogee: mcp-servers.%s sets env-allowlist:, "+
				"which only a stdio server reads — this %s server inherits nothing from it; "+
				"drop the key or switch the transport to stdio", server.Name, server.Transport))
		}
	}
	return notices
}

// mcpStdioHeaderNotices is one line per `mcp-servers:` entry that sets `headers:` or
// `headers-env:` on a stdio server, in the order the file lists them, or nil when nothing does. A
// stdio server is spoken to over its stdin and stdout, so there is no HTTP request for a header to
// ride — the keys are read by nobody. A notice and never a refusal, for mcpEnvAllowlistNotices'
// reason: the server still loads, and silence is the whole defect. The trigger is the key's
// PRESENCE, so an explicitly empty map notices too.
func mcpStdioHeaderNotices(servers []mcp.ServerConfig) []string {
	var notices []string
	for _, server := range servers {
		if server.Transport != mcp.TransportStdio {
			continue
		}
		var keys []string
		if server.Headers != nil {
			keys = append(keys, "headers:")
		}
		if server.HeadersEnv != nil {
			keys = append(keys, "headers-env:")
		}
		if len(keys) == 0 {
			continue
		}
		notices = append(notices, fmt.Sprintf("apogee: mcp-servers.%s sets %s, which only an sse or "+
			"streamable-http server sends — a stdio server has no HTTP request to carry them; "+
			"drop the key or switch the transport", server.Name, strings.Join(keys, " and ")))
	}
	return notices
}

// MCPHeaderEnvNames is every environment variable name an `mcp-servers:` entry reads a header
// value out of (`headers-env:`) or an OAuth client secret out of (`client-secret-env:`), sorted and
// deduplicated. A root appends it to [domain.Config.SecretEnvVars] beside APIKeyEnvNames and
// ReactionEnvNames, so the `terminal`, `python_exec` and console tools cannot read an MCP server's
// token or client secret back out of the environment they inherit. Sorted because the names come
// off a map, and a set that reordered between runs would make every caller's own output unstable.
func MCPHeaderEnvNames(o Options) []string {
	var names []string
	seen := make(map[string]bool)
	for _, server := range o.MCPServers {
		envNames := slices.Collect(maps.Values(server.HeadersEnv))
		envNames = append(envNames, server.ClientSecretEnv)
		for _, envName := range envNames {
			name := strings.TrimSpace(envName)
			if name == "" || seen[name] {
				continue
			}
			seen[name] = true
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// resolveConfineToWorkspace is Auto's effective blast-radius decision (ADR 0012 as amended
// 2026-07-21), in the order the ADR fixes:
//
//  1. an explicit global `confine-to-workspace: false` → false (the blanket loosen, on every
//     host this config travels to — unchanged meaning);
//  2. else a Host acknowledgement whose id is this machine's → false (the same loosen, at the
//     grain the claim is actually true at);
//  3. else true, the secure default.
//
// An explicit `confine-to-workspace: true` does NOT veto a matching acknowledgement: the
// flag states the global default and the entry states a fact about THIS machine, so the
// more specific statement wins — which is also what makes the list usable beside the
// default-true flag at all. confine is what the FILE resolves the key to, which is why an absent
// key and an explicit `true` arrive here as the same value: neither loosens anything.
//
// An entry with no id is a soft skip with a notice naming it: it acknowledges no machine, and
// a malformed line must not block startup (nor, by matching an empty hostID, loosen anything).
// An id that matches nothing is not an error either — the list is expected to accumulate
// machines, so most entries name some other host on any given run.
//
// Step 2 additionally requires that this machine HAVE an identity: on a host that can supply
// neither a hostname nor a machine identifier, platform.HostID() is the same value everywhere
// (platform.IsUnidentifiedHostID), so honouring a match there would let one saved
// acknowledgement loosen every such host — the interlock's whole purpose reversed. That match
// is refused with a notice instead. Step 1 is untouched: an explicit global false still means
// every host, identity or not.
func resolveConfineToWorkspace(confine bool, hosts []UnconfinedHost, hostID string) (bool, []string) {
	var notices []string
	identified := !platform.IsUnidentifiedHostID(hostID)
	acknowledged := false
	for i, h := range hosts {
		id := strings.TrimSpace(h.ID)
		if id == "" {
			notices = append(notices, fmt.Sprintf(
				"apogee: skipping unconfined-hosts entry %d: it has no id, so it acknowledges no machine "+
					"(this host is %q)", i+1, hostID))
			continue
		}
		if id != hostID {
			continue
		}
		if !identified {
			notices = append(notices, fmt.Sprintf(
				"apogee: ignoring unconfined-hosts entry %d (%q): this machine reports neither a hostname "+
					"nor a machine id, so that id names every such machine rather than this one — auto stays "+
					"confined; use /confine off for this session", i+1, id))
			continue
		}
		acknowledged = true // keep scanning: every malformed entry still gets named
	}
	if !confine {
		return false, notices
	}
	return !acknowledged, notices
}

// ----------------------------------------------------------------------------
// The config file (<apogee-home>/config.yaml)
// ----------------------------------------------------------------------------

// TokenCount is a `context-window:` value as the decoder is allowed to read it: a whole,
// non-negative number of tokens, or a load error. It exists because yaml.v3 truncates silently —
// `context-window: 3.5` decodes into a plain `int` as 3, and `applyFile` then drops the result for
// being ≤ 0 — so a typed window nobody wrote reaches the Budget with nothing left to notice it. The
// truncation happens INSIDE the decoder, which is why this is a type rather than a second pass over
// the decoded struct: after the unmarshal there is no 3.5 left to refuse.
//
// It is exported because the composition root builds ServerEntry values from plain ints and has to
// be able to name the type for the conversion.
//
// The refusal is a LOAD error, in the shape validateResponseReserveFraction set for the other key
// whose every wrong value is silent downstream: every Driver surfaces a config-load failure loudly,
// with the file it came from still named. Consumers convert back with `int(...)`; the resolution
// ranks (ResolveContextWindow) and Options both keep plain ints.
type TokenCount int

// UnmarshalYAML accepts exactly a `!!int` node whose value is 0 or more, and refuses everything
// else. The tag check is the point of the type: `!!float` covers both `3.5` and the whole numbers
// written with a decimal point or an exponent (`65536.0`, `1e3`), and the decoder cannot tell those
// apart from each other — a value that has to be rounded to become a window is not a window.
//
// The value is decoded through the node rather than parsed off node.Value, because yaml.v3 tags
// `0x10000`, `1_000`, `0o17` and `+5` as `!!int` and every one of them loads today.
//
// An absent key and an explicit `null` never reach here at all — yaml.v3 short-circuits both before
// it looks for an Unmarshaler — so the field keeps its zero value, which is the "unpinned" state it
// already had.
func (t *TokenCount) UnmarshalYAML(node *yaml.Node) error {
	if node.Tag != "!!int" {
		return tokenCountRefusal(node)
	}
	var tokens int
	if err := node.Decode(&tokens); err != nil || tokens < 0 {
		return tokenCountRefusal(node)
	}
	*t = TokenCount(tokens)
	return nil
}

// tokenCountRefusal is the one refusal every unusable `context-window:` scalar gets. It carries
// validateContextWindow's wording, so the file and the /settings row say the same thing about the
// same key, plus the line the value sits on — which is all the locator there is: yaml.v3 hands a
// scalar Unmarshaler the value node alone, never the key it hangs under nor the `servers:` index,
// so an entry-level defect is located by line rather than by entry number and name.
//
// The key is named literally because both fields that use this type are spelled `context-window:`;
// a second key adopting it has to make the name a parameter.
func tokenCountRefusal(node *yaml.Node) error {
	written := node.Value
	if node.Kind != yaml.ScalarNode {
		written = node.Tag
	}
	return fmt.Errorf("context-window: %q (line %d) is not a token count — want a token count of 0 "+
		"or more (0 — the default — follows the window the server reports); a fractional value is "+
		"refused rather than truncated to a window nobody wrote, and a whole number written with a "+
		"decimal point or an exponent (65536.0, 1e3) is refused with it, so write 65536",
		written, node.Line)
}

// stableSystemText is `stable-system-message:` as the decoder is allowed to read it: `auto`, or a
// boolean in any spelling a plain bool key takes. The key was a plain bool until it learned `auto`,
// so a file saying `on` or `True` has to keep loading; both normalise here to the canonical text the
// row's enum knows.
type stableSystemText string

// UnmarshalYAML reads `auto` in any casing and leaves every other scalar to yaml.v3's own bool
// decode, whose vocabulary it therefore cannot drift from. An absent key or an explicit `null` never
// reaches here, so the field stays nil and the default answers.
func (s *stableSystemText) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode && strings.EqualFold(strings.TrimSpace(node.Value), string(domain.StableSystemAuto)) {
		*s = stableSystemText(domain.StableSystemAuto)
		return nil
	}
	var on bool
	if err := node.Decode(&on); err != nil {
		return fmt.Errorf("stable-system-message: %q (line %d) is not auto, true or false", node.Value, node.Line)
	}
	*s = stableSystemText(strconv.FormatBool(on))
	return nil
}

// WholeCount is a count-valued key as the decoder is allowed to read it: a whole number, or a load
// error. It is TokenCount's guard carried to the other count keys (`delegate-max-steps`,
// `re-stream-budget`, `sessions.max-count`, …), for TokenCount's reason: yaml.v3 decodes
// `delegate-max-steps: 2.5` into a plain `int` as 2, inside the decoder, so a bound nobody wrote
// would reach the engine with nothing left downstream to notice it.
//
// Unlike TokenCount it judges no SIGN. The keys it serves disagree on their floor — 0 is
// "unbounded" for one, "never" for another, below the floor for a third — and each already refuses
// or ignores what lies under it in its own sentence (its registry row's validator, or the block's
// Validate), so a negative whole number decodes here and meets that judgement unchanged.
//
// It is exported because the composition root reads the server-entry fields that adopt it.
type WholeCount int

// UnmarshalYAML accepts exactly a `!!int` node and refuses everything else, TokenCount's tag check
// for TokenCount's reason: `!!float` covers `2.5` and `32000.0` alike, and a count that has to be
// rounded to become one is not a count. The value is decoded through the node, so every spelling
// yaml.v3 tags `!!int` (`0x10`, `1_000`, `+5`) keeps loading; one that overflows an int is refused.
// An absent key or an explicit `null` never reaches here, so the field keeps its zero value.
func (w *WholeCount) UnmarshalYAML(node *yaml.Node) error {
	if node.Tag != "!!int" {
		return wholeCountRefusal(node)
	}
	var n int
	if err := node.Decode(&n); err != nil {
		return wholeCountRefusal(node)
	}
	*w = WholeCount(n)
	return nil
}

// wholeCountRefusal is the one refusal every non-whole count scalar gets. It names the value as
// written and the line it sits on — the only locator a scalar Unmarshaler has, since yaml.v3 hands
// it the value node alone and never the key it hangs under (tokenCountRefusal's constraint).
func wholeCountRefusal(node *yaml.Node) error {
	written := node.Value
	if node.Kind != yaml.ScalarNode {
		written = node.Tag
	}
	return fmt.Errorf("%q (line %d) is not a whole number — a count is written as one; a fractional "+
		"value is refused rather than truncated to a count nobody wrote, and a whole number written "+
		"with a decimal point or an exponent (32000.0, 1e3) is refused with it, so write 32000",
		written, node.Line)
}

// countPtr reads an optional count as the plain *int the resolution rows take: absent stays nil.
func countPtr(w *WholeCount) *int {
	if w == nil {
		return nil
	}
	n := int(*w)
	return &n
}

// countText spells an optional count as the text a checkedField row lands through its bound Set,
// so the row's own validator judges the value the file states: absent stays nil.
func countText(w *WholeCount) *string {
	if w == nil {
		return nil
	}
	text := strconv.Itoa(int(*w))
	return &text
}

// fileConfig is the on-disk config schema. It mirrors the settable flags so a user can
// fix their servers/autonomy once instead of passing them every invocation.
// Bypass is a pointer so an explicit `bypass: false` is distinguishable from an absent
// key (the former wins over a lower layer; the latter falls through).
//
// The upstream a session talks to is described by exactly two keys, Servers and Server (ADR
// 0036): the list is the single definition of what servers exist, and the pointer says which of
// them this session starts on. The retired top-level `endpoint:`/`api-key:`/`host-alias:`/`model:`
// quadruple said the same things a second time for one privileged server; a config that still
// carries any of them is caught by the legacy sniff (legacyFileConfig) rather than silently
// dropped by the decoder, which ignores keys the schema no longer has.
type fileConfig struct {
	Mode   string `yaml:"mode"`
	Bypass *bool  `yaml:"bypass"`
	// Servers is the single definition of the upstream servers this config knows: the one a
	// session starts on and every one it can be moved to with /server. File-only (no flag/env),
	// like mcp-servers: the list describes machines, not this invocation. Absent/empty ⇒ no server
	// is configured at all (see ServerEntry for what an entry carries).
	Servers []ServerEntry `yaml:"servers"`
	// Currency is the label every entry's `price:` rates above are stated in (ParseCurrency): one
	// label for the whole list, since apogee converts nothing. File-only (no flag/env), and a
	// pointer so an explicit `currency: ""` is a stated blank the row refuses rather than the key
	// left out. Absent ⇒ DefaultCurrency.
	Currency *string `yaml:"currency"`
	// Server names which entry of the list above a session STARTS on — the last one chosen, which
	// /server records here automatically after a switch. Unlike the list, it has both an env var
	// (`APOGEE_SERVER`) and a flag (`--server`): the list describes machines, and this says which
	// of them this run is on, which is an invocation fact. Absent/empty ⇒ no choice is recorded.
	// A name no entry carries is not refused here — which names exist is what the list says, so
	// selection answers it.
	Server string `yaml:"server"`
	// SubAgentsServer names which entry of the list above takes the DELEGATIONS this session
	// spawns — the sub-agent target, as distinct from the session's own upstream that `server:`
	// above names. File-only, like the list itself: which machine runs the children is a config
	// act rather than an invocation one, and `/sub-agents-server` records the choice back here.
	// Absent/empty ⇒ delegations run on the session's own upstream, which is the behaviour that
	// predates the key: the feature is opt-in. A name no entry carries is not refused here, for
	// `server:`'s reason one field up — which names exist is what the list says, so selection
	// answers it.
	SubAgentsServer string `yaml:"sub-agents-server"`
	// SubAgentsChoice says WHO picks the server a delegation runs on (ADR 0069): `fixed` — the key
	// above decides, alone, which is what every session did before this key existed — or `model`,
	// where the top-level model may name a seat per delegation (`run_on`) and the key above is only
	// the default it falls back to. File-only, like the pointer above it and for its reason: who
	// gets to choose is a config act rather than an invocation one. Absent/empty ⇒ `fixed`, so the
	// feature is opt-in; any other word is refused at startup, since a value that means nothing
	// would leave the file reading as configured while the session went on choosing for itself.
	SubAgentsChoice string `yaml:"sub-agents-choice"`
	// SubAgentsContext says whether sub_agent offers the `context` argument — files the engine reads
	// once, through the read_file scope, and hands the child ahead of its task: `on`, or `off` (the
	// default, also what an absent/empty key means). File-only, like the two keys above it. Any other
	// word — a YAML `true` included — is refused at the file pass by the row's enum check rather than
	// read as a switch the key does not spell.
	SubAgentsContext string `yaml:"sub-agents-context"`
	// Editor names the command an external edit is opened with — the ⏎ jump the /settings pane makes
	// on a key no field can hold, and any other edit of this file. A top-level scalar beside Server
	// above, file-only (no flag/env), carried verbatim: `editor: code -w` is split
	// into words at the launch site, so flags travel with the program. Absent/empty ⇒ the rest of the
	// ladder decides — $VISUAL, then $EDITOR, then the OS default opener (ADR 0041). It is free text
	// with no validate hook, like present.command: which programs this machine has is not a fact this
	// process can check from a string, and a name that is not there is answered at launch.
	Editor string `yaml:"editor"`
	// ConfineToWorkspace is global-config-only (ADR 0012): a pointer so an explicit
	// `confine-to-workspace: false` is distinguishable from an absent key (which keeps the
	// secure default true). It has no flag or env — editing the global config IS the
	// deliberate acknowledgement required to run Auto unconfined.
	ConfineToWorkspace *bool `yaml:"confine-to-workspace"`
	// UnconfinedHosts is the Host acknowledgement list (ADR 0012, amendment 2026-07-21): the
	// machines the user has recorded as disposable, so Auto may run unconfined THERE without
	// the claim following this file onto every other host. Global-config-only like the flag
	// above (a hostile repo must not be able to name your host), and absent/empty ⇒ no host is
	// acknowledged, which is the default.
	UnconfinedHosts []UnconfinedHost `yaml:"unconfined-hosts"`
	// WebSearch is the search endpoint the web_search tool sends a query to (P3.11).
	// Absent ⇒ the built-in DuckDuckGo default; `off` disables the tool. Empty or
	// whitespace-only text is treated as absent; anything else not an http(s) URL with a host
	// (after the tool's https:// heal) is refused at load by the row's hook.
	WebSearch string `yaml:"web-search-endpoint"`
	// UseProjectSkills gates discovery of the workspace's bare skills/ folder and the Project
	// root's .claude/skills and .copilot/skills folders. A pointer so an explicit `use-project-skills: false` is distinguishable from an absent key (default true).
	UseProjectSkills *bool `yaml:"use-project-skills"`
	// UseShippedSkills gates the skills compiled into the binary (ADR 0065 §4) — the lowest-priority
	// source, below every folder on disk. A pointer for UseProjectSkills' reason: an explicit
	// `use-shipped-skills: false` is a deliberate "ship me nothing", and an absent key is the
	// default true.
	UseShippedSkills *bool `yaml:"use-shipped-skills"`
	// UseDefaultPrompt gates the EMBEDDED default system prompt — the third rung of the
	// resolution ladder (ADR 0064 §2), reached only when nothing above it is configured. A
	// pointer for use-project-skills' reason: an explicit `use-default-prompt: false` is the
	// deliberate "send no prompt at all" that deleting the key used to spell, and an absent key
	// is the default true. It has no effect whatsoever when a prompt IS configured at either
	// level — an explicit prompt already replaces everything below it.
	UseDefaultPrompt *bool `yaml:"use-default-prompt"`
	// AutoCompact gates the automatic, budget-driven generative Compaction trigger (item 9). A pointer
	// so an explicit `auto-compact: false` is distinguishable from an absent key (default true).
	// Compaction is structural (it stays on under Bypass), so this is the only way to turn it off.
	AutoCompact *bool `yaml:"auto-compact"`
	// PruneToolResults gates stale-tool-result Pruning: when history outgrows its share of the
	// Budget the engine collapses the oldest, largest tool results outside the recent window to
	// one-line stubs. A pointer for auto-compact's reason — an explicit `prune-tool-results: false`
	// is distinguishable from an absent key (default true). Pruning is structural like Compaction
	// (it stays on under Bypass), so this key is the only way to turn it off.
	PruneToolResults *bool `yaml:"prune-tool-results"`
	// The seven FLOOR GUARDS (ADR 0071), each a file-only pointer for auto-compact's reason: an
	// explicit `<key>: false` is distinguishable from an absent key, and absent is the default
	// true. They are the engine's own behaviour rather than Reactions — they stay on under
	// Bypass — so these keys are the only way to take a guard away. They stay POSITIVE here; the
	// composition root negates them into domain.FloorConfig's Disable… fields at the one seam that
	// builds it.
	//
	// ToolUseEnforcer gates the retry of a turn that narrated where the user asked for an action.
	ToolUseEnforcer *bool `yaml:"tool-use-enforcer"`
	// EmptyResponseRecovery gates the retry of a reply carrying neither text nor a tool call.
	EmptyResponseRecovery *bool `yaml:"empty-response-recovery"`
	// ToolCallRepair gates the correction and retry of an unknown or malformed tool call.
	ToolCallRepair *bool `yaml:"tool-call-repair"`
	// ToolCallSalvage gates the dispatch of a tool call a native-profile model wrote as JSON in
	// its text instead of on the wire.
	ToolCallSalvage *bool `yaml:"tool-call-salvage"`
	// ToolLoopBreaker gates the directive that answers a turn repeating the previous turn's calls
	// or closing an exact A-B-A-B alternation.
	ToolLoopBreaker *bool `yaml:"tool-loop-breaker"`
	// ToolResultCap gates trimming older oversized tool results in the PROJECTED request; the
	// conversation itself is never rewritten.
	ToolResultCap *bool `yaml:"tool-result-cap"`
	// ReadCache gates capping a re-read of a file already read successfully, with no write to it and
	// no non-read-only tool call since.
	ReadCache *bool `yaml:"read-cache"`
	// ContextFillNotice gates the engine's CONTEXT-FILL NOTICE (ADR 0077): the advise line on a tool
	// result that tells the model how far it has climbed toward automatic Compaction. It sits after
	// the seven Floor guards but is NOT one of them — a guard corrects what the model sees after
	// its own failure, this notice steers — so it is the other way round: absent ⇒ OFF, and only an
	// explicit `context-fill-notice: true` switches it on. File-only (no flag/env), a pointer for
	// auto-compact's reason, and — unlike the Floor — taken away by Bypass with the rest of the
	// advise class.
	ContextFillNotice *bool `yaml:"context-fill-notice"`
	// StableSystemMessage, GitToolsNeedRepo, EmptyRetryLadder, FirstWriteNudge and
	// ReasoningOffAfterStall gate the five ship-off keys: model-facing behaviour above the Floor, so
	// — context-fill-notice's shape — absent ⇒ OFF, and only an explicit `true` switches one on. The
	// first is the exception: absent ⇒ `auto`, on for a local server only. File-only (no flag/env),
	// pointers for auto-compact's reason, and taken away by Bypass at the engine's per-key
	// accessor.
	StableSystemMessage    *stableSystemText `yaml:"stable-system-message"`
	GitToolsNeedRepo       *bool             `yaml:"git-tools-need-repo"`
	EmptyRetryLadder       *bool             `yaml:"empty-retry-ladder"`
	FirstWriteNudge        *bool             `yaml:"first-write-nudge"`
	ReasoningOffAfterStall *bool             `yaml:"reasoning-off-after-stall"`
	// DelegateMaxSteps bounds a CHILD agent's one Exchange, in Turns: the engine ends the
	// delegation when it reaches this many Turns and hands the parent what the child has.
	// File-only (no flag/env), like auto-compact above it, and a POINTER for auto-compact's
	// reason — an explicit `delegate-max-steps: 0` is the documented spelling of "unbounded"
	// and a plain int could not tell it from an absent key, which resolves to the built-in 80.
	// It feeds domain.Config.Delegation.MaxSteps; the `sub_agent` tool can lower it for one
	// delegation but never raise it.
	DelegateMaxSteps *WholeCount `yaml:"delegate-max-steps"`
	// DelegateFanOutRounds bounds how many delegations ONE reply may fan out, in rounds of the
	// server's parallel-agents width: the calls past rounds × width are refused and must be
	// delegated again. File-only (no flag/env), and a pointer for DelegateMaxSteps's reason: an
	// explicit `delegate-fanout-rounds: 0` is the documented spelling of "no ceiling", which a
	// plain int could not tell from an absent key (the built-in 2). It feeds
	// domain.Config.Delegation.FanOutRounds.
	DelegateFanOutRounds *WholeCount `yaml:"delegate-fanout-rounds"`
	// DelegateMaxDepth bounds how deep delegation may NEST: the session (depth 0) delegates, and a
	// delegate at this depth is never offered `sub_agent`. File-only (no flag/env), and a pointer so
	// an absent key (the built-in 1) stays distinguishable from a stated 0: the bound is at least 1,
	// and a 0 or a negative value is refused at the file pass rather than resolved as absent. It
	// feeds domain.Config.Delegation.MaxDepth.
	DelegateMaxDepth *WholeCount `yaml:"delegate-max-depth"`
	// DelegateMaxTokens bounds what a CHILD agent's one Exchange may SPEND, in cumulative prompt
	// tokens (default 20000000). File-only (no flag/env), and a pointer for DelegateMaxSteps's
	// reason: an explicit `0` is the documented spelling of "unbounded". It feeds
	// domain.Config.Delegation.MaxTokens.
	DelegateMaxTokens *WholeCount `yaml:"delegate-max-tokens"`
	// DelegateTimeout bounds how long a CHILD agent's one Exchange may run on the wall clock, from
	// its first request, as time.ParseDuration spells one (`2h`, `30m`; default 2h; `0` = unbounded).
	// File-only (no flag/env), and a string pointer for `ui.stall-after`'s reason: the text is
	// resolved to a duration by the accessor (ParseDelegateTimeout) and refused, quoted as written,
	// by the startup pass when no duration can be made of it. It feeds
	// domain.Config.Delegation.Timeout.
	DelegateTimeout *string `yaml:"delegate-timeout"`
	// StreamIdleTimeout bounds how long a streamed reply may stay SILENT — before its headers or
	// between two chunks — before the engine cuts it as a transient fault and re-sends the request,
	// as time.ParseDuration spells one (`10m`, `30s`; default 10m; `0` = wait for as long as the
	// server takes). File-only (no flag/env), and a string pointer for DelegateTimeout's reason: the
	// text is resolved to a duration by the accessor (ParseStreamIdleTimeout) and refused, quoted as
	// written, by the startup pass when no duration can be made of it. It feeds
	// domain.Config.StreamIdleTimeout.
	StreamIdleTimeout *string `yaml:"stream-idle-timeout"`
	// RestreamBudget is how many times one Turn re-sends its request after a transient upstream
	// fault — an in-band 5xx/429, a mid-stream cut, a stream-idle-timeout cut — before the Turn
	// fails. File-only (no flag/env), and a pointer for DelegateFanOutRounds's reason: an explicit
	// `re-stream-budget: 0` is the documented spelling of "never re-stream", which a plain int could
	// not tell from an absent key (the built-in 3). It feeds domain.Config.RestreamBudget.
	RestreamBudget *WholeCount `yaml:"re-stream-budget"`
	// WorkflowRetries is how many times an engine-run Workflow restarts an item with a fresh child
	// after a fault, a missing receipt, or a cap its continuations did not clear (default 1).
	// File-only (no flag/env), and a pointer for DelegateMaxSteps's reason: an explicit
	// `workflow-retries: 0` is the documented spelling of "never restart", which a plain int could
	// not tell from an absent key; a negative one is refused at the file pass (a project file
	// stating one skips the project layer). It feeds domain.Config.Workflow.Retries.
	WorkflowRetries *WholeCount `yaml:"workflow-retries"`
	// WorkflowContinuations is how many times a capped Workflow child is continued within one
	// attempt (default 2). File-only (no flag/env), and a pointer for WorkflowRetries's reason: `0`
	// is "never continue". It feeds domain.Config.Workflow.Continuations.
	WorkflowContinuations *WholeCount `yaml:"workflow-continuations"`
	// WorkflowWake says whether a background workflow's end wakes the agent (ADR 0089): `on` (the
	// default) or `off`. File-only (no flag/env), and TEXT rather than a *bool, sub-agents-choice's
	// posture: the key is a two-word enum, so a `true` — which YAML would happily decode into a bool
	// — is refused at the file pass by the row's parse (ParseWorkflowWake) instead of being read as
	// a switch nobody spelled. It feeds domain.Config.Workflow.Wake.
	WorkflowWake string `yaml:"workflow-wake"`
	// HeadlessMaxTurns is the Turn budget of one `apogee headless` run (default 0 = no budget): the
	// run stops at the first Turn boundary past it. It carries all four layers — `--max-turns`, then
	// APOGEE_HEADLESS_MAX_TURNS, then this key — because a budget is a fact about one invocation as
	// much as about a host. A pointer for DelegateMaxSteps's reason, and a negative count is refused
	// at the file pass by the row (parseHeadlessMaxTurns) rather than read as the default: a budget
	// that quietly fell back to "none" would let a supervised run go on that someone meant to bound.
	// Only headless reads it; every other Driver resolves it and passes it on to nothing.
	HeadlessMaxTurns *WholeCount `yaml:"headless-max-turns"`
	// HeadlessMaxWallTime is the wall-clock budget of one `apogee headless` run, as time.ParseDuration
	// spells one (`90m`, `2h`; default 0 = no budget), checked at each Turn boundary like
	// HeadlessMaxTurns and carried by `--max-wall-time` and APOGEE_HEADLESS_MAX_WALL_TIME the same
	// way. A string pointer for DelegateTimeout's reason: the row parses the text
	// (parseHeadlessMaxWallTime) and refuses, quoted as written, text no duration can be made of.
	HeadlessMaxWallTime *string `yaml:"headless-max-wall-time"`
	// ServerStats gates the per-server stats store (ADR 0085): with it on, the Drivers append one
	// line per upstream HTTP attempt to ~/.apogee/server-stats.jsonl and the server pickers read a
	// summary back; off, the file is neither written nor read, while the UpstreamAttemptEvents
	// themselves still fire. File-only (no flag/env), and a pointer for auto-title's reason: absent
	// ⇒ on. YAML's `on` / `off` spellings decode into it as true / false.
	ServerStats *bool `yaml:"server-stats"`
	// PromptRecall gates the stored half of Prompt recall: with it on, the TUI keeps every sent input
	// in one file per workspace under ~/.apogee/prompts/ and loads it back at start-up; off, the
	// files are neither written nor read — and never deleted — while ↑ still walks what the running
	// session sent. File-only (no flag/env), and a pointer for auto-title's reason: absent ⇒ on.
	PromptRecall *bool `yaml:"prompt-recall"`
	// UndoSnapshots gates the SNAPSHOT-backed undo store (ADR 0074): with it on, apogee images the
	// workspace around each exchange in a git object database of the session's own, outside the
	// workspace, so `/undo` survives a relaunch and reaches writes that never went through apogee's
	// write funnel — a subprocess, an MCP server, a checkout. File-only (no flag/env), and a pointer
	// for auto-compact's reason: absent ⇒ on. An explicit `undo-snapshots: false` behaves exactly as
	// a machine with no git does — ADR 0051's in-memory funnel journal, and `/undo` naming the
	// reason — which is a supported configuration, not a degraded one.
	UndoSnapshots *bool `yaml:"undo-snapshots"`
	// AutoTitle gates the AUTOMATIC session-naming call: on the first prompt of a new session an
	// out-of-band completion names the Session record from that prompt, applied through the same
	// Rename path the session browser uses. File-only (no flag/env), and a pointer so an explicit
	// `auto-title: false` is distinguishable from an absent key (default true). Unlike auto-compact
	// this one is cosmetic — with it off the heuristic title stands and `/rename` still regenerates
	// on demand, because the key gates only the automatic firing, not the generator.
	AutoTitle *bool `yaml:"auto-title"`
	// RememberModel gates BOTH halves of remembering a model choice: the WRITE apogee makes back
	// into THIS file when the user picks a model explicitly — the picked id into the session's
	// `servers:` entry's `model:` on a plain server, the loaded profile's name into that entry's
	// `launch-profile:` on a launcher-fronted one — and the TUI's startup RESTORE of what was
	// recorded. File-only (no flag/env), and a pointer for the reason auto-title is one, with the
	// same default: absent ⇒ ON, the value the starter template ships as an active line, so an
	// explicit `remember-model: false` is what opts a hand-written config out of the write-back.
	// Only an explicit pick records — a rebind the heartbeat merely observed, and the one-shot
	// `--model`/`APOGEE_MODEL` overrides, never do.
	RememberModel *bool `yaml:"remember-model"`
	// UpdateCheck gates the interactive TUI's boot check for a newer published release (ADR 0097):
	// one HEAD request to github.com per TUI start, whose answer only ever becomes a notice on the
	// startup box's version row. A pointer so an explicit `update-check: false` is distinguishable
	// from an absent key (default true). No flag, and no variable that carries the key's value:
	// APOGEE_NO_UPDATE_CHECK can only force it OFF, which ResolveOptions applies by hand.
	UpdateCheck *bool `yaml:"update-check"`
	// ContextWindow PINS the model context window in tokens (item 3 / S3). File-only (no flag/env),
	// like auto-compact. Absent or ≤ 0 ⇒ unpinned, so the window follows what the heartbeat
	// observes on its own cadence, live, across a model switch; a positive value is never overridden by a
	// beat (ADR 0024) — the escape hatch for a server that does not advertise a window, or
	// advertises one that is wrong for how it is run. It feeds ContextConfig.MaxContextTokens,
	// which the Budget and automatic Compaction bind against.
	ContextWindow TokenCount `yaml:"context-window"`
	// WorkingWindow BOUNDS the room the Budget hands its reducers, in tokens — a soft ceiling INSIDE
	// the window above rather than a second pin of it. File-only (no flag/env), like context-window
	// beside it, and presence IS the positive value for that key's reason: absent or 0 ⇒ the
	// advertised window is the whole working room, exactly today's behaviour. A pointer so a stated
	// value lands through the row at the file pass, where a negative one is refused naming the key
	// rather than read as the whole window. It earns its keep on a model that advertises a very
	// large window, where every guard that scales with the window — the allocation, the
	// tool-result cap, the compaction trigger — becomes expensive at once; bounding the working
	// room here is how such a model is run affordably without lying to overflow detection, which
	// still measures against the ADVERTISED window. It feeds ContextConfig.WorkingWindow.
	WorkingWindow *WholeCount `yaml:"working-window"`
	// ResponseReserve is how much of that window is held back for the model's REPLY, as a FRACTION
	// of it (`response-reserve: 0.2` ⇒ a fifth). File-only (no flag/env), like context-window:
	// beside it. Absent or 0 ⇒ unset, so apogee's built-in 0.20 share stands; a value in the open
	// range (0, 1) replaces it for every request this session budgets. Anything else is refused at
	// load (validateResponseReserveFraction) rather than clamped: a share of 1 or more holds the
	// whole window back and leaves no prompt to send, a negative one has no meaning, and NaN is not
	// a share at all. It feeds ContextConfig.ResponseReserveFraction, which the Budget applies
	// whenever no reply reserve in TOKENS is pinned — explicit tokens outrank the fraction.
	ResponseReserve float64 `yaml:"response-reserve"`
	// MCPServers configures external MCP servers to connect on startup (P3.15). Absent/empty ⇒
	// the MCP feature is dormant (no servers, no error). Each server's tools surface into the
	// registry as tools.ClassMCP ExternalEffectTools the disposition gates in Auto.
	MCPServers []mcpServerConfig `yaml:"mcp-servers"`
	// Reactions is the global list of user-origin Reactions (ADR 0076): each entry names the Moments
	// it fires on under `on:` and the actions it takes under `run:` — an argv list run out of
	// confinement or a webhook mapping the JSON payload is POSTed to, both of class observe — and
	// under `gate:`, an argv list whose verdict the Approver reads. Absent/empty ⇒ the feature is
	// dormant (nothing runs, no error). Nothing an observe Reaction does reaches the model, the
	// conversation or the Session record, so such an entry is never part of what a run produces —
	// only of what a machine is told about it.
	//
	// The retired `hooks:` block this replaces is FOLDED into this key at startup, once, and the
	// change is announced (configmigrate.go): the schema no longer has that field, so an unfolded
	// block would simply stop being read.
	Reactions []reactionConfig `yaml:"reactions"`
	// Tools is the GLOBAL roster block (ADR 0057): `disabled:`, the built-in tools this config takes
	// off the menu, and `enabled:`, the ones it puts back on it. A pointer so an absent block falls
	// through to the default (every tool the build offers) rather than reading as an explicit empty
	// one. It is the middle rung of the roster ladder — a matching `model-profiles:` entry's own
	// `tools:` axis outranks it per tool, and it outranks the build's default-off state.
	Tools *toolsConfig `yaml:"tools"`
	// URLSafety is the host allow/deny layer the network tools' url-safety guard runs on top of its
	// always-on SSRF floor. A pointer so an absent block falls through to the default (no host list
	// at all, which is every host subject to the floor) rather than reading as an explicit empty
	// one. File-only, like the roster above it: which hosts a machine may reach is a per-machine
	// fact, not an invocation one.
	URLSafety *urlSafetyConfig `yaml:"url-safety"`
	// DangerousRules adds rules to the dangerous-action guard and, in the global file only, removes
	// shipped ones by id (ADR 0096 §6, the ADR 0012 merge seam). A pointer so an absent block reads
	// as the shipped ruleset untouched. File-only, like the host lists above it.
	DangerousRules *dangerousRulesConfig `yaml:"dangerous-rules"`
	// Allow is the Allow rules (ADR 0096 §2): terminal word prefixes and MCP server names that run
	// without asking at an ordinary gate. A pointer so an absent block reads as no rules. File-only:
	// the global file's rules are live as written, a Project config's only once adopted (allow.go).
	Allow *allowConfig `yaml:"allow"`
	// BuiltInAllowRules keeps the Allow rules apogee itself ships (domain.BuiltInAllowRules, ADR
	// 0115) among the effective rules. A pointer so an absent key falls through to the default,
	// true. Global-only and file-only: a project config cannot switch a built-in rule on or off.
	BuiltInAllowRules *bool `yaml:"builtin-allow-rules"`
	// ModelProfiles describes how a model speaks the wire (CONTEXT: Model profile) — its tool-call
	// format and inline thinking-channel style — keyed by a PATTERN the model name contains
	// (ADR 0044) — and, since ADR 0057, the tool roster that model is offered. File-only, no
	// flag/env, like mcp-servers. Absent/empty ⇒ nothing the user configured matches any model, so
	// resolution falls back to apogee's shipped shape table and, failing that, to the zero profile
	// (native tool calls, no inline thinking, no roster deltas). A matching entry outranks every
	// shipped entry on each axis it SPELLS; an axis it leaves out defers to the shipped table and,
	// failing that, to the zero profile (ADR 0057 decision 5). The thinking axis defers in two
	// halves (ADR 0058) — the channel style and the effort dial — so an entry dialling only
	// `effort:` keeps the shipped channel style rather than wiping it.
	//
	// The retired GLOBAL `model-profile:` block this replaces is refused at startup with the map
	// spelling to paste (configmigrate.go): a profile is per-model now, so a config that still
	// spells it must be told rather than silently unread.
	ModelProfiles map[string]modelProfileConfig `yaml:"model-profiles"`
	// Present configures how a finished document is shown to the user (ADR 0019): the
	// presentation ladder's auto-open switch, the application that stands in for the OS opener,
	// whether that application may run on a document the MODEL named, and the doc server's port
	// and advertised host. File-only (no flag/env), like the blocks above. Absent ⇒ auto-open on,
	// no command override, no command on model documents, an ephemeral port and a detected host. A
	// pointer so an absent block falls through to those defaults rather than being an explicit
	// zero setting — which would read as `auto-open: false` and silently disable the rung the
	// whole feature exists for.
	Present *presentConfig `yaml:"present"`
	// SystemPromptText, SystemPromptFile and SystemPromptModels configure the system prompt
	// (ADR 0023) — the template apogee renders fresh per request and sends as the first system
	// message. File-only (no flag/env), like the blocks above; absent everywhere ⇒ no system
	// prompt at all (the promptless request apogee sent before ADR 0023).
	//
	// The first two are mutually exclusive spellings of ONE prompt: inline text, or a file to
	// read it from (`~` expands, and a relative path resolves against the apogee home this file
	// lives in). SystemPromptModels keys the RESOLVED model name to an entry using those same two
	// spellings; a matching entry REPLACES the global prompt whole, and an entry naming another
	// model is inert. They are three top-level keys rather than one `system-prompt:` block
	// because the common case — one inline prompt — is then one line, not three.
	//
	// SystemPromptLayers is the fourth key and the one that does not select: its entries APPEND to
	// whichever prompt the three above (or the embedded default) settled on, in listed order
	// (ADR 0067). Absent ⇒ nothing is appended, which is what every config written before the key
	// existed says.
	SystemPromptText   string                             `yaml:"system-prompt-text"`
	SystemPromptFile   string                             `yaml:"system-prompt-file"`
	SystemPromptModels map[string]systemPromptEntryConfig `yaml:"system-prompt-models"`
	SystemPromptLayers []systemPromptLayerConfig          `yaml:"system-prompt-layers"`
	// ContextFiles configures the workspace context files folded into the standing system content
	// at every session start — the AGENTS.md / CLAUDE.md behaviour. File-only (no flag/env), like
	// the system-prompt keys above, and it is a BLOCK rather than loose keys because the two keys
	// (the switch and the list) are meaningless apart. Absent ⇒ on, looking for AGENTS.md in the
	// workspace root. A pointer so an absent block falls through to that default rather than being
	// an explicit zero setting, which would read as `enable: false` and silently disable it.
	ContextFiles *contextFilesConfig `yaml:"context-files"`
	// CursorShape names the shape the prompt's caret is drawn with — block (the default) |
	// underline | bar. apogee draws the REAL terminal cursor, always steady, so this is the one
	// axis there is: nothing blinks, and the shape the terminal itself is configured with cannot be
	// inherited while a full-screen program runs (domain.ValidCursorShapeName says why). File-only (no
	// flag/env), like the blocks above. It stays a raw string here — ApplyConfig parses it once, so
	// an unknown name reaches startup as an error rather than being quietly dropped at the yaml
	// seam (the `ui.spinner` posture).
	CursorShape string `yaml:"cursor-shape"`
	// UI configures how the terminal UI presents itself — today the status-line spinner's animation,
	// its colour loop, and whether the scroll bars are painted. File-only (no
	// flag/env), like the blocks above. Absent ⇒ the renderer's default style with the colour loop on
	// and the scroll bar shown. A pointer so an absent block falls through to those defaults rather
	// than being an explicit zero setting, which would read as `spinner-color: false`.
	UI *uiConfig `yaml:"ui"`
	// Sessions bounds the session store: how old a saved session may get and how many may stand
	// before a startup sweep discards the rest — and names the other homes this apogee may watch and
	// the group its session files are shared with. File-only (no flag/env), like the blocks above — a
	// retention policy is a fact about this machine's disk, not about one invocation. Absent ⇒ both
	// rules off, which is a store that keeps everything (the shipped behaviour), no watched home and
	// no shared group. A pointer for the
	// `ui:` block's reason: an absent block falls through to those defaults rather than being an
	// explicit zero setting.
	Sessions *sessionsConfig `yaml:"sessions"`
}

// UnconfinedHost is one Host acknowledgement (CONTEXT: Host acknowledgement): the user's
// recorded claim that ONE named machine is disposable. ID is what platform.HostID() is
// matched against — the safety interlock that stops an acknowledgement travelling between
// machines unnoticed, NOT authentication: anyone who can edit the config can write any id.
// Acknowledged (a free-form date) and Note are for the human reading the file back months
// later; nothing resolves off them, so neither is required.
type UnconfinedHost struct {
	ID           string `yaml:"id"`
	Acknowledged string `yaml:"acknowledged"`
	Note         string `yaml:"note"`
}

// ServerEntry is one named upstream server (`servers:` in config.yaml): an endpoint this session
// can be moved to, plus what that server needs in order to be talked to. It is ONE type on disk
// and resolved (the UnconfinedHost posture) because there is nothing to map across — every field
// travels to the composition root exactly as the user wrote it.
//
// Name does three jobs with one value: it labels the entry for the user, it is the name the
// session is switched by, and it becomes the footer's host alias once the session is on that
// server — which is why it is required and must be unique (ADR 0036 decision 1: the alias of the
// server you are on is the name you call it). Endpoint is required for the obvious reason.
//
// Description is free text the user writes to say what this server IS — "fast local 27B, good at
// search and edits", "the big remote model" — and it exists for exactly one reader: the top-level
// model choosing a delegation's seat (ADR 0069). The orientation block relays it, and the
// `/sub-agents-server` picker shows it beside the name, so the sentence a human writes here is the
// sentence the model decides on. It is never validated and never parsed: apogee has nothing to
// check a description against, and a server nobody delegates to is free to carry one anyway.
//
// APIKey and Model are optional. An entry naming no key source at all sends no Authorization
// header, the keyless local-server default; an empty model leaves that server's discovery hint
// unset, so whatever it serves is bound. APIKey is FILE-ONLY on purpose: APOGEE_API_KEY is a
// single value and it overlays the key of the ONE entry this run starts on (ADR 0036 decision 6),
// so every other entry carries its own key here rather than borrowing that one. They carry
// `omitempty` because this type is also RENDERED into a config file — the legacy migration writes
// an entry through the marshaller (configmigrate.go) — and an optional field the user never set
// must not come back as an empty line in their file.
//
// APIKeyCmd and APIKeyEnv are the other two KEY SOURCES that same token can come from, so a
// server's key need not live in this file at all: `api-key-cmd:` is a command whose standard output
// IS the key (`pass show …`, `op read …`, `security find-generic-password …`), and `api-key-env:`
// is the NAME of an environment variable holding it. An entry names at most ONE of the three, and
// ValidateServers refuses a second on the duplicate-name reasoning: two sources for one value is a
// defect in the file rather than a precedence question, and any ranking that invited — literal over
// command, command over variable — would leave a key that is set, read by nobody, and silently
// ignored. Naming none is the keyless state, which is exactly why an empty ANSWER is never read as
// one: a command that exits non-zero, times out or prints nothing, and a variable that is unset or
// empty, are HARD ERRORS carrying this entry's name — a server the user pointed at a key for must
// not quietly go on to talk to it unauthenticated.
//
// Nothing here is resolved at load. A source runs at FIRST USE of that entry's key — the startup
// bind, a `/server` switch onto it, a delegation spawned against it, the probe or heartbeat built
// for it — and the answer is cached for the session, so a server nobody moves onto never runs its
// command and ValidateServers itself stays offline (the endpoint-probe reasoning: validation asks
// the file, never the machine). The command is split into argv and executed DIRECTLY, with no shell
// and no stdin — the `editor:` idiom — so a pipeline needs a wrapper script of the user's own, and
// a backend that must ask the human to unlock has to prompt through a GUI agent (pinentry-mac, the
// Keychain dialog) rather than through this terminal.
//
// PlaintextKeyOK is the answer "never, for this entry" to the startup offer that moves a literal
// `api-key:` into the OS secret store: apogee raises that offer once per run for every entry
// carrying a plaintext key, and this marker is what silences it here for good — consent recorded in
// the file, at ADR 0035's deliberate-edit grain. It is legal ONLY beside a literal `api-key:` and
// refused anywhere else: an entry whose key comes from a command or a variable, or from nowhere at
// all, has no plaintext key to be offered anything about, so the marker there would read as
// configured while doing nothing.
//
// LlamaLauncher is ADR 0029 decision 4's `llama-launcher:` key moved onto the entry it actually
// describes (2026-08-07): a launcher fronts ONE server, so a global key captured `/model` on every
// server of a multi-server config — including remote ones like OpenRouter, whose advertised-model
// discovery it overrode. Per entry, the integration is on only while the session is on THIS server.
// Three shapes, and no fourth:
//
//   - absent ⇒ off for this server (there is no `off` spelling; leaving the key out IS the off
//     state, and two spellings of one state invite drift).
//   - `auto` (any casing, surrounding space ignored) ⇒ the launcher's own default config path,
//     taken verbatim: `auto` is an explicit opt-in, so a machine without that file degrades at the
//     first verb naming the path rather than silently having no local-server verbs.
//   - anything else ⇒ that config file's path, `~` expanded.
//
// The value travels to the composition root exactly as written — only the root knows the launcher,
// so only the root can resolve `auto` (cmd/apogee/launcher.go's entryLauncherPath).
//
// ParallelAgents is ADR 0039 decision 2's cap on how many sub-agents this server may run at once,
// per entry because the width is a property of the SERVER (its slots), not of the session. It is
// the `context-window:` idiom — a PIN, never a preference discovery may overrule — and has three
// states, not four:
//
//   - absent (or 0, which yaml cannot tell from absent) ⇒ discover: the live server's `/props`
//     `total_slots`, and the entry's default width (DefaultParallelAgents) when it advertises
//     nothing — 4 for a KEYED entry (`api-key:`, `api-key-cmd:`, `api-key-env:` or `wire:
//     anthropic`, the shape a hosted server takes), 1 — strictly serial — for an unkeyed one.
//   - N ≥ 1 ⇒ pin N, whatever the server says; a pin of 1 is how a keyed server is held serial.
//   - negative ⇒ refused by ValidateServers; there is no meaning to give it.
//
// The trade the number buys is the server operator's and worth saying out loud: more parallel
// agents means a smaller context window each, since `--parallel N` splits one window into N slots
// (ADR 0024 — Apogee's numbers are per-slot-honest either way). A hosted server has no such split
// to protect — its slots are the provider's, not one machine's window — which is why its silence
// is read as four rather than one (ADR 0039 decision 2, amended 2026-09-19).
//
// Bypass is this entry's DELEGATION POSTURE (ADR 0045 decision 2), in the top-level key's shape
// verbatim: "delegations to this server run with this". A present key replaces the value the child
// would otherwise have inherited, and an absent one inherits the parent's LIVE value at spawn,
// exactly today's rule. It is a pointer for the reason the top-level key is one: an explicit
// `bypass: false` is a posture, not an absent key. It is legal on ANY entry, like `context-window:`
// below: which entry takes the delegations is the root `sub-agents-server:` key's answer and it
// moves in a running session, so the posture is written where the server is described and applies
// whenever that entry is the target. Posture rides the ROUTING, so where the parent itself happens to be running is irrelevant
// to what its children run as.
//
// ContextWindow PINS this server's per-slot context window in tokens — the top-level
// `context-window:` key, per entry, and the same three states `parallel-agents` has: absent (or 0,
// which yaml cannot tell from absent) ⇒ whatever the heartbeat observes stands, N ≥ 1 ⇒ that number
// whatever the server advertises, negative ⇒ refused by ValidateServers. It is legal on ANY entry
// because it describes the server, the way `model:` does, and three seams read it: the Delegation
// target it was added for (ADR 0045 decision 3), a session's own `/server` switch, and the BIND that
// puts a session on a server in the first place — the last two carrying the entry's window onto the
// engine beside the entry's reply cap (ResolveContextWindow, ADR 0046's same "the bound is a
// property of the slot" reasoning). It earns its keep in all three: a cloud endpoint advertises no
// window at all, so the pin is how such a server is usable at all — as a Sub-agent server, as one a
// session moves onto, or as the one a session starts on.
//
// WorkingWindow BOUNDS the room a session on this server actually works in, in tokens — the
// top-level `working-window:` key, per entry, and the `context-window:` idiom's three states with
// one difference in what the number means: it is a soft ceiling INSIDE the window above, not a
// second statement of it. Absent (or 0) ⇒ this entry bounds nothing of its own and the top-level
// key answers; N ≥ 1 ⇒ the Budget and every reducer that reads it work in N tokens whatever the
// server advertises; negative ⇒ refused by ValidateServers. It rides the entry for the window pin's
// reason — how much room is affordable is a property of the SLOT, and a 1M-window server is exactly
// the entry that wants one — and it is refused when it exceeds this entry's own `context-window:`
// pin, where it would be a ceiling above the roof it is meant to sit under.
//
// MaxOutputTokens PINS the ceiling on ONE reply from this server, in tokens — the number the engine
// states on the wire so a reply stops at a bound it chose rather than at the server's context wall
// (ADR 0046). It is the `context-window:` idiom verbatim, with the same three states and no fourth:
//
//   - absent (or 0, which yaml cannot tell from absent) ⇒ the engine derives the cap from the reply
//     room the Budget already reserves out of the window.
//   - N ≥ 1 ⇒ cap every reply at N tokens, whatever the window says.
//   - negative ⇒ refused by ValidateServers; there is no meaning to give it.
//
// It rides the entry for the reason the window it is derived from does: the ceiling is a property of
// the SLOT, not of the session, so a session moved to another server takes that server's number. And
// it earns its keep exactly where the derivation cannot reach — a cloud endpoint advertises no
// window at all, so the reserve it would derive from is unknown and the cap falls to its clamp
// floor; the pin is the only way to let such a server answer at length.
//
// ResponseReserve is the top-level `response-reserve:` key, per entry: how much of THIS server's
// window is held back for the model's REPLY, as a fraction of it (`response-reserve: 0.2` ⇒ a
// fifth). It rides the entry on the reply cap's reasoning one step earlier — the split is a property
// of the SLOT the reply has to fit in, so a session moved onto a server that answers at length
// divides that server's window its way rather than the way the last server's was divided. Three
// states, the `context-window:` idiom with one difference:
//
//   - absent (or 0, which yaml cannot tell from absent) ⇒ the top-level `response-reserve:` key
//     answers, and unset there too apogee's own built-in 0.20 share stands.
//   - 0 < F < 1 ⇒ hold that share of this server's window back, whatever the top-level key says.
//   - anything else — negative, 1 or more, NaN ⇒ refused by ValidateServers on the top-level key's
//     own range rule: a share of 1 holds the whole window back and leaves no prompt to send.
//
// The difference is the fall-through. Unlike the reply cap beside it, this key HAS a top-level key
// to defer to (ResolveResponseReserve, the ranks ResolveContextWindow spells), because how a window
// is divided is a tuning fact about the RUN that one server may want stated differently — a
// thinking model that writes long answers earns a bigger share on the entry that serves it without
// costing every other server history.
//
// LaunchProfile names the llama-launcher Launch profile the interactive TUI comes back on when it
// starts on this entry and nothing is serving there yet. apogee writes it itself on a profile-load
// commit while `remember-model:` is on — which is what makes "pick a model, come back on it
// tomorrow" true of a launcher-fronted server — and it is as hand-settable as any other key here,
// so a config can arrive with the choice already made. It rides an entry that carries
// `llama-launcher:`, because the profile is loaded THROUGH that launcher and an entry with none has
// nothing to actuate it (ValidateServers refuses that pairing). A plain multi-model server records
// its choice in `model:` instead: same feature, the key each server class already has for it.
// Whether the named profile still EXISTS is not asked here — the launcher's config is read fresh at
// use time (ADR 0029 D4), so a profile renamed since is a note at startup, not a refusal to start.
//
// EffortDialect is which wire shape this server reads a thinking-effort intent in, for the servers
// passive detection cannot see (ADR 0060 decision 3). `auto` — the default, and what an absent key
// means — leaves the two tells discovery already reads to answer: llama.cpp's chat template, an
// OpenAI-shaped `/v1/models` `reasoning` object. `kwargs`, `reasoning` and `openai` each FORCE one
// of the three sighted dialects and, with it, the verdict that the dial exists at all, so the
// picker and the footer segment come back on a server that advertises nothing — which is what
// reaches OpenAI's own o-series and gpt-5, Groq, and a self-hosted vLLM/SGLang/TGI that honours the
// template kwargs but serves no `/props`. `off` forces the opposite verdict: no effort is sent at
// all, the escape hatch for a server that errors on a kwarg it does not know. The key names a
// DIALECT, never a model family — it is the fallback ADR 0050 decision 2 anticipated, one statement
// per endpoint, and not a table of who speaks what.
//
// Wire is which request/response protocol family this server speaks — the codec the provider
// Client encodes a request in and decodes the stream with (ADR 0078). `openai` — the default, and
// what an absent key means — is the chat-completions wire every entry spoke before the key existed:
// `/v1/chat/completions`, `Authorization: Bearer`, the OpenAI stream. `anthropic` is the Messages
// wire: `/v1/messages`, `x-api-key`, Anthropic's event stream, and `GET /v1/models` for discovery
// with no `/props` behind it. The wire is a property of the ENDPOINT, never of the model served
// there, which is why it sits on the entry beside `endpoint:` rather than in a model profile — and
// it is why the two keys do not compose freely: the anthropic wire carries the thinking-effort
// dial in exactly one spelling (`output_config.effort`), so an `effort-dialect:` on an anthropic
// entry would name a wire the request never travels on, and ValidateServers refuses the pair
// rather than letting one key silently outrank the other.
//
// APIPrefix is the path this server's standard API hangs off (`api-prefix:`) — the part between
// `endpoint:` and `chat/completions`, `models` or `messages`, on either wire. "" — the key absent,
// and the stored zero value — is `/v1`, the path every entry was dialled on before the key existed;
// a bare `/` means no prefix at all, for a server such as GitHub Copilot that serves
// `/chat/completions` and `/models` at its root. No default is ever filled in here: the zero value
// keeps meaning `/v1`, and `/` is stored as written, so the two never collapse into one spelling.
// canonicaliseServers trims a trailing slash (`/api/v2/` is `/api/v2`) and ValidateServers refuses
// a value that is not a plain path. llama.cpp's `/props` is not under the prefix — it is not part
// of the standard API.
//
// RequestExtra is the entry's opaque request-body passthrough (`request-extra:`, ADR 0085): a YAML
// mapping apogee never interprets, overlaid on every request body the entry's Client encodes, so a
// provider's own routing or sampling knob (OpenRouter's `provider:` block, a vendor flag) reaches
// the upstream without apogee learning its name. It is carried past the decode as canonical JSON —
// see RequestExtra for why a string rather than a map.
//
// Price is what this server charges per 1M tokens (`price:`), in the root `currency:` label: the
// rates a call's usage is priced at, so a server without one is simply not costed. It is a value
// struct for RequestExtra's reason — ServerEntry is compared with `!=` — and see Price for how a
// rate the file left out is told apart from a rate of 0.
//
// StreamIdleTimeout is this server's own `stream-idle-timeout:`, the raw text the file wrote — how
// long a streamed reply from THIS server may sit silent before the request is cut and re-sent. It
// overrides the top-level key for this server alone: a slow-prefill box states a longer window, or
// 0 to turn the cut off, while every other server keeps the root's. "" is the key absent; the text
// is held rather than a parsed time.Duration because yaml cannot tell an absent duration from an
// explicit 0, and 0 is a value here (off), not the absence. ValidateServers reads it through
// ParseStreamIdleTimeout, and ResolveStreamIdleTimeout answers the window a session on this entry
// runs with.
//
// Vision is the entry's opt-in to image input (`vision: true`): only a server that states it is
// ever sent an image. Without it, a new image is refused before any request goes out, and an image
// already in the history goes to that server as an `[image omitted: <name>]` line instead. It is
// never detected — a server's `/props` does not say whether the model it serves reads images.
//
// Fallback is the entry's ordered list of stand-in servers (`fallback:`, ADR 0105): the names of
// other `servers:` entries a seat on THIS server moves to, first live one first, when this server
// fails mid-Turn for an upstream fault and does not come back within FallbackAfter. It is held as a
// comparable FallbackList rather than a slice for RequestExtra's reason — ServerEntry is compared
// with `!=` — and ValidateServers refuses a name no entry carries, the entry's own name and a name
// listed twice. The list is read on the failed entry alone: a fallback's own `fallback:` is never
// followed, so the walk cannot chain or loop.
//
// FallbackAfter is the grace (`fallback-after:`) a failed seat waits for this server to answer its
// heartbeat again before it moves to the first fallback, as the raw text the file wrote: "" is the
// key absent, which ParseFallbackAfter reads as two minutes. Unlike `stream-idle-timeout:` a 0 is
// not a value here — a grace of nothing would move the seat on the first blip the re-stream budget
// already rides out — so 0 and a negative length are refused. It means nothing without a
// `fallback:` list and is then simply never read.
//
// Ephemeral marks the entry a raw `--endpoint`/`APOGEE_ENDPOINT` override builds for one run (ADR
// 0036 decision 6), and the `/server` row synthesized from it (upstreamChoices): an entry that is
// nowhere in `servers:`, so advice that names the file has to tell the user to add one. It is never
// read from or written to the file — `yaml:"-"` — because the file holds configured entries only.
type ServerEntry struct {
	Name              string       `yaml:"name"`
	Endpoint          string       `yaml:"endpoint"`
	Description       string       `yaml:"description,omitempty"`
	APIKey            string       `yaml:"api-key,omitempty"`
	APIKeyCmd         string       `yaml:"api-key-cmd,omitempty"`
	APIKeyEnv         string       `yaml:"api-key-env,omitempty"`
	PlaintextKeyOK    bool         `yaml:"plaintext-key-ok,omitempty"`
	Model             string       `yaml:"model,omitempty"`
	LlamaLauncher     string       `yaml:"llama-launcher,omitempty"`
	LaunchProfile     string       `yaml:"launch-profile,omitempty"`
	ParallelAgents    WholeCount   `yaml:"parallel-agents,omitempty"`
	Bypass            *bool        `yaml:"bypass,omitempty"`
	ContextWindow     TokenCount   `yaml:"context-window,omitempty"`
	WorkingWindow     WholeCount   `yaml:"working-window,omitempty"`
	MaxOutputTokens   WholeCount   `yaml:"max-output-tokens,omitempty"`
	ResponseReserve   float64      `yaml:"response-reserve,omitempty"`
	StreamIdleTimeout string       `yaml:"stream-idle-timeout,omitempty"`
	EffortDialect     string       `yaml:"effort-dialect,omitempty"`
	Wire              string       `yaml:"wire,omitempty"`
	APIPrefix         string       `yaml:"api-prefix,omitempty"`
	RequestExtra      RequestExtra `yaml:"request-extra,omitempty"`
	Price             Price        `yaml:"price,omitempty"`
	Vision            bool         `yaml:"vision,omitempty"`
	Fallback          FallbackList `yaml:"fallback,omitempty"`
	FallbackAfter     string       `yaml:"fallback-after,omitempty"`
	Ephemeral         bool         `yaml:"-"`
}

// RequestExtra is a server entry's `request-extra:` mapping as the rest of apogee holds it: the
// canonical JSON of the object the file wrote (keys sorted, by encoding/json), or "" when the key
// is absent. It is a comparable string rather than a map[string]any because ServerEntry — and the
// domain.Config and delegation target it is copied onto — is compared with `!=` across the tree;
// a map field would make every one of those comparisons a compile error or, behind an interface,
// a runtime panic. Nested maps exist only inside the decoder below.
//
// Being a string KIND is also what keeps the unknown-key walk (unknownkeys.go) quiet: the walk
// descends only struct-shaped schema types, so neither `request-extra` itself nor any key inside
// the passthrough is ever announced as unknown — the keys in there are the provider's, not ours.
type RequestExtra string

// UnmarshalYAML accepts exactly a mapping and stores its canonical JSON. Any other shape — a scalar,
// a list — is refused, and so is a mapping JSON cannot represent: a mapping anywhere inside it,
// lists included, with a key YAML does not read as a string (`1:`, `true:`; a quoted `"1":` is a
// string), which nonStringKeyInside finds itself rather than leaving to encoding/json — Go 1.27's
// marshals such a key as its text where 1.26 refused it — and a `.nan` or `.inf` anywhere inside,
// which json.Marshal still refuses. Both refusals are requestExtraErrors, which
// ServerEntry.UnmarshalYAML completes with the entry's name, because yaml.v3 hands a field's
// Unmarshaler the value node alone.
//
// An explicit `null` never reaches here — yaml.v3 short-circuits it before it looks for an
// Unmarshaler — so ServerEntry.UnmarshalYAML refuses that one itself.
func (r *RequestExtra) UnmarshalYAML(node *yaml.Node) error {
	node = resolveAlias(node)
	if node.Kind != yaml.MappingNode {
		return &requestExtraError{line: node.Line, reason: "is not a mapping — write the keys to " +
			"add to every request body this server is sent, as a block (request-extra: {provider: " +
			"{order: [x]}}), or remove the key"}
	}
	var value any
	if err := node.Decode(&value); err != nil {
		return &requestExtraError{line: node.Line, reason: "does not decode: " + err.Error()}
	}
	const notJSON = "cannot be sent as JSON — every key must be a string and every number finite"
	if nonStringKeyInside(value) {
		return &requestExtraError{line: node.Line, reason: notJSON}
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return &requestExtraError{line: node.Line, reason: notJSON + " (" + err.Error() + ")"}
	}
	*r = RequestExtra(canonical)
	return nil
}

// nonStringKeyInside reports whether value, as yaml.v3 decoded it into an `any`, holds a mapping
// with a key that is not a string at any depth, inside a list included. yaml.v3 decodes a mapping
// whose every key is a string as map[string]any and any other mapping as map[any]any, so meeting a
// map[any]any anywhere is the whole test.
func nonStringKeyInside(value any) bool {
	switch v := value.(type) {
	case map[any]any:
		return true
	case map[string]any:
		for _, inner := range v {
			if nonStringKeyInside(inner) {
				return true
			}
		}
	case []any:
		for _, inner := range v {
			if nonStringKeyInside(inner) {
				return true
			}
		}
	}
	return false
}

// MarshalYAML writes the passthrough back as the mapping it was read from, so a ServerEntry that is
// ever re-rendered into a config file round-trips instead of landing as a JSON string the decoder
// above would refuse. "" never reaches here under the field's omitempty; it renders as null anyway.
func (r RequestExtra) MarshalYAML() (any, error) {
	if r == "" {
		return nil, nil
	}
	var value any
	if err := json.Unmarshal([]byte(r), &value); err != nil {
		return nil, fmt.Errorf("request-extra: %w", err)
	}
	return value, nil
}

// requestExtraError is a `request-extra:` refusal still missing the entry it belongs to: the value
// node knows its line and nothing about the entry around it.
type requestExtraError struct {
	line   int
	reason string
}

func (e *requestExtraError) Error() string {
	return fmt.Sprintf("request-extra: (line %d) %s", e.line, e.reason)
}

// requestExtraReservedKeys are the top-level body keys `request-extra:` may not name, because the
// encoder owns them: the model, the conversation, the streaming switch and its options, the tool
// menu and the Anthropic system prompt. Overlaying any of them — even deleting one with `null` —
// would change what the session is rather than add a provider knob beside it (ADR 0085).
var requestExtraReservedKeys = []string{
	"model", "messages", "stream", "stream_options", "tools", "system",
}

// FallbackList is a server entry's `fallback:` list as the rest of apogee holds it: the canonical
// JSON array of the names the file wrote, each trimmed, in the file's order — or "" when the key is
// absent. It is a comparable string rather than a []string for RequestExtra's reason: ServerEntry,
// and every value the list is later copied onto (the engine's Config, a delegation target, an
// upstream spec), is compared with `!=`, and a slice field would make each of those comparisons a
// compile error. JSON rather than a joined string with a separator because a server's name is free
// text, so no separator character is one a name cannot hold. Names reads it back.
//
// Being a string KIND keeps the unknown-key walk (unknownkeys.go) from descending into it, as it
// does for RequestExtra.
type FallbackList string

// NewFallbackList builds the list from names in the order given, each trimmed — the constructor a
// caller holding the names in memory uses, and the one the decoder below canonicalises through. No
// names is the absent list.
func NewFallbackList(names ...string) FallbackList {
	if len(names) == 0 {
		return ""
	}
	trimmed := make([]string, len(names))
	for i, name := range names {
		trimmed[i] = strings.TrimSpace(name)
	}
	canonical, err := json.Marshal(trimmed)
	if err != nil {
		return "" // unreachable: a []string always marshals
	}
	return FallbackList(canonical)
}

// Names returns the fallback servers' names in the order they are tried, or nil for the absent
// list. A value that is not a JSON array of strings — only a hand-built FallbackList can carry one,
// and ValidateServers refuses it — reads as nil too, so a reader never walks a list it cannot trust.
func (f FallbackList) Names() []string {
	names, err := f.parse()
	if err != nil {
		return nil
	}
	return names
}

// parse reads the canonical JSON back, refusing a value that is not an array of strings.
func (f FallbackList) parse() ([]string, error) {
	if f == "" {
		return nil, nil
	}
	var names []string
	if err := json.Unmarshal([]byte(f), &names); err != nil {
		return nil, err
	}
	return names, nil
}

// UnmarshalYAML accepts exactly a non-empty sequence of scalars, each a server name that is not
// only whitespace. Any other shape — a lone scalar, a mapping, an empty list, a nested list or a
// null item — is refused as a fallbackError, which ServerEntry.UnmarshalYAML completes with the
// entry's name. Whether a name names a server is ValidateServers' question, since only the whole
// list of entries can answer it.
//
// An explicit `null` never reaches here — yaml.v3 short-circuits it before it looks for an
// Unmarshaler — so ServerEntry.UnmarshalYAML refuses that one itself.
func (f *FallbackList) UnmarshalYAML(node *yaml.Node) error {
	node = resolveAlias(node)
	if node.Kind != yaml.SequenceNode {
		return &fallbackError{line: node.Line, reason: "is not a list — write the names of the servers to " +
			"move to, in the order to try them, as a list (fallback: [backup]), or remove the key"}
	}
	if len(node.Content) == 0 {
		return &fallbackError{line: node.Line, reason: "is empty — name at least one other servers: entry " +
			"to move to, or remove the key"}
	}
	names := make([]string, 0, len(node.Content))
	for _, item := range node.Content {
		item = resolveAlias(item)
		if item.Kind != yaml.ScalarNode || item.ShortTag() == "!!null" || strings.TrimSpace(item.Value) == "" {
			return &fallbackError{line: item.Line, reason: "holds an item that is not a server name — " +
				"each item is the name of another servers: entry"}
		}
		names = append(names, item.Value)
	}
	*f = NewFallbackList(names...)
	return nil
}

// MarshalYAML writes the list back as the YAML sequence it was read from, so a ServerEntry that is
// re-rendered into a config file round-trips instead of landing as a JSON string the decoder above
// would refuse. "" never reaches here under the field's omitempty; it renders as null anyway.
func (f FallbackList) MarshalYAML() (any, error) {
	if f == "" {
		return nil, nil
	}
	names, err := f.parse()
	if err != nil {
		return nil, fmt.Errorf("fallback: %w", err)
	}
	return names, nil
}

// fallbackError is a `fallback:` refusal still missing the entry it belongs to, for
// requestExtraError's reason.
type fallbackError struct {
	line   int
	reason string
}

func (e *fallbackError) Error() string {
	return fmt.Sprintf("fallback: (line %d) %s", e.line, e.reason)
}

// validateFallback refuses a `fallback:` list that names something no fallover could move to: a name
// no `servers:` entry carries (known holds every entry's name), the entry's own name, and a name
// listed twice. Each refusal names the bad name. It also refuses a value that is not a list of
// names, which only a hand-built entry can carry — the decoder produces nothing else.
func validateFallback(self string, list FallbackList, known map[string]struct{}) error {
	names, err := list.parse()
	if err != nil {
		return errors.New("is not a list of server names — write the names of the servers to move to, " +
			"as a list, or remove the key")
	}
	listed := make(map[string]struct{}, len(names))
	for _, name := range names {
		switch _, isRepeat := listed[name]; {
		case strings.TrimSpace(name) == "":
			return errors.New("holds a name that is only whitespace — each item is the name of another " +
				"servers: entry")
		case name == self:
			return fmt.Errorf("names %q, this entry itself — a server cannot stand in for itself, so "+
				"name another servers: entry", name)
		case isRepeat:
			return fmt.Errorf("names %q twice — each fallback is tried once, in order, so list it once",
				name)
		}
		if _, ok := known[name]; !ok {
			return fmt.Errorf("names %q, which no servers: entry is called — give the name of another "+
				"entry in servers:, or remove it from the list", name)
		}
		listed[name] = struct{}{}
	}
	return nil
}

// Price is a server entry's `price:` block: what one million tokens cost on that server, in the
// root `currency:` label. Input is the rate for prompt tokens, Output for generated ones, and
// CachedInput for prompt tokens the server served from its cache — optional, because most servers
// either have no cache discount or bill it at the input rate (CachedInputRate).
//
// It holds no pointer, map or slice, because ServerEntry is compared with `!=`; the Has* flags are
// what tell a rate the file left out from a rate of 0, which is a real price (a free tier, a local
// box). They carry no yaml name, so the unknown-key walk (unknownkeys.go) knows exactly the three
// rate keys and stays silent on a priced entry. The zero Price is "no price:" — IsStated says so.
//
// The decoder (UnmarshalYAML) refuses the SHAPES no price can have: a non-mapping, an empty block,
// a key that is not one of the three rates, a rate stated twice or written as anything but a
// number. What a well-shaped block can still get wrong — a required rate missing, a rate negative
// or not finite — is ValidateServers' refusal (validatePrice), so a hand-built entry is checked by
// the same rule a decoded one is.
type Price struct {
	Input          float64 `yaml:"input"`
	Output         float64 `yaml:"output"`
	CachedInput    float64 `yaml:"cached-input"`
	HasInput       bool    `yaml:"-"`
	HasOutput      bool    `yaml:"-"`
	HasCachedInput bool    `yaml:"-"`
}

// IsStated reports whether the entry carries a `price:` block at all — whether calls to the
// server are costed.
func (p Price) IsStated() bool {
	return p.HasInput || p.HasOutput || p.HasCachedInput
}

// CachedInputRate is the rate a cached prompt token is priced at: the stated `cached-input:`, else
// the input rate, since a server that names no discount charges a cached token as any other.
func (p Price) CachedInputRate() float64 {
	if p.HasCachedInput {
		return p.CachedInput
	}
	return p.Input
}

// IsZero reports whether the block is absent, so the encoder's `omitempty` drops an unpriced entry's
// `price:` key by the same rule IsStated reads, not by comparing the struct field by field.
func (p Price) IsZero() bool {
	return !p.IsStated()
}

// MarshalYAML writes the block back as the mapping UnmarshalYAML reads: only the rates whose Has*
// flag is set, in input, output, cached-input order, so an omitted `cached-input:` stays omitted
// (and keeps falling back to the input rate) while a stated rate of 0 survives as a price. An
// unpriced block never reaches here under ServerEntry's omitempty; it renders as null anyway.
func (p Price) MarshalYAML() (any, error) {
	if !p.IsStated() {
		return nil, nil
	}
	var rendered struct {
		Input       *float64 `yaml:"input,omitempty"`
		Output      *float64 `yaml:"output,omitempty"`
		CachedInput *float64 `yaml:"cached-input,omitempty"`
	}
	if p.HasInput {
		rendered.Input = &p.Input
	}
	if p.HasOutput {
		rendered.Output = &p.Output
	}
	if p.HasCachedInput {
		rendered.CachedInput = &p.CachedInput
	}
	return rendered, nil
}

// UnmarshalYAML reads a `price:` mapping rate by rate. Its refusals are priceErrors, which
// ServerEntry.UnmarshalYAML completes with the entry's name, because yaml.v3 hands a field's
// Unmarshaler the value node alone; an explicit `null` never reaches here (yaml.v3 short-circuits
// it), so ServerEntry.UnmarshalYAML refuses that one itself.
func (p *Price) UnmarshalYAML(node *yaml.Node) error {
	node = resolveAlias(node)
	if node.Kind != yaml.MappingNode {
		return &priceError{line: node.Line, reason: "is not a mapping — write the rates per 1M tokens " +
			"as a block (price: {input: 3, output: 15}), or remove the key"}
	}
	if len(node.Content) == 0 {
		return &priceError{line: node.Line, reason: "is empty — give the input and output rates per " +
			"1M tokens, or remove the key"}
	}
	var price Price
	for i := 0; i+1 < len(node.Content); i += 2 {
		keyNode, valueNode := node.Content[i], resolveAlias(node.Content[i+1])
		rate, stated := price.rateField(keyNode.Value)
		switch {
		case rate == nil:
			return &priceError{line: keyNode.Line, reason: fmt.Sprintf("names %q, which is not a rate — "+
				"price takes input, output and cached-input, each per 1M tokens; or remove the key",
				keyNode.Value)}
		case *stated:
			return &priceError{line: keyNode.Line, reason: fmt.Sprintf("states %s twice — keep the one "+
				"rate this server charges, or remove the key", keyNode.Value)}
		case valueNode.ShortTag() == "!!null":
			return &priceError{line: valueNode.Line, reason: fmt.Sprintf("%s: is empty — give the rate "+
				"per 1M tokens, 0 for free, or remove the key", keyNode.Value)}
		}
		if err := valueNode.Decode(rate); err != nil {
			return &priceError{line: valueNode.Line, reason: fmt.Sprintf("%s: %q is not a number — give "+
				"the rate per 1M tokens, for example 0.5, or remove the key", keyNode.Value, valueNode.Value)}
		}
		*stated = true
	}
	*p = price
	return nil
}

// rateField returns the rate and the presence flag a `price:` key names, nil for any other key.
func (p *Price) rateField(key string) (*float64, *bool) {
	switch key {
	case "input":
		return &p.Input, &p.HasInput
	case "output":
		return &p.Output, &p.HasOutput
	case "cached-input":
		return &p.CachedInput, &p.HasCachedInput
	default:
		return nil, nil
	}
}

// priceError is a `price:` refusal still missing the entry it belongs to, requestExtraError's twin.
type priceError struct {
	line   int
	reason string
}

func (e *priceError) Error() string {
	return fmt.Sprintf("price: (line %d) %s", e.line, e.reason)
}

// validatePrice refuses a `price:` block a call could not be priced by: one missing the input or
// the output rate — both are needed to price any call — or one stating a rate that is negative,
// NaN or infinite. An entry with no block is not a defect; it is simply not costed.
func validatePrice(p Price) error {
	if !p.IsStated() {
		return nil
	}
	if !p.HasInput {
		return errors.New("has no input rate — give what 1M prompt tokens cost on this server, or " +
			"remove the key")
	}
	if !p.HasOutput {
		return errors.New("has no output rate — give what 1M generated tokens cost on this server, " +
			"or remove the key")
	}
	for _, rate := range []struct {
		key    string
		value  float64
		stated bool
	}{
		{"input", p.Input, true},
		{"output", p.Output, true},
		{"cached-input", p.CachedInput, p.HasCachedInput},
	} {
		if rate.stated && !isPriceRate(rate.value) {
			return fmt.Errorf("%s: %v is not a rate — give a finite number per 1M tokens, 0 or more, "+
				"or remove the key", rate.key, rate.value)
		}
	}
	return nil
}

// isPriceRate reports whether rate can price tokens: finite and not negative.
func isPriceRate(rate float64) bool {
	return !math.IsNaN(rate) && !math.IsInf(rate, 0) && rate >= 0
}

// UnmarshalYAML decodes a `servers:` entry and names the entry in a `request-extra:`, `price:` or
// `fallback:` refusal, which the fields' own Unmarshalers cannot do. Every other decode error passes
// through untouched.
func (e *ServerEntry) UnmarshalYAML(node *yaml.Node) error {
	type plain ServerEntry
	if err := node.Decode((*plain)(e)); err != nil {
		var extra *requestExtraError
		if errors.As(err, &extra) {
			return fmt.Errorf("servers: entry %q: %w", entryNameOf(node), extra)
		}
		var price *priceError
		if errors.As(err, &price) {
			return fmt.Errorf("servers: entry %q: %w", entryNameOf(node), price)
		}
		var fallback *fallbackError
		if errors.As(err, &fallback) {
			return fmt.Errorf("servers: entry %q: %w", entryNameOf(node), fallback)
		}
		return err
	}
	if value, ok := mappingValue(node, "request-extra"); ok && value.ShortTag() == "!!null" {
		return fmt.Errorf("servers: entry %q: %w", entryNameOf(node),
			&requestExtraError{line: value.Line, reason: "is empty — write the keys to add to every " +
				"request body this server is sent, or remove the key"})
	}
	if value, ok := mappingValue(node, "price"); ok && value.ShortTag() == "!!null" {
		return fmt.Errorf("servers: entry %q: %w", entryNameOf(node),
			&priceError{line: value.Line, reason: "is empty — give the input and output rates per 1M " +
				"tokens, or remove the key"})
	}
	if value, ok := mappingValue(node, "fallback"); ok && value.ShortTag() == "!!null" {
		return fmt.Errorf("servers: entry %q: %w", entryNameOf(node),
			&fallbackError{line: value.Line, reason: "is empty — name at least one other servers: entry " +
				"to move to, or remove the key"})
	}
	return nil
}

// entryNameOf reads a `servers:` entry's `name:` straight off its node, for a refusal raised before
// the decoded entry can be trusted to carry it.
func entryNameOf(node *yaml.Node) string {
	if value, ok := mappingValue(node, "name"); ok {
		return strings.TrimSpace(value.Value)
	}
	return ""
}

// mappingValue returns the value node a mapping node holds under key, aliases followed.
func mappingValue(node *yaml.Node, key string) (*yaml.Node, bool) {
	node = resolveAlias(node)
	if node.Kind != yaml.MappingNode {
		return nil, false
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return resolveAlias(node.Content[i+1]), true
		}
	}
	return nil, false
}

// validateRequestExtra refuses a passthrough that names a key the encoder owns, at the top level
// only — a nested `model` inside a provider's own block is that provider's business. A reserved key
// is refused whatever its value, `null` included: under the merge's RFC 7396 semantics a `null`
// DELETES the key, which would strip the model or the conversation from the request. It also
// refuses a value that is not a JSON object, which only a hand-built entry can carry — the decoder
// produces nothing else.
func validateRequestExtra(extra RequestExtra) error {
	if extra == "" {
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(extra), &fields); err != nil || fields == nil {
		return errors.New("is not a mapping — write the keys to add to every request body this " +
			"server is sent, as a block, or remove the key")
	}
	for _, key := range requestExtraReservedKeys {
		if _, taken := fields[key]; taken {
			return fmt.Errorf("names %q, which apogee writes itself — request-extra adds keys beside "+
				"the request apogee builds and may not replace or delete %s", key,
				strings.Join(requestExtraReservedKeys, ", "))
		}
	}
	return nil
}

// canonicaliseServers trims the whitespace around every entry's `name:` and `endpoint:`, so the
// decoded list is the canonical one: the form that is stored is the form that is deduped, selected,
// aliased and dialled. A padded value is never a refusal — YAML strips the padding off a plain
// scalar by itself, so the only way one reaches the decoder is a quoted `name: " box "`, and reading
// that as `box` is what every layer below already assumed it could.
//
// It runs on BOTH readers of a config file: parseConfigFile, which every Driver loads through, and
// the edit transaction (verifiedEdit, configedit.go), which parses the same bytes for itself. They
// have to agree, because an entry edit locates the entry by a name a caller is holding in memory —
// already canonical — against the list the transaction just parsed.
//
// The entry's `description:` is trimmed on the same footing, for a reason of its own: it is free text
// nothing validates, so padding would never be refused — it would simply travel, into the orientation
// line the model reads its seat choice off and into the picker row beside the name (ADR 0069).
//
// The entry's `api-prefix:` loses its trailing slashes (canonicalAPIPrefix), so `/api/v2/` and
// `/api/v2` are one prefix. It is not trimmed of whitespace: a padded prefix is a defect
// ValidateServers refuses, never a spelling read as a clean one.
//
// Nothing here rewrites the document: the file keeps the padding the user wrote, and only the
// in-memory view is canonical.
func canonicaliseServers(fc *fileConfig) {
	for i := range fc.Servers {
		fc.Servers[i].Name = strings.TrimSpace(fc.Servers[i].Name)
		fc.Servers[i].Endpoint = strings.TrimSpace(fc.Servers[i].Endpoint)
		fc.Servers[i].Description = strings.TrimSpace(fc.Servers[i].Description)
		fc.Servers[i].APIPrefix = canonicalAPIPrefix(fc.Servers[i].APIPrefix)
	}
}

// canonicalAPIPrefix trims the trailing slashes off an entry's `api-prefix:` value and nothing
// else. The empty value stays empty — it is `/v1` by omission, never filled in — and a value made
// only of slashes stays `/`, the stored spelling of "no prefix", rather than trimming down to the
// empty value and silently meaning `/v1`.
func canonicalAPIPrefix(prefix string) string {
	if prefix == "" {
		return ""
	}
	if trimmed := strings.TrimRight(prefix, "/"); trimmed != "" {
		return trimmed
	}
	return "/"
}

// ValidateServers rejects an entry that could never be switched to, at the startup boundary where
// the message can count the entry out for the user: one with no name (nothing to select it by, and
// nothing for the footer to call it), one with no endpoint (nothing to talk to), and one whose
// name an earlier entry already took — a name resolves to ONE server, so a repeat is a defect in
// the file rather than a preference between two entries.
//
// The entries it sees are already canonical — canonicaliseServers trimmed every `name:` and
// `endpoint:` at the decode, on both readers of the file — so the dedup below compares the same
// form selection and the wire will later compare, and a padded name is a duplicate rather than a
// second entry that can never be reached.
//
// It runs over the whole list rather than stopping at the first usable entry, on the
// contextFilesSettings.validate reasoning: a defect in the file outlives the day it was written,
// and a typo found months later has lost its context. What is deliberately NOT checked is whether
// an endpoint answers — that is what the heartbeat asks, live, and a server that is merely off
// today must still be listed.
//
// The entry's KEY SOURCE carries three defects of its own. Setting more than one of `api-key:`,
// `api-key-cmd:` and `api-key-env:` is refused with every set key named, on the duplicate-name
// reasoning again: one key comes from ONE place, so a second source is a defect in the file rather
// than a precedence to resolve. A whitespace-only `api-key-cmd:` or `api-key-env:` is refused on
// the `llama-launcher:` reasoning — it reads as configured while naming nothing, and the file's
// spelling for "no key source" is leaving all three keys out. And `plaintext-key-ok: true` is
// refused on an entry carrying no literal `api-key:`, because that marker's whole job is to silence
// the offer to migrate a plaintext key such an entry does not have. What is deliberately NOT done
// is running the command or reading the variable: the key is a first-use question — this run may
// never move onto that entry — and validation stays offline for the reason it never probes an
// endpoint.
//
// The entry's optional `llama-launcher:` value is checked on the same footing, and for the same
// three defects the retired top-level key was checked for: a value that is only whitespace reads
// as configured but names nothing; a value carrying a URL scheme is the one confusion this key
// invites (a launcher on another machine is an `mcp-servers:` entry, not a local file path); and
// `off` is refused because absent is already the off state, so accepting a second spelling of it
// would let two files mean the same thing differently. Whether the named file EXISTS is
// deliberately not asked — a launcher config is a property of the machine rather than of the
// config that travels between machines, so a missing one degrades at the verb that wants it.
//
// The entry's optional `launch-profile:` pointer carries two defects of its own, on that same
// reasoning. A value that is only whitespace reads as configured while naming no profile. And a
// pointer on an entry with no `llama-launcher:` key is refused because nothing there could ever
// actuate it: the profile is loaded through the launcher, so the pair is what makes the key mean
// anything, and a lone pointer is a defect in the file rather than a preference to honour silently.
// Whether the named profile EXISTS is deliberately not asked, for the reason the launcher config's
// own existence is not: the launcher's file is a property of the machine and is read fresh at use
// time, so a profile that has since been renamed is answered by the startup restore with a note.
//
// The entry's optional `parallel-agents:` value is checked for the one defect it can carry: a
// negative cap. Absent and 0 are the same state (discover — yaml cannot distinguish them) and any
// N ≥ 1 is a pin, so a negative number is the only value with nothing to mean, and saying so here
// beats resolving it to a silent 1 months later. The entry's optional `context-window:` pin is
// checked for that same one defect, on that same reasoning, and its `max-output-tokens:` cap for
// that same one again — three keys carrying one idiom carry one refusal. The entry's optional
// `response-reserve:` share is checked for the same reason and against a RANGE rather than a sign,
// because a share has two ways to be unusable rather than one: it is the top-level key's own rule
// applied one scope in (isResponseReserveShare), so a number the file states for this server is a
// number the Budget can spend on it.
//
// The entry's optional `effort-dialect:` value is checked against the five words it may take —
// `auto`, `kwargs`, `reasoning`, `openai`, `off` (ADR 0060 decision 3). This one is an ENUM rather
// than a number, so its defect is a different shape: an unknown word is not a magnitude nothing can
// spend but a value that means nothing at all, and resolving it silently would leave the entry
// reading as configured while the session went on detecting the wire for itself. The refusal names
// the entry, the key and what may stand there, the way the thinking axes' own enum refusal does
// (validateThinkingAxes). Absent is `auto` spelled by omission and is not a defect.
//
// The entry's optional `wire:` value is the same shape of enum — `openai` or `anthropic` (ADR 0078),
// absent being `openai` spelled by omission — and is refused the same way. One more rule rides it:
// an `anthropic` entry may name no `effort-dialect:` at all, because that wire spells the effort
// dial itself and a dialect word beside it would describe a request that is never sent.
//
// The entry's optional `api-prefix:` is checked for the shapes that are not one plain URL path
// (validateAPIPrefix): a value that does not start with `/`, one holding whitespace, a `?` or `#`
// (a query or fragment, which the path suffix would be appended after), and a `..` segment (a step
// back up the endpoint's own path). Whether the server ANSWERS under the prefix is not asked, for
// the reason no endpoint is probed here. Absent is `/v1` spelled by omission and is not a defect.
//
// The entry's optional `request-extra:` passthrough (ADR 0085) is checked for the one defect the
// decoder cannot see: a top-level key the encoder owns — `model`, `messages`, `stream`,
// `stream_options`, `tools`, `system` — refused even as `null`, since the merge reads `null` as a
// deletion (validateRequestExtra). Its SHAPE — a mapping, representable as JSON — is the decoder's
// refusal (RequestExtra.UnmarshalYAML), because by the time this runs a non-mapping is long gone.
//
// The entry's optional `price:` block is checked for what a well-shaped block can still get wrong
// (validatePrice): an input or output rate left out — both are needed to price a call — and a rate
// that is negative, NaN or infinite, which no amount of usage could be multiplied by. The block's
// shape — a mapping of the three rate keys, each a number — is the decoder's refusal
// (Price.UnmarshalYAML), for request-extra's reason.
//
// The entry's optional `fallback:` list (ADR 0105) is checked for the three defects only the whole
// list of entries can see (validateFallback): a name no entry carries, the entry's own name, and a
// name listed twice — each refusal naming the entry and the bad name. Whether a fallback ANSWERS is
// not asked, for the reason no endpoint is probed here. Its `fallback-after:` grace is refused when
// it is only whitespace or is not a length of time above 0 (ParseFallbackAfter). The list's SHAPE —
// a non-empty list of names — is the decoder's refusal (FallbackList.UnmarshalYAML).
//
// What it deliberately does NOT check is the delegation posture: `bypass:` is legal
// on every entry, because which one takes the delegations is the root `sub-agents-server:` key's
// answer and that key moves in a running session (`/sub-agents-server`). A posture written on an
// entry nothing currently delegates to is a description of that server, not a defect in the file.
func ValidateServers(servers []ServerEntry) error {
	// Every entry's name, gathered before the walk below, because a `fallback:` may name an entry
	// listed after its own.
	known := make(map[string]struct{}, len(servers))
	for _, s := range servers {
		known[s.Name] = struct{}{}
	}
	seen := make(map[string]struct{}, len(servers))
	for i, s := range servers {
		if strings.TrimSpace(s.Name) == "" {
			return fmt.Errorf("apogee: servers: entry %d (%q): has no name — the name is what selects "+
				"the server, and what the status footer calls it once the session is on it", i+1, s.Endpoint)
		}
		if _, dup := seen[s.Name]; dup {
			return fmt.Errorf("apogee: servers: entry %d (%q): an earlier entry already has that name — "+
				"one name names one server, so give this one its own", i+1, s.Name)
		}
		seen[s.Name] = struct{}{}
		if strings.TrimSpace(s.Endpoint) == "" {
			return fmt.Errorf("apogee: servers: entry %d (%q): has no endpoint — give the server's "+
				"OpenAI-compatible URL, for example http://127.0.0.1:1111", i+1, s.Name)
		}
		// Absent is not a defect — it is the off state — so every refusal below is about a value
		// the user did write.
		if set := keySourceKeys(s); len(set) > 1 {
			return fmt.Errorf("apogee: servers: entry %d (%q): sets %s — an entry takes its key from ONE "+
				"source, so keep the one that should answer for this server and remove the rest", i+1, s.Name,
				joinAnd(set))
		}
		if s.APIKeyCmd != "" && strings.TrimSpace(s.APIKeyCmd) == "" {
			return fmt.Errorf("apogee: servers: entry %d (%q): api-key-cmd: is only whitespace — give the "+
				"command whose output IS the key, for example security find-generic-password -s apogee -a %s "+
				"-w, or remove the key to send no Authorization header at all", i+1, s.Name, s.Name)
		}
		if s.APIKeyEnv != "" && strings.TrimSpace(s.APIKeyEnv) == "" {
			return fmt.Errorf("apogee: servers: entry %d (%q): api-key-env: is only whitespace — name the "+
				"environment variable the key is in, for example OPENROUTER_API_KEY, or remove the key to "+
				"send no Authorization header at all", i+1, s.Name)
		}
		if s.PlaintextKeyOK && strings.TrimSpace(s.APIKey) == "" {
			return fmt.Errorf("apogee: servers: entry %d (%q): plaintext-key-ok: true without an api-key: — "+
				"the marker only silences the offer to move a PLAINTEXT key into this machine's secret store, "+
				"so on an entry whose key comes from a command, a variable, or nowhere it says nothing; "+
				"remove it", i+1, s.Name)
		}
		if launcher := s.LlamaLauncher; launcher != "" {
			trimmed := strings.TrimSpace(launcher)
			switch {
			case trimmed == "":
				return fmt.Errorf("apogee: servers: entry %d (%q): llama-launcher: is only whitespace — "+
					"set auto to use the launcher's own config, give the path of a llama-launcher config "+
					"file, or remove the key to disable the launcher for this server", i+1, s.Name)
			case strings.EqualFold(trimmed, "off"):
				return fmt.Errorf("apogee: servers: entry %d (%q): llama-launcher: off is not a value — "+
					"remove the key to disable the launcher for this server", i+1, s.Name)
			case strings.Contains(launcher, "://"):
				return fmt.Errorf("apogee: servers: entry %d (%q): llama-launcher: %q looks like a URL — "+
					"this key takes auto or the path of a LOCAL llama-launcher config file; a launcher on "+
					"another machine is reached as an mcp-servers: entry instead", i+1, s.Name, launcher)
			}
		}
		if profile := s.LaunchProfile; profile != "" {
			switch {
			case strings.TrimSpace(profile) == "":
				return fmt.Errorf("apogee: servers: entry %d (%q): launch-profile: is only whitespace — name "+
					"the llama-launcher launch profile this server should come back on, or remove the key to "+
					"start on whatever the server already has loaded", i+1, s.Name)
			case strings.TrimSpace(s.LlamaLauncher) == "":
				return fmt.Errorf("apogee: servers: entry %d (%q): launch-profile: %q without a "+
					"llama-launcher: key — a launch profile is loaded THROUGH the launcher, so on an entry "+
					"apogee cannot launch there is nothing to actuate it; add llama-launcher: auto, or name "+
					"the model with model: instead", i+1, s.Name, profile)
			}
		}
		if s.ParallelAgents < 0 {
			return fmt.Errorf("apogee: servers: entry %d (%q): parallel-agents: %d is negative — give the "+
				"number of sub-agents this server may run at once (1 or more), or remove the key to take "+
				"the server's own slot count", i+1, s.Name, s.ParallelAgents)
		}
		if s.WorkingWindow < 0 {
			return fmt.Errorf("apogee: servers: entry %d (%q): working-window: %d is negative — give the "+
				"room a session on this server should work in, in tokens (1 or more), or remove the key to "+
				"work in the whole window", i+1, s.Name, s.WorkingWindow)
		}
		if s.ContextWindow >= 1 && int(s.WorkingWindow) > int(s.ContextWindow) {
			return fmt.Errorf("apogee: servers: entry %d (%q): working-window: %d is larger than this "+
				"entry's context-window: %d — the working window is the room INSIDE the context window, so "+
				"lower it, or raise the pin it has to fit in", i+1, s.Name, s.WorkingWindow, s.ContextWindow)
		}
		if s.MaxOutputTokens < 0 {
			return fmt.Errorf("apogee: servers: entry %d (%q): max-output-tokens: %d is negative — give the "+
				"most tokens one reply from this server may be (1 or more), or remove the key to derive the "+
				"cap from the reply budget", i+1, s.Name, s.MaxOutputTokens)
		}
		if !isResponseReserveShare(s.ResponseReserve) {
			//nolint:staticcheck // ST1005: ends with the response-reserve: key's own colon by design.
			return fmt.Errorf("apogee: servers: entry %d (%q): response-reserve: %v is not a share of "+
				"this server's context window — give the part of that window to hold back for the model's "+
				"reply, above 0 and below 1 (0.2 ⇒ a fifth), or remove the key to take the top-level "+
				"response-reserve:", i+1, s.Name, s.ResponseReserve)
		}
		if idle := s.StreamIdleTimeout; idle != "" {
			if strings.TrimSpace(idle) == "" {
				//nolint:staticcheck // ST1005: ends with the stream-idle-timeout: key's own colon by design.
				return fmt.Errorf("apogee: servers: entry %d (%q): stream-idle-timeout: is only whitespace — "+
					"give how long a reply from this server may sit silent, like 10m or 30s, or 0 to wait for "+
					"as long as it takes; or remove the key to take the top-level stream-idle-timeout:",
					i+1, s.Name)
			}
			if _, err := ParseStreamIdleTimeout(idle); err != nil {
				return fmt.Errorf("apogee: servers: entry %d (%q): stream-idle-timeout: %s", i+1, s.Name,
					strings.TrimPrefix(err.Error(), "apogee: "))
			}
		}
		if dialect := s.EffortDialect; dialect != "" && !isKnownEffortDialect(dialect) {
			return fmt.Errorf("apogee: servers: entry %d (%q): effort-dialect: %q is not a dialect — "+
				"want auto to read the wire off what this server advertises, kwargs, reasoning or "+
				"openai to force one of the three, or off to send no thinking effort at all; or "+
				"remove the key, which is auto", i+1, s.Name, dialect)
		}
		if wire := s.Wire; wire != "" && !isKnownWire(wire) {
			return fmt.Errorf("apogee: servers: entry %d (%q): wire: %q is not a wire — want openai for "+
				"the chat-completions wire or anthropic for the Messages wire; or remove the key, which "+
				"is openai", i+1, s.Name, wire)
		}
		if s.Wire == "anthropic" && s.EffortDialect != "" {
			return fmt.Errorf("apogee: servers: entry %d (%q): effort-dialect: %q — wire: anthropic sets "+
				"the effort spelling itself — drop effort-dialect", i+1, s.Name, s.EffortDialect)
		}
		if err := validateAPIPrefix(s.APIPrefix); err != nil {
			return fmt.Errorf("apogee: servers: entry %d (%q): api-prefix: %w", i+1, s.Name, err)
		}
		if err := validateRequestExtra(s.RequestExtra); err != nil {
			return fmt.Errorf("apogee: servers: entry %d (%q): request-extra: %w", i+1, s.Name, err)
		}
		if err := validatePrice(s.Price); err != nil {
			return fmt.Errorf("apogee: servers: entry %d (%q): price: %w", i+1, s.Name, err)
		}
		if err := validateFallback(s.Name, s.Fallback, known); err != nil {
			return fmt.Errorf("apogee: servers: entry %d (%q): fallback: %w", i+1, s.Name, err)
		}
		if after := s.FallbackAfter; after != "" {
			if strings.TrimSpace(after) == "" {
				return fmt.Errorf("apogee: servers: entry %d (%q): fallback-after: is only whitespace — give "+
					"how long to wait for this server to answer again before moving to a fallback, like 2m "+
					"or 90s; or remove the key, which waits %s", i+1, s.Name, defaultFallbackAfterText)
			}
			if _, err := ParseFallbackAfter(after); err != nil {
				return fmt.Errorf("apogee: servers: entry %d (%q): fallback-after: %s", i+1, s.Name,
					strings.TrimPrefix(err.Error(), "apogee: "))
			}
		}
	}
	return nil
}

// validateAPIPrefix refuses an `api-prefix:` value that is not one plain URL path, with the reason
// ValidateServers completes with the entry's name and the key. The empty value is `/v1` by omission
// and passes; so does a bare `/`, which is no prefix. The value it sees is already canonical
// (canonicalAPIPrefix), so a trailing slash has been trimmed rather than being a defect.
func validateAPIPrefix(prefix string) error {
	if prefix == "" {
		return nil
	}
	const remedy = "or remove the key, which is /v1"
	switch {
	case !strings.HasPrefix(prefix, "/"):
		return fmt.Errorf("%q does not start with / — give the path the server's API hangs off, like "+
			"/v1 or /api/v2, or / for a server that serves it at the root; %s", prefix, remedy)
	case strings.IndexFunc(prefix, unicode.IsSpace) >= 0:
		return fmt.Errorf("%q holds whitespace — a prefix is one URL path, like /v1; take the spaces "+
			"out, %s", prefix, remedy)
	case strings.ContainsAny(prefix, "?#"):
		return fmt.Errorf("%q holds a ? or # — a prefix is a path, never a query or a fragment; give "+
			"the path alone, like /v1, %s", prefix, remedy)
	case slices.Contains(strings.Split(prefix, "/"), ".."):
		return fmt.Errorf("%q holds a .. segment — a prefix names the path down to the API, never a "+
			"step back up the endpoint; spell the path out, like /api/v2, %s", prefix, remedy)
	}
	return nil
}

// isKnownWire reports whether name is one of the two words an entry's `wire:` may take (ADR 0078):
// `openai`, the chat-completions wire every server spoke before the key existed, and `anthropic`,
// the Messages wire. The empty value is `openai` spelled by omission and is answered by the caller,
// so it is not one of the names here; the words are matched exactly, as the effort dialect's are
// (isKnownEffortDialect).
func isKnownWire(name string) bool {
	switch name {
	case "openai", "anthropic":
		return true
	default:
		return false
	}
}

// isKnownEffortDialect reports whether name is one of the five words an entry's `effort-dialect:`
// may take: the `auto` that leaves detection to answer, the three sighted dialects that force a wire
// (ADR 0060 decision 3), and the `off` that forces none at all. The empty value is `auto` spelled by
// omission and is answered by the caller, so it is not one of the names here. The words are matched
// exactly, as the thinking axes' own enums are: one spelling per value is what keeps two files that
// look different from meaning the same thing.
func isKnownEffortDialect(name string) bool {
	switch name {
	case "auto", "kwargs", "reasoning", "openai", "off":
		return true
	default:
		return false
	}
}

// keySourceKeys names the key-source keys this entry sets, in file order: `api-key:`,
// `api-key-cmd:`, `api-key-env:`. Exactly one is the ordinary case and none is the keyless one, so
// the list is really only read for the refusal a SECOND name in it triggers — it is both that
// refusal's condition and the message's list of what the user has to choose between. A value that
// is only whitespace counts as set: the user wrote it, so it is a source they meant, and its own
// emptiness is the next refusal's business rather than a reason to overlook the pair.
func keySourceKeys(s ServerEntry) []string {
	set := make([]string, 0, 3)
	if s.APIKey != "" {
		set = append(set, "api-key:")
	}
	if s.APIKeyCmd != "" {
		set = append(set, "api-key-cmd:")
	}
	if s.APIKeyEnv != "" {
		set = append(set, "api-key-env:")
	}
	return set
}

// joinAnd writes a short list the way a refusal reads it out loud: "a and b", "a, b and c". Fewer
// than two names is the degenerate case its only caller never asks for, and returns the names
// themselves unadorned.
func joinAnd(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

// SubAgentsServerTarget answers the one question ADR 0045 decision 1 asks of a resolved `servers:`
// list, one key out: which entry, if any, takes the delegations — the entry the root
// `sub-agents-server:` key names. name is that key's value, and an empty one is the ordinary case —
// no target is configured, so false means delegations run on the session's own upstream exactly as
// they did before the key existed.
//
// A name that matches nothing also answers false rather than an error, for the reason the key's own
// comment gives: which names exist is what the list says, so a stale name is answered where the list
// is known — at selection, with a notice — rather than by refusing to load a file over it.
func SubAgentsServerTarget(entries []ServerEntry, name string) (ServerEntry, bool) {
	if name == "" {
		return ServerEntry{}, false
	}
	for _, e := range entries {
		if e.Name == name {
			return e, true
		}
	}
	return ServerEntry{}, false
}

// ResolveParallelAgents answers the one question ADR 0039 decision 2 asks about a bound server: how
// many sub-agents may run against it at once. pinned is that server entry's `parallel-agents:` value
// (0 when the key is absent, which yaml cannot tell from an explicit 0), discovered is what the
// live server's `/props` reported as `total_slots` (0 when nothing was observed, or nothing asked),
// and floor is the width the entry falls to when neither can say — DefaultParallelAgents of the
// entry the session is on, which the caller resolves because the entry is in its hands and not in
// this function's.
//
// It is the `context-window:` idiom, and the ranks are the whole of the decision: a PIN is never
// overruled by discovery, discovery answers when nothing is pinned, and the floor is what a session
// falls back to when neither can say — 1, strictly serial, for a server nobody described, and 4 for
// a keyed one (see DefaultParallelAgents for why). There is no fourth answer and deliberately no "0
// means unlimited": a width nobody bounded is a width that outruns the server's slots, and the
// honest floor for an unknown server is one agent at a time.
//
// Every input is guarded rather than trusted: ValidateServers already refuses a negative pin at
// startup, a server is free to advertise nonsense, and a caller holding no entry at all hands a zero
// floor, so anything below 1 simply falls through to the next rank — and a floor below 1 reads as 1,
// the serial width that has never been wrong.
func ResolveParallelAgents(pinned, discovered, floor int) int {
	if pinned >= 1 {
		return pinned
	}
	if discovered >= 1 {
		return discovered
	}
	if floor >= 1 {
		return floor
	}
	return 1
}

// defaultKeyedParallelAgents is the width a keyed server runs its delegations at when nothing pins
// or advertises one: the fan-out a hosted provider serves without a per-machine window to split, and
// the width the defect this constant closes ran serial for — a fan-out that took fifteen hours on a
// hosted server because "no signal" was read as one (apogee-9se).
const defaultKeyedParallelAgents = 4

// DefaultParallelAgents is the width a session on e falls back to when neither its `parallel-agents:`
// pin nor its server's advertised slot count can say — the last rank of ResolveParallelAgents,
// resolved from the entry because the rank is a property of the ENTRY'S SHAPE: a keyed server is a
// hosted one, and a hosted server serves parallel requests as a matter of course.
//
// Keyed means the entry names a key source (`api-key:`, `api-key-cmd:` or `api-key-env:` — the same
// three keySourceOf reads) or speaks `wire: anthropic`, the Messages wire only hosted servers
// speak; the wire counts on its own because ValidateServers requires no key source on it, and an
// anthropic entry fronted by a keyless proxy is still a hosted server. Everything else — an unkeyed
// LAN or loopback llama.cpp, the ephemeral `--endpoint` entry — stays at 1, strictly serial, unless
// the server itself advertises slots. The endpoint's address plays no part: a keyed entry on
// loopback (a `/model` profile load whose launcher carries an api-key builds one, launcher.go) reads
// four too — and since a send is refused until the first beat binds a model, the `total_slots` that
// beat reports outranks the four before a delegation can run; only a keyed loopback server that
// advertises no slot count keeps it, which is the shape a local proxy to a hosted server takes.
func DefaultParallelAgents(e ServerEntry) int {
	if keySourceOf(e).kind() != keySourceNone || e.Wire == "anthropic" {
		return defaultKeyedParallelAgents
	}
	return 1
}

// ResolveContextWindow answers the same question one key over: which context window a session
// running on a `servers:` entry measures its Budget against. entry is that entry's own
// `context-window:` value (ADR 0045 — 0 when the key is absent, which yaml cannot tell from an
// explicit 0) and session is the top-level `context-window:` key the whole run carries (ADR 0024
// decision 9), which a `/settings` edit can move mid-session.
//
// The ranks are ResolveParallelAgents's, one scope further out: the SPECIFIC pin wins, because a
// number written on the entry describes THAT server's slot while the top-level key describes
// whatever server the session happens to be pointed at — so a session moved onto an entry that pins
// its own window budgets against the server it is actually on. Neither pinned ⇒ 0, which is not a
// window but the honest "nobody said": the heartbeat's own observation binds it at the next Rebind,
// and until then the Budget stays inactive exactly as it does before a session's first beat.
//
// Discovery is deliberately NOT a rank here, unlike the width above: what a beat observed is held by
// the caller that beats (the composition root's live settings), and folding it in would give this
// function a third input only one of its callers could ever supply.
//
// Both inputs are guarded rather than trusted — ValidateServers refuses a negative entry pin at
// startup, and the registry refuses a negative top-level one — so anything below 1 falls through to
// the next rank.
func ResolveContextWindow(entry, session int) int {
	if entry >= 1 {
		return entry
	}
	if session >= 1 {
		return session
	}
	return 0
}

// ResolveWorkingWindow answers the same question one key over again: how much of that window a
// session running on a `servers:` entry actually works in. entry is that entry's own
// `working-window:` value (0 when the key is absent, which yaml cannot tell from an explicit 0) and
// top is the top-level `working-window:` key the whole run carries.
//
// The ranks are ResolveContextWindow's exactly, for its reason: a number written on the ENTRY bounds
// THAT server's slot, while the top-level key bounds whatever server the session happens to be
// pointed at — so a session moved onto a 1M-window server that names its own working room takes that
// room rather than the one the last server was run in. Bounded at neither scope ⇒ 0, which is not a
// window but the honest "nobody said": the working room is then the advertised window itself, which
// is what every session did before this key existed.
//
// Both inputs are guarded rather than trusted — ValidateServers refuses a negative entry bound (and
// one larger than that entry's own `context-window:` pin) at startup, and the registry refuses a
// negative top-level one — so anything below 1 falls through to the next rank.
func ResolveWorkingWindow(entry, top int) int {
	if entry >= 1 {
		return entry
	}
	if top >= 1 {
		return top
	}
	return 0
}

// ResolveResponseReserve answers the same question one key further in: which SHARE of that window a
// session running on a `servers:` entry holds back for the model's reply. entry is that entry's own
// `response-reserve:` (0 when the key is absent, which yaml cannot tell from an explicit 0) and
// session is the top-level `response-reserve:` key the whole run carries.
//
// The ranks are ResolveContextWindow's, for its reason: a share written on the ENTRY says how the
// window of THAT server is divided, while the top-level key says how whatever server the session
// happens to be pointed at divides its own — so a session moved onto an entry that states a share
// budgets its reply room against the server it is actually on. Stated at neither scope ⇒ 0, which is
// not a share but the honest "nobody said": the engine then holds its own built-in fifth back
// (internal/context.Allocate), which is why this bottom rank is a zero rather than that constant —
// the split belongs to the engine, and repeating the number here would give it two homes.
//
// Both inputs are guarded rather than trusted — ValidateServers refuses an out-of-range entry share
// and LoadFileConfig refuses an out-of-range top-level one — so anything outside the open range
// (0, 1), NaN included, falls through to the next rank instead of being spent.
func ResolveResponseReserve(entry, session float64) float64 {
	if entry > 0 && entry < 1 {
		return entry
	}
	if session > 0 && session < 1 {
		return session
	}
	return 0
}

// ResolveStreamIdleTimeout answers how long a streamed reply from a `servers:` entry may sit silent
// before the request is cut and re-sent. entry is that entry's own `stream-idle-timeout:` text ("" when
// the key is absent) and root is the top-level `stream-idle-timeout:` the whole run carries, already
// resolved.
//
// The ranks are ResolveContextWindow's, for its reason: a window written on the ENTRY describes THAT
// server's prefill, while the top-level key describes whatever server the session happens to be
// pointed at. Unlike the counts above, an entry's 0 is a value, not the absence — it turns the cut
// off for this server — which is why the entry is held as text and only "" (or whitespace, which
// ParseStreamIdleTimeout would otherwise read as its own 10m default) falls through to root.
//
// The entry is guarded rather than trusted — ValidateServers refuses a value that does not parse at
// startup — so one that still fails to parse falls through to root instead of being spent.
func ResolveStreamIdleTimeout(entry string, root time.Duration) time.Duration {
	if strings.TrimSpace(entry) == "" {
		return root
	}
	window, err := ParseStreamIdleTimeout(entry)
	if err != nil {
		return root
	}
	return window
}

// defaultFallbackAfterText is the built-in grace a failed seat waits for its server to answer the
// heartbeat again before it moves to the entry's first fallback, as the config file spells it;
// defaultFallbackAfter is the same grace resolved. Two minutes outlasts a model reload or a brief
// network drop on the slowest box apogee is built for, which is the blip a switch should not answer.
const defaultFallbackAfterText = "2m"

var defaultFallbackAfter = mustParseDuration(defaultFallbackAfterText)

// ParseFallbackAfter reads a server entry's `fallback-after:` value into the grace it allows: the
// empty value is the default (an absent key's reading), and text no duration can be made of — or a
// duration of 0 or less — is refused with the key named. A 0 is refused rather than read as "no
// grace": the re-stream budget has already ridden out the blips by the time the grace starts, and a
// seat that moved on the next one would leave a server that was merely reloading. It is the ONE
// reading of the key, shared by ValidateServers and ResolveFallbackAfter.
func ParseFallbackAfter(value string) (time.Duration, error) {
	text := strings.TrimSpace(value)
	if text == "" {
		return defaultFallbackAfter, nil
	}
	d, err := time.ParseDuration(text)
	if err != nil {
		return 0, fmt.Errorf("apogee: invalid fallback-after %q: want a length of time like 2m or 90s", value)
	}
	if d <= 0 {
		return 0, fmt.Errorf("apogee: invalid fallback-after %s: want more than 0 — it is how long to "+
			"wait for this server to answer again before moving to a fallback", d)
	}
	return d, nil
}

// ResolveFallbackAfter answers the grace a seat on a `servers:` entry waits before it moves to the
// entry's first fallback. entry is that entry's own `fallback-after:` text ("" when the key is
// absent). The entry is guarded rather than trusted — ValidateServers refuses a value that does not
// parse at startup — so one that still fails to parse resolves to the default instead of being spent.
func ResolveFallbackAfter(entry string) time.Duration {
	grace, err := ParseFallbackAfter(entry)
	if err != nil {
		return defaultFallbackAfter
	}
	return grace
}

// presentConfig is the on-disk schema for the `present:` block (ADR 0019). It mirrors
// PresentSettings with yaml tags; each `present.*` row's field (keyfield.go) lands its one member
// across — the default where the block leaves the key out — so the on-disk shape and the resolved
// value stay independently evolvable (as mcpServerConfig does for mcp.ServerConfig).
type presentConfig struct {
	// AutoOpen is a pointer so an explicit `auto-open: false` is distinguishable from an absent
	// key (which keeps the default true).
	AutoOpen *bool `yaml:"auto-open"`
	// Command is the opener template with {path} where the document goes; empty ⇒ the OS default.
	Command string `yaml:"command"`
	// CommandOnModelDocuments opts the command above in to documents the model named. A plain bool
	// rather than AutoOpen's pointer: its default is FALSE, so the absent key and the zero value
	// are the same answer and there is nothing to tell apart.
	CommandOnModelDocuments bool `yaml:"command-on-model-documents"`
	// Port is the doc server's TCP port; 0 (the default) takes an ephemeral one.
	Port int `yaml:"port"`
	// Host is the address served URLs advertise; empty ⇒ detected (see PresentSettings.host).
	Host string `yaml:"host"`
}

// systemPromptEntryConfig is the on-disk schema for one `system-prompt-models:` entry (ADR 0023).
// Its two keys are the SAME spellings as the top-level ones (owner decision: the inner text key is
// `system-prompt-text`, not a bare `text`), so moving a prompt from the global keys into a
// per-model entry is a re-indent rather than a rename, and neither spelling has to be learned twice.
type systemPromptEntryConfig struct {
	Text string `yaml:"system-prompt-text"`
	File string `yaml:"system-prompt-file"`
}

// systemPromptLayerConfig is the on-disk schema for one `system-prompt-layers:` entry (ADR 0067).
// Its keys are the BARE spellings `text:` and `file:`, not the top-level ones systemPromptEntryConfig
// repeats: a per-model entry is a prompt standing where the global prompt would, so it is spelled
// the same; a layer is not a prompt in that sense at all, and the short names keep a list of
// fragments readable at the indentation a list of blocks already costs.
type systemPromptLayerConfig struct {
	Text string `yaml:"text"`
	File string `yaml:"file"`
}

// toSystemPromptSettings maps the three on-disk system-prompt keys onto the resolved value (the
// toSessionSettings shape), mapping the per-model entries across one by one so the on-disk schema
// and the resolved one stay independently evolvable. It applies no defaults and rejects nothing:
// an empty source is simply "no prompt configured here", and the contradictions are
// SystemPromptSettings.Validate's to name.
func (fc fileConfig) toSystemPromptSettings() SystemPromptSettings {
	s := SystemPromptSettings{Global: PromptSource{Text: fc.SystemPromptText, File: fc.SystemPromptFile}}
	if len(fc.SystemPromptModels) > 0 {
		s.Models = make(map[string]PromptSource, len(fc.SystemPromptModels))
		for model, e := range fc.SystemPromptModels {
			s.Models[model] = PromptSource(e)
		}
	}
	if len(fc.SystemPromptLayers) > 0 {
		s.Layers = make([]SystemPromptLayer, 0, len(fc.SystemPromptLayers))
		for _, l := range fc.SystemPromptLayers {
			s.Layers = append(s.Layers, SystemPromptLayer(l))
		}
	}
	return s
}

// contextFilesConfig is the on-disk schema for the `context-files:` block: `enable` is the
// off-switch (a pointer so an explicit `enable: false` is distinguishable from an absent key,
// default true), and `names` the workspace-relative names to look for in inclusion order.
//
// `names` is a slice rather than a pointer because YAML already tells absent from empty here: an
// absent (or null) key decodes to a nil slice and keeps the default [AGENTS.md], while an explicit
// `names: []` decodes to an empty non-nil slice and means "no names" — the second spelling of off.
type contextFilesConfig struct {
	Enable *bool    `yaml:"enable"`
	Names  []string `yaml:"names"`
}

// toContextFilesSettings maps the on-disk context-files block onto the resolved value, applying the
// defaults for the keys the block leaves out — so `enable: false` alone, or `names:` alone, is a
// usable one-line block (the toSessionSettings shape). It applies no validation: the names are
// contextFilesSettings.validate's to refuse.
func (c contextFilesConfig) toContextFilesSettings() contextFilesSettings {
	s := defaultContextFilesSettings()
	if c.Enable != nil {
		s.enable = *c.Enable
	}
	if c.Names != nil { // present-but-empty is "no names", not "the default"
		s.names = c.Names
	}
	return s
}

// uiConfig is the on-disk schema for the `ui:` block. It mirrors domain.UIPrefs with yaml tags;
// each `ui.*` row's field (keyfield.go) lands its one member across — the default where the block
// leaves the key out — so the on-disk shape and the resolved value stay independently evolvable
// (as presentConfig does for PresentSettings), and the axes stay independent from the on-disk
// shape onward: naming a style does not turn the colour loop off.
type uiConfig struct {
	// Spinner names the status-line animation — snake | glitter | classic. Empty ⇒ the default.
	// It stays a raw string here: UIPrefs.Validate parses it once, so an unknown name reaches
	// startup as an error rather than being quietly dropped at the yaml seam.
	Spinner string `yaml:"spinner"`
	// SpinnerColor gates the colour loop over whichever style Spinner names — an INDEPENDENT key,
	// not a property of a style. A pointer so an explicit `spinner-color: false` is distinguishable
	// from an absent key (which keeps the default true).
	SpinnerColor *bool `yaml:"spinner-color"`
	// Glyphs names the symbol set the screen is drawn with — unicode | safe. Empty ⇒ the default.
	// A raw string for Spinner's reason: UIPrefs.Validate parses it once, at startup.
	Glyphs string `yaml:"glyphs"`
	// ShowScrollbar gates the scroll bar — in the transcript, in every popup pane and in an
	// overflowing prompt box alike — and the column it hangs in. A pointer so an explicit `show-scrollbar: false` is distinguishable from an
	// absent key (which keeps the default true).
	ShowScrollbar *bool `yaml:"show-scrollbar"`
	// ColorScheme names the palette the screen is drawn in — a built-in or a file in
	// `<apogee-home>/schemes/`. Empty ⇒ the default scheme. A plain string with no pointer and no
	// validation at this seam: every name is admissible on disk because an unresolvable one is
	// answered with a warning and the default palette rather than a startup error (ADR 0040).
	ColorScheme string `yaml:"color-scheme"`
	// StallAfter is how long the engine may go silent before the status line reports the quiet — a
	// length of time as `time.ParseDuration` spells it (`90s`, `2m`), or `0` to turn the qualifier off.
	// A pointer for ShowScrollbar's reason turned inside out: here it is the explicit `0` — the
	// documented spelling of "off" — that must be distinguishable from an absent key, which keeps
	// the 120s default. It stays a raw string at this seam because the parse can FAIL, and the text
	// is read by the one parser every surface reads the key with (domain.ParseStallAfter), whose
	// refusal quotes it as written.
	StallAfter *string `yaml:"stall-after"`
	// Inspector arms the raw-protocol capture `/inspect` shows. A pointer for ShowScrollbar's
	// reason — an explicit `inspector: false` is a fact about this config, not an absent key — even
	// though both spell the same off-state today, so the schema stays honest if the default ever
	// moves.
	Inspector *bool `yaml:"inspector"`
	// SkillSuggestions gates the skill-suggestion band above the input box (ADR 0061). A pointer for
	// SpinnerColor's reason turned around: the default is TRUE, so it is the explicit `false` that
	// must be distinguishable from an absent key.
	SkillSuggestions *bool `yaml:"skill-suggestions"`
	// TaskListOpen is whether the transcript's task-list cards start open or folded. A pointer for
	// SkillSuggestions's reason: the default is TRUE, so it is the explicit `false` that must be
	// distinguishable from an absent key — and the key is one the fold gesture writes back, so an
	// absent key stays absent until the user's first toggle.
	TaskListOpen *bool `yaml:"task-list-open"`
	// ToolsOpen is whether large Tools umbrellas start open or folded. A pointer for Inspector's
	// reason: the default is FALSE, and an explicit `tools-open: false` — the value a fold gesture
	// writes back — is a fact about this config rather than an absent key, so the schema stays
	// honest if the default ever moves.
	ToolsOpen *bool `yaml:"tools-open"`
	// ToolsFoldOver is how many type rows a Tools umbrella may show before it is large. A pointer
	// because the explicit `0` — the documented spelling of "never folds" — must be distinguishable
	// from an absent key, which keeps the default of 5. A WholeCount rather than a raw string, unlike
	// stall-after: yaml's own whole-number parse is the only one there is, and the one judgement
	// (below zero) is UIPrefs.Validate's.
	ToolsFoldOver *WholeCount `yaml:"tools-fold-over"`
	// ToolsAutoCollapse is whether settled, untouched tool work folds to one row: a Tools umbrella or
	// a lone groupable call to its Group summary, a Sub-agent or Skill group to its header.
	// A pointer for SkillSuggestions's reason: the default is TRUE, so it is the explicit `false`
	// that must be distinguishable from an absent key.
	ToolsAutoCollapse *bool `yaml:"tools-auto-collapse"`
	// Notify names how the terminal is told apogee waits on the human — off | bell | osc9 | both.
	// Empty ⇒ the default (bell): the absent key keeps DefaultUIPrefs' value, even though a zero
	// UIPrefs.Notify reads as off. A raw string for Spinner's reason: UIPrefs.Validate parses it
	// once, at startup.
	Notify string `yaml:"notify"`
	// GitFetch is whether the TUI runs a periodic background `git fetch` for the footer's behind
	// count. A pointer for SkillSuggestions's reason: the default is TRUE, so it is the explicit
	// `false` that must be distinguishable from an absent key.
	GitFetch *bool `yaml:"git-fetch"`
	// PointerShapes is whether the TUI sets the terminal's mouse-pointer shape on hover (OSC 22,
	// ADR 0106). A pointer for ToolsOpen's reason: the default is FALSE, and an explicit
	// `pointer-shapes: false` is a fact about this config rather than an absent key, so the schema
	// stays honest if the default ever moves.
	PointerShapes *bool `yaml:"pointer-shapes"`
	// Footer is the nested `footer:` block: how the footer lays its segments out. A pointer so an
	// absent block is told from one that states nothing.
	Footer *uiFooterConfig `yaml:"footer"`
	// SidePanel is the nested `side-panel:` block: when the side panel is drawn and which of its
	// sections it shows (ADR 0110). A pointer for Footer's reason.
	SidePanel *uiSidePanelConfig `yaml:"side-panel"`
}

// uiSidePanelConfig is the on-disk `ui.side-panel:` block.
type uiSidePanelConfig struct {
	// Show names when the column is drawn — auto | on | off. Empty ⇒ the default (auto). A raw
	// string for uiConfig.Spinner's reason: UIPrefs.Validate parses it once, at startup.
	Show string `yaml:"show"`
	// Width is `ui.side-panel.width`: the panel's width in columns. A pointer for ToolsFoldOver's
	// reason — an absent key resolves to the unset width, and a stated `0` is a width the load refuses
	// rather than an absent one — and a WholeCount for the same reason as that key. The judgement
	// (a whole number of 24 or more) is domain.ParseSidePanelWidth's, at the file pass.
	Width *WholeCount `yaml:"width"`
	// Sections is `ui.side-panel.sections`: the sections with their modes, kept as written. Nil for
	// an absent (or null) key, which keeps the default. The judgement is fileSidePanelSections'.
	Sections sidePanelSectionsConfig `yaml:"sections"`
	// Folded is `ui.side-panel.folded`: the folded sections' names, kept as written. Nil for an
	// absent (or null) key, which folds nothing, as does an empty list. The judgement is
	// fileSidePanelFolded's.
	Folded sidePanelFoldedConfig `yaml:"folded"`
}

// uiFooterConfig is the on-disk `ui.footer:` block.
type uiFooterConfig struct {
	// Rows is `ui.footer.rows`: the footer's rows, each a list of segment names. Nil for an absent
	// (or null) key, which keeps the default; an explicit `rows: []` is a stated empty list and is
	// refused by the row's file pass (fileFooterRows). Every other judgement is UIPrefs.Validate's.
	Rows footerRowsConfig `yaml:"rows"`
	// Colors is `ui.footer.colors`: a scheme role name per footer segment, kept as written. Nil for
	// an absent (or null) key, which overrides nothing; `colors: {}` states the same. The judgement
	// is fileFooterColors' and footerColorRoles'.
	Colors footerColorsConfig `yaml:"colors"`
}

// footerColorsConfig is the on-disk `ui.footer.colors:` map, its segment/role pairs kept in the
// order written, a repeated segment included, so the refusal can quote what the file says.
type footerColorsConfig [][2]string

// UnmarshalYAML reads the map as written. It refuses only a shape no override can be made of — a
// scalar or a list where the map belongs, or a segment or role that is not a single name — in a
// sentence naming the key, and judges nothing else: the segments are domain.ParseFooterColors',
// the roles footerColorRoles'.
func (f *footerColorsConfig) UnmarshalYAML(node *yaml.Node) error {
	node = resolveAlias(node)
	shape := func(at *yaml.Node) error {
		return fmt.Errorf("apogee: invalid ui.footer.colors at line %d: want a map of segment names to "+
			"scheme role names, like {model: success, branch: warning}", at.Line)
	}
	if node.Kind != yaml.MappingNode {
		return shape(node)
	}
	pairs := make(footerColorsConfig, 0, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		name, role := resolveAlias(node.Content[i]), resolveAlias(node.Content[i+1])
		if name.Kind != yaml.ScalarNode {
			return shape(name)
		}
		if role.Kind != yaml.ScalarNode {
			return shape(role)
		}
		pairs = append(pairs, [2]string{name.Value, role.Value})
	}
	*f = pairs
	return nil
}

// fileFooterColors projects `ui.footer.colors:` onto its one field of the block, writing it on
// every pass so a re-read over a file that no longer names the key lands no overrides again. The
// pairs are spelled as written and read through domain.ParseFooterColors, which refuses — naming the
// key and quoting the value — a segment that is not one, `mode` and `offline`, a segment given twice
// and a pair naming no role. The role names are judged at ResolveOptions (footerColorRoles).
func fileFooterColors(o *Options, fc fileConfig) error {
	o.UI.FooterColors = domain.FooterColors{}
	if fc.UI == nil || fc.UI.Footer == nil || fc.UI.Footer.Colors == nil {
		return nil
	}
	colors, err := domain.ParseFooterColors(domain.SpellFooterColors(fc.UI.Footer.Colors))
	if err != nil {
		return err
	}
	o.UI.FooterColors = colors
	return nil
}

// footerColorRoles refuses a `ui.footer.colors` override naming a role the scheme vocabulary does
// not declare, naming the key, quoting the value and listing the roles. It is a hard load error,
// unlike a scheme file's forgiving load (ADR 0040 decision 8 and its 2026-11-05 amendment): the
// role vocabulary is compiled into this build, so an unknown name is a typo in the config, never a
// role some other build knows. internal/domain cannot make the check — the vocabulary lives in
// internal/scheme, which imports domain — so it runs here, beside UIPrefs.Validate.
func footerColorRoles(colors domain.FooterColors) error {
	roles := scheme.RoleNames()
	for _, role := range colors {
		if role != "" && !slices.Contains(roles, role) {
			return fmt.Errorf("apogee: invalid ui.footer.colors %q: unknown role %q (known roles: %s)",
				colors.String(), role, strings.Join(roles, ", "))
		}
	}
	return nil
}

// footerRowsConfig is the on-disk `ui.footer.rows:` list of rows, kept as written.
type footerRowsConfig [][]string

// UnmarshalYAML reads the rows as written. It refuses only a shape no row can be made of — a
// scalar or a map where the list belongs, or a row that is not a list of names — in a sentence
// naming the key, and judges nothing else: the names, the row count and the mode marker are
// UIPrefs.Validate's.
func (f *footerRowsConfig) UnmarshalYAML(node *yaml.Node) error {
	node = resolveAlias(node)
	shape := func(at *yaml.Node) error {
		return fmt.Errorf("apogee: invalid ui.footer.rows at line %d: want a list of rows, each a list "+
			"of segment names, like [[host, model, effort, mode], [workdir, git, spend]]", at.Line)
	}
	if node.Kind != yaml.SequenceNode {
		return shape(node)
	}
	rows := make(footerRowsConfig, 0, len(node.Content))
	for _, rowNode := range node.Content {
		rowNode = resolveAlias(rowNode)
		if rowNode.Kind != yaml.SequenceNode {
			return shape(rowNode)
		}
		row := make([]string, 0, len(rowNode.Content))
		for _, name := range rowNode.Content {
			name = resolveAlias(name)
			if name.Kind != yaml.ScalarNode {
				return shape(name)
			}
			row = append(row, name.Value)
		}
		rows = append(rows, row)
	}
	*f = rows
	return nil
}

// fileFooterRows projects `ui.footer.rows:` onto its one field of the block, writing it on every
// pass so a re-read over a file that no longer names the key lands the default again. The rows are
// carried in their canonical spelling, unjudged, for UIPrefs.Validate to refuse at ResolveOptions —
// all but an explicit empty list, which spells the same `[]` an absent key never could and is
// refused here, in the parser's own sentence.
func fileFooterRows(o *Options, fc fileConfig) error {
	o.UI.FooterRows = domain.DefaultFooterRows
	if fc.UI == nil || fc.UI.Footer == nil || fc.UI.Footer.Rows == nil {
		return nil
	}
	spelled := domain.SpellFooterRows(fc.UI.Footer.Rows)
	if len(fc.UI.Footer.Rows) == 0 {
		_, err := domain.ParseFooterRows(string(spelled))
		return err
	}
	o.UI.FooterRows = spelled
	return nil
}

// sidePanelSectionsConfig is the on-disk `ui.side-panel.sections:` list, its section/mode entries
// kept in the order written, a repeated section included, so the refusal can quote what the file
// says.
type sidePanelSectionsConfig []domain.SidePanelEntry

// UnmarshalYAML reads the list as written. It refuses only a shape no entry can be made of — a
// scalar or a map where the list belongs, or an entry that is not one `section: mode` pair — in a
// sentence naming the key, and judges nothing else: the names and the modes are
// domain.ParseSidePanelSections'.
func (f *sidePanelSectionsConfig) UnmarshalYAML(node *yaml.Node) error {
	node = resolveAlias(node)
	shape := func(at *yaml.Node) error {
		return fmt.Errorf("apogee: invalid ui.side-panel.sections at line %d: want a list of "+
			"section: mode entries, like [sub-agents: auto, tasks: pinned, changed-files: auto, usage: hidden]",
			at.Line)
	}
	if node.Kind != yaml.SequenceNode {
		return shape(node)
	}
	entries := make(sidePanelSectionsConfig, 0, len(node.Content))
	for _, entryNode := range node.Content {
		entryNode = resolveAlias(entryNode)
		if entryNode.Kind != yaml.MappingNode || len(entryNode.Content) != 2 {
			return shape(entryNode)
		}
		section, mode := resolveAlias(entryNode.Content[0]), resolveAlias(entryNode.Content[1])
		if section.Kind != yaml.ScalarNode || mode.Kind != yaml.ScalarNode {
			return shape(entryNode)
		}
		entries = append(entries, domain.SidePanelEntry{
			Section: domain.SidePanelSection(section.Value),
			Mode:    domain.SidePanelMode(mode.Value),
		})
	}
	*f = entries
	return nil
}

// fileSidePanelSections projects `ui.side-panel.sections:` onto its one field of the block,
// writing it on every pass so a re-read over a file that no longer names the key lands the default
// again. The entries are spelled as written and read through domain.ParseSidePanelSections, which
// refuses — naming the key and quoting the list — an unknown section or mode and a section given
// twice; a list it accepts is carried in its canonical spelling, every section named.
func fileSidePanelSections(o *Options, fc fileConfig) error {
	o.UI.SidePanelSections = domain.DefaultSidePanelSections
	if fc.UI == nil || fc.UI.SidePanel == nil || fc.UI.SidePanel.Sections == nil {
		return nil
	}
	entries, err := domain.ParseSidePanelSections(string(domain.SpellSidePanelSections(fc.UI.SidePanel.Sections)))
	if err != nil {
		return err
	}
	o.UI.SidePanelSections = domain.SpellSidePanelSections(entries)
	return nil
}

// sidePanelFoldedConfig is the on-disk `ui.side-panel.folded:` list, its section names kept in the
// order written, a repeated name included, so the refusal can quote what the file says.
type sidePanelFoldedConfig []domain.SidePanelSection

// UnmarshalYAML reads the list as written. It refuses only a shape no name can be made of — a
// scalar or a map where the list belongs, or an entry that is not one name — in a sentence naming
// the key, and judges nothing else: the names are domain.ParseSidePanelFolded's.
func (f *sidePanelFoldedConfig) UnmarshalYAML(node *yaml.Node) error {
	node = resolveAlias(node)
	shape := func(at *yaml.Node) error {
		return fmt.Errorf("apogee: invalid ui.side-panel.folded at line %d: want a list of "+
			"section names, like [usage, mcp]", at.Line)
	}
	if node.Kind != yaml.SequenceNode {
		return shape(node)
	}
	names := make(sidePanelFoldedConfig, 0, len(node.Content))
	for _, nameNode := range node.Content {
		nameNode = resolveAlias(nameNode)
		if nameNode.Kind != yaml.ScalarNode {
			return shape(nameNode)
		}
		names = append(names, domain.SidePanelSection(nameNode.Value))
	}
	*f = names
	return nil
}

// fileSidePanelFolded projects `ui.side-panel.folded:` onto its one field of the block, writing it
// on every pass so a re-read over a file that no longer names the key folds nothing again. The
// names are spelled as written and read through domain.ParseSidePanelFolded, which refuses —
// naming the key and quoting the list — a name that is not a section; a list it accepts is carried
// in its canonical spelling, a repeated name collapsed.
func fileSidePanelFolded(o *Options, fc fileConfig) error {
	o.UI.SidePanelFolded = ""
	if fc.UI == nil || fc.UI.SidePanel == nil {
		return nil
	}
	folded, err := domain.ParseSidePanelFolded(string(domain.SpellSidePanelFolded(fc.UI.SidePanel.Folded)))
	if err != nil {
		return err
	}
	o.UI.SidePanelFolded = domain.SpellSidePanelFolded(folded)
	return nil
}

// sessionsConfig is the on-disk schema for the `sessions:` block. It mirrors SessionSettings with
// yaml tags; toSessionSettings maps it across so the on-disk shape and the resolved value stay
// independently evolvable (as uiConfig does for domain.UIPrefs).
type sessionsConfig struct {
	// MaxAge is how long a session record is worth keeping — a length of time as
	// `time.ParseDuration` spells it (`720h`, `30m`), or `0` to turn the age rule off. A pointer for
	// `ui.stall-after`'s reason: it is the explicit `0` — the documented spelling of "keep for
	// ever" — that must be distinguishable from an absent key, even though both resolve to the same
	// off-state today. It stays a raw string at this seam because the parse can FAIL, and text no
	// duration can be made of is carried AS WRITTEN for SessionSettings.Validate to quote.
	MaxAge *string `yaml:"max-age"`
	// MaxCount is how many session records a sweep may leave standing, or `0` to turn the count rule
	// off. A pointer for MaxAge's reason above.
	MaxCount *WholeCount `yaml:"max-count"`
	// WatchHomes is the map of label → absolute home path naming the other apogee homes this one may
	// watch. Global-only, like every key of the block. Kept in file order, and with a repeated
	// label kept too, so SessionSettings.Validate is the one place an entry is refused.
	WatchHomes watchHomesConfig `yaml:"watch-homes"`
	// ShareGroup is the group, by name or numeric gid, this apogee's session files are made
	// readable by. Global-only: a repository must not be able to widen who reads your sessions.
	ShareGroup string `yaml:"share-group"`
}

// watchHomesConfig is the on-disk `sessions.watch-homes:` map, decoded as its entries in the order
// the file writes them. A plain Go map would lose that order and, worse, let the yaml decoder refuse
// a label written twice in its own sentence, which names neither the key nor the home.
type watchHomesConfig []watchHomeConfig

// watchHomeConfig is one `label: path` pair of the map, as written.
type watchHomeConfig struct {
	Label string
	Path  string
}

// UnmarshalYAML reads the map's pairs in file order. It refuses only a shape no entry can be made
// of — a list or a scalar where the map belongs, or a home that is not one path — and judges
// nothing else: an empty or repeated label and a relative path are SessionSettings.Validate's.
func (w *watchHomesConfig) UnmarshalYAML(node *yaml.Node) error {
	node = resolveAlias(node)
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("apogee: invalid sessions.watch-homes at line %d: want a map of label to "+
			"home path", node.Line)
	}
	entries := make(watchHomesConfig, 0, len(node.Content)/2)
	for i := 0; i+1 < len(node.Content); i += 2 {
		label, home := resolveAlias(node.Content[i]), resolveAlias(node.Content[i+1])
		if home.Kind != yaml.ScalarNode {
			return fmt.Errorf("apogee: invalid sessions.watch-homes.%s at line %d: want one home path",
				label.Value, home.Line)
		}
		entries = append(entries, watchHomeConfig{Label: label.Value, Path: home.Value})
	}
	*w = entries
	return nil
}

// resolved maps the entries across onto the resolved shape, trimmed, or nil for none — the value
// an absent key resolves to, so "nothing set" and an empty map read back alike.
func (w watchHomesConfig) resolved() []WatchHome {
	if len(w) == 0 {
		return nil
	}
	homes := make([]WatchHome, len(w))
	for i, e := range w {
		homes[i] = WatchHome{Label: strings.TrimSpace(e.Label), Path: strings.TrimSpace(e.Path)}
	}
	return homes
}

// fileWatchHomes projects `sessions.watch-homes:` onto its one field of the block, writing it on
// every pass so a re-read over a file that no longer names the key clears it.
func fileWatchHomes(o *Options, fc fileConfig) error {
	o.Sessions.WatchHomes = nil
	if fc.Sessions != nil {
		o.Sessions.WatchHomes = fc.Sessions.WatchHomes.resolved()
	}
	return nil
}

// toSessionSettings maps the on-disk sessions block onto the resolved value, applying the defaults
// for the keys the block leaves out. A block that sets one key therefore leaves the other at its
// default, which is what keeps the two rules independent from the on-disk shape onward: naming an
// age says nothing about a count, and naming a count says nothing about an age.
func (c sessionsConfig) toSessionSettings() SessionSettings {
	s := defaultSessionSettings()
	if c.MaxAge != nil {
		// An empty value reads as an absent key, `ui.stall-after`'s posture: what the pointer buys is
		// telling an explicit `0` from a block that never named the key. This seam judges nothing —
		// text no duration can be made of is kept for Validate to refuse and to quote.
		if text := strings.TrimSpace(*c.MaxAge); text != "" {
			if age, err := time.ParseDuration(text); err == nil {
				s.MaxAge = age
			} else {
				s.unparsedMaxAge = text
			}
		}
	}
	if c.MaxCount != nil {
		s.MaxCount = int(*c.MaxCount) // a negative count is refused by SessionSettings.Validate, not here
	}
	s.WatchHomes = c.WatchHomes.resolved()
	s.ShareGroup = strings.TrimSpace(c.ShareGroup)
	return s
}

// toolsConfig is the on-disk `tools:` block — the tool roster this config runs with, as a PAIR of
// delta lists against the default menu: the built-in tools to leave OFF it, and the ones to put
// back ON it (ADR 0057 decision 2).
//
// It is a BLOCK rather than a top-level `disabled-tools:` list because the roster is a subject that
// grew exactly as expected: the same shape is now also a `model-profiles:` entry's third axis, so
// this one struct is the on-disk spelling of BOTH rungs of the roster ladder — the global pair here
// and the per-model pair there. What differs between them is only which rung the lists land on
// (domain.Config.DisabledTools/EnabledTools vs domain.ModelProfile.Tools), never how they are
// written, which is what keeps `tools:` one thing a user has to learn.
//
// Neither list is ever a REPLACEMENT roster: a full list would silently starve a configured model
// of every tool a later release adds.
type toolsConfig struct {
	// Disabled names the built-in tools this config takes off the menu, so the model is neither
	// offered them nor able to call them. Absent/empty ⇒ every tool, the default. A name matching
	// no tool is a warning at startup, never an error: a roster the user is pruning must not be
	// able to stop a session from starting.
	Disabled []string `yaml:"disabled"`
	// Enabled names the built-in tools this config puts BACK on the menu — the counterpart to the
	// switch above, for a tool the build registers default-off (domain.DefaultOffTool) or a rung
	// below this one disabled. Absent/empty ⇒ nothing is added back, so a default-off tool (today
	// the Console four: console_open, console_send, console_read, console_close) stays off until
	// named here. A name matching no tool is the same startup warning Disabled's is, and for the
	// same reason.
	//
	// A name in BOTH lists of one block cannot be honoured twice: disabled wins (fail closed) and
	// the clash is a startup NOTICE naming it (rosterConflictNotice), never a refusal.
	Enabled []string `yaml:"enabled"`
}

// dangerousRulesConfig is the on-disk `dangerous-rules:` block (ADR 0096 §6): the rules this file
// adds to the dangerous-action guard and the shipped ids it removes.
type dangerousRulesConfig struct {
	// Add is the rules this file adds, each an id, a pattern, a tier and a reason.
	Add []dangerousRuleConfig `yaml:"add"`
	// Remove is the ids of shipped rules this file removes — honoured from the global file alone; an
	// id that names no shipped rule is ignored.
	Remove []string `yaml:"remove"`
}

// dangerousRuleConfig is the on-disk schema for one added dangerous-action rule. Tier is `ask` (the
// call needs approval even in Auto) or `refuse` (the call is refused in every mode).
type dangerousRuleConfig struct {
	ID      string `yaml:"id"`
	Pattern string `yaml:"pattern"`
	Tier    string `yaml:"tier"`
	Reason  string `yaml:"reason"`
}

// urlSafetyConfig is the on-disk `url-safety:` block — the host allow/deny layer the network tools'
// guard applies on top of its always-on SSRF floor. Both keys are HOST lists: the scheme allow-set
// stays code-level, because widening it is exactly the loosening this block must not be able to do.
//
// The layer is TIGHTEN-ONLY by construction, which is the whole reason it is safe to configure: the
// floor (loopback, private, link-local and metadata addresses denied by resolved IP) is not
// reachable from here at all — it lives behind an unexported field of security.URLGuard — so the
// worst a mistaken entry can do is take a host away from the model.
type urlSafetyConfig struct {
	// AllowHosts, when non-empty, restricts the network tools to exactly these hosts and their
	// subdomains. Absent/empty ⇒ every host, subject to the floor and to DenyHosts below. Entries
	// are normalized to the form the transport dials (trim, brackets of an IPv6 literal stripped,
	// IDNA, lowercase, trailing root dot stripped) where the guard is built, so a host may be written
	// here the way a human writes it — an IPv6 address in brackets, as a URL carries it.
	AllowHosts []string `yaml:"allow-hosts"`
	// DenyHosts blocks these hosts and their subdomains regardless of AllowHosts — deny-first, the
	// guard's own precedence. Absent/empty ⇒ no host is denied beyond the floor.
	DenyHosts []string `yaml:"deny-hosts"`
}

// mcpServerConfig is the on-disk schema for one MCP server (P3.15). It mirrors mcp.ServerConfig
// with yaml tags; toServerConfig maps it across so the on-disk shape and the package's value
// type stay independently evolvable.
type mcpServerConfig struct {
	Name      string   `yaml:"name"`
	Transport string   `yaml:"transport"`
	Command   string   `yaml:"command"`
	Args      []string `yaml:"args"`
	Env       []string `yaml:"env"`
	Endpoint  string   `yaml:"endpoint"`
	// EnvAllowlist is a pointer so an absent key stays distinguishable from an explicitly empty
	// list: absent leaves the stdio launch inheriting apogee's whole environment (the documented
	// default), `env-allowlist: []` hands the child the platform floor alone.
	EnvAllowlist *[]string `yaml:"env-allowlist"`
	// Headers and HeadersEnv are the HTTP transports' extra request headers — literal values, and
	// header → NAME of the environment variable holding the value — on the webhook Reaction's
	// `headers:` / `headers-env:` precedent. An absent key stays a nil map.
	Headers    map[string]string `yaml:"headers"`
	HeadersEnv map[string]string `yaml:"headers-env"`
	// Auth, ClientID and ClientSecretEnv are a streamable-http server's OAuth opt-in (`auth:
	// oauth`) and its optional preregistered client — the client id, and the NAME of the
	// environment variable holding its secret. Issuer optionally pins the authorization server
	// the login and every refresh may use. mcp.ServerConfig.ValidateAuth owns their rules.
	Auth            string `yaml:"auth"`
	ClientID        string `yaml:"client-id"`
	ClientSecretEnv string `yaml:"client-secret-env"`
	Issuer          string `yaml:"issuer"`
}

// toServerConfig maps the on-disk MCP server schema onto the mcp.ServerConfig value the client
// connects with.
func (m mcpServerConfig) toServerConfig() mcp.ServerConfig {
	return mcp.ServerConfig{
		Name:            m.Name,
		Transport:       mcp.Transport(m.Transport),
		Command:         m.Command,
		Args:            m.Args,
		Env:             m.Env,
		Endpoint:        m.Endpoint,
		EnvAllowlist:    m.EnvAllowlist,
		Headers:         m.Headers,
		HeadersEnv:      m.HeadersEnv,
		Auth:            m.Auth,
		ClientID:        m.ClientID,
		ClientSecretEnv: m.ClientSecretEnv,
		Issuer:          m.Issuer,
	}
}

// modelProfileConfig is the on-disk schema for the model profile (CONTEXT: Model profile). It
// mirrors domain.ModelProfile with yaml tags; toModelProfile maps it across so the on-disk shape
// and the value type stay independently evolvable (as mcpServerConfig does for mcp.ServerConfig).
type modelProfileConfig struct {
	ToolCallFormat  string `yaml:"tool-call-format"`
	ToolCallPattern string `yaml:"tool-call-pattern"`
	// ToolCallExample is `tool-call-example:` — one literal call in ToolCallPattern's format, shown
	// to the model verbatim. Custom-regex only, like the pattern, and checked through it at load.
	ToolCallExample string         `yaml:"tool-call-example"`
	Thinking        thinkingConfig `yaml:"thinking"`
	// Tools is the profile's roster axis (ADR 0057 decision 1) — the same `disabled:`/`enabled:`
	// pair the global `tools:` block is written with, applied to THIS model. It is the most specific
	// rung of the roster ladder, so a name here is the last word on that tool in either direction.
	//
	// It is a POINTER because the axis's PRESENCE is a fact of its own: an entry that spells no
	// `tools:` key defers the axis to the next layer, while `tools: {}` states an empty axis and
	// overrides it (ADR 0057 decision 5). A value type cannot tell those two apart — both would
	// arrive as the zero delta — so the distinction is kept where it is true, at the YAML seam, and
	// asked for through spellsToolsAxis.
	Tools *toolsConfig `yaml:"tools"`
}

// spellsToolsAxis reports whether this entry WRITES the roster axis at all — `tools:` present, empty
// lists included — as opposed to leaving it out. It is the axis-presence fact axis-wise resolution
// reads (ADR 0057 decision 5): absence is the "inherit" spelling and defers to the next layer, and
// an explicitly empty axis overrides it. Presence is a property of the FILE, never of
// domain.ModelProfile — the engine is handed one resolved profile and sees no layering at all — so
// it is answered here, off the on-disk schema, and never travels in the domain value.
func (p modelProfileConfig) spellsToolsAxis() bool { return p.Tools != nil }

// toolRosterDelta projects one on-disk `tools:` block onto the domain delta pair, mapping an absent
// block to the zero delta (no deltas at all). It is one function for both rungs — the global block
// and a profile's axis are the same shape (toolsConfig) — so the two can never come to read a list
// differently.
func (t *toolsConfig) toolRosterDelta() domain.ToolRosterDelta {
	if t == nil {
		return domain.ToolRosterDelta{}
	}
	return domain.ToolRosterDelta{Disabled: t.Disabled, Enabled: t.Enabled}
}

// thinkingConfig is the on-disk schema for a model's inline thinking channel (part of the model
// profile). It mirrors domain.ThinkingProfile with yaml tags.
type thinkingConfig struct {
	Style  string `yaml:"style"`
	Start  string `yaml:"start"`
	End    string `yaml:"end"`
	Effort string `yaml:"effort"`
	// PreOpened is `pre-opened:` — the chat template opens the channel before the model's first
	// byte, so the reply carries only the closer (minimax-m3's shape). It only means something
	// under the delimited style, and validateThinkingAxes refuses it beside any other.
	PreOpened bool `yaml:"pre-opened"`
	// CutTokens is `cut-tokens:` — the reasoning limit past which apogee ends a reply that only
	// reasons (ADR 0050, amendment 2026-12-24). Absent and 0 both mean no limit, so the file's
	// presence carries no fact of its own; validateThinkingAxes refuses a negative one.
	CutTokens WholeCount `yaml:"cut-tokens"`
}

// toModelProfile maps the on-disk model-profile schema onto the domain.ModelProfile value the
// loop translates to its parsers at the seam. An empty tool-call-format / thinking style resolves
// to the native, no-inline-thinking default downstream, and an absent `tools:` axis to the zero
// delta — the roster the host would build anyway. The domain value carries the axis's CONTENT and
// not whether it was written: presence stays on the schema (spellsToolsAxis).
func (p modelProfileConfig) toModelProfile() domain.ModelProfile {
	return domain.ModelProfile{
		ToolCallFormat:  domain.ToolCallFormat(p.ToolCallFormat),
		Pattern:         p.ToolCallPattern,
		ToolCallExample: p.ToolCallExample,
		Thinking: domain.ThinkingProfile{
			Style:     domain.ThinkingStyle(p.Thinking.Style),
			Start:     p.Thinking.Start,
			End:       p.Thinking.End,
			PreOpened: p.Thinking.PreOpened,
			Effort:    domain.ThinkingEffort(p.Thinking.Effort),
			CutTokens: int(p.Thinking.CutTokens),
		},
		Tools: p.Tools.toolRosterDelta(),
	}
}

// validateModelProfiles rejects a `model-profiles:` map whose entry names a value outside one of
// the profile's four axes' vocabularies (ADR 0044, ADR 0050). It runs at LOAD, before the layer is
// built, because every one of the four fails INVISIBLY further down: an unknown `tool-call-format`
// or `thinking.style` reaches the parse seam as a word it has no parser for and fails the first
// Rebind naming no config key at all; a `tool-call-pattern` that does not compile becomes a regex
// that matches nothing, so the model's calls are simply never seen; and a typo'd `effort:` reaches
// the wire as an unmapped value and quietly emits nothing — a model that ignores an effort dial and
// a model that was never sent one produce the same reply.
//
// The patterns are walked in sorted order so a file with two bad entries reports the same one on
// every run (the reason toProfileEntries sorts too).
func validateModelProfiles(m map[string]modelProfileConfig) error {
	for _, pattern := range slices.Sorted(maps.Keys(m)) {
		profile := m[pattern]
		if err := validateToolCallAxes(pattern, profile); err != nil {
			return err
		}
		if err := validateThinkingAxes(pattern, profile.Thinking); err != nil {
			return err
		}
	}
	return nil
}

// validateToolCallAxes checks one profile's tool-call half: the format against the three the parse
// seam has a parser for, and the pattern against the format that reads it. The two axes are ONE
// check because the pattern's validity is a property of the PAIR — mandatory under custom-regex,
// read by nothing under the others.
//
// A pattern set under a format that never reads it is REFUSED rather than ignored (user,
// 2026-08-20): a pattern that can never fire is almost always a typo or a half-finished edit, and
// accepting it would leave the user watching a model whose calls go unparsed with a config file
// that reads as though it says how to parse them.
func validateToolCallAxes(pattern string, p modelProfileConfig) error {
	switch format := domain.ToolCallFormat(p.ToolCallFormat); format {
	case "", domain.FormatNative, domain.FormatMarkdownFenced:
		if p.ToolCallPattern != "" {
			return fmt.Errorf("apogee: model-profiles.%s.tool-call-pattern is set but "+
				"model-profiles.%s.tool-call-format is not custom-regex: no other format reads a "+
				"pattern, so this one can never match — set the format to custom-regex, or drop "+
				"the pattern", pattern, pattern)
		}
		if p.ToolCallExample != "" {
			return fmt.Errorf("apogee: model-profiles.%s.tool-call-example is set but "+
				"model-profiles.%s.tool-call-format is not custom-regex: no other format shows the "+
				"model an example call, so this one is never read — set the format to custom-regex, "+
				"or drop the example", pattern, pattern)
		}
	case domain.FormatCustomRegex:
		return validateToolCallPattern(pattern, p.ToolCallPattern, p.ToolCallExample)
	default:
		return fmt.Errorf("apogee: invalid model-profiles.%s.tool-call-format %q: want native, "+
			"markdown-fenced, or custom-regex, or leave the key out for native", pattern, string(format))
	}
	return nil
}

// validateToolCallPattern checks the named-group regex a custom-regex profile parses every tool call
// with: it has to be there, and it has to compile. Neither failure shows itself at runtime — the
// parser falls back to a regex that matches no rune rather than refusing to build — so a missing or
// malformed pattern reads on screen as a model that has simply stopped calling tools.
//
// Past that, the profile must be able to show its model a call the pattern parses back — its
// `tool-call-example:`, or the call derived from the pattern. That rule is processing's
// (ValidateCustomRegexProfile); this check only names the key its verdict falls on, the pattern
// for a pattern fault and the example for an example fault; processing's error quotes the
// pattern and the failing example.
// An example fault with no example given lies in the pattern the call was derived from.
func validateToolCallPattern(pattern, toolCallPattern, toolCallExample string) error {
	if toolCallPattern == "" {
		return fmt.Errorf("apogee: model-profiles.%s.tool-call-pattern is missing: tool-call-format "+
			"custom-regex parses every tool call with it, so a profile without one finds no call at "+
			"all — give the named-group regex, or pick a format that needs none", pattern)
	}
	if _, err := regexp.Compile(toolCallPattern); err != nil {
		return fmt.Errorf("apogee: invalid model-profiles.%s.tool-call-pattern %q: %w — a pattern "+
			"that does not compile parses no tool call at all", pattern, toolCallPattern, err)
	}
	err := processing.ValidateCustomRegexProfile(toolCallPattern, toolCallExample)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, processing.ErrCustomRegexExample) && toolCallExample != "":
		return fmt.Errorf("apogee: invalid model-profiles.%s.tool-call-example: %w — give one "+
			"literal call the tool-call-pattern parses to a tool name and JSON-object arguments",
			pattern, err)
	default:
		return fmt.Errorf("apogee: invalid model-profiles.%s.tool-call-pattern: %w — the pattern "+
			"needs a name and an args group, and a call written in it must parse back through it",
			pattern, err)
	}
}

// validateThinkingAxes checks one profile's thinking half: the style against the three strippers the
// parse seam builds, the delimited style against the token pair it strips with, the pre-opened flag
// against the one style that reads it, the effort against the vocabulary the wire mappings know
// (ADR 0050, widened by ADR 0060), and the reasoning limit against its floor of 0 (a fraction never
// gets this far: WholeCount refuses it in the decoder).
func validateThinkingAxes(pattern string, t thinkingConfig) error {
	if !isKnownThinkingStyle(t.Style) {
		return fmt.Errorf("apogee: invalid model-profiles.%s.thinking.style %q: want none, "+
			"delimited, or harmony, or leave the key out for no inline thinking channel",
			pattern, t.Style)
	}
	if err := validateDelimitedTokens(pattern, t); err != nil {
		return err
	}
	if err := validatePreOpened(pattern, t); err != nil {
		return err
	}
	if effort := domain.ThinkingEffort(t.Effort); !effort.Valid() {
		return fmt.Errorf("apogee: invalid model-profiles.%s.thinking.effort %q: want off, low, "+
			"medium, high, minimal, xhigh, max, or none, or leave the key out for the model's own "+
			"default", pattern, string(effort))
	}
	if t.CutTokens < 0 {
		return fmt.Errorf("apogee: invalid model-profiles.%s.thinking.cut-tokens %d: want a token "+
			"count of 0 or more — 0, like leaving the key out, never cuts a reply",
			pattern, t.CutTokens)
	}
	return nil
}

// validateDelimitedTokens checks the token pair the delimited style strips with: both halves have to
// be there. Neither failure shows itself at runtime — the seam builds the stripper from whatever it
// is given, and an empty token pair strips nothing at all — so a half-configured profile reads on
// screen as a model whose reasoning has simply moved into its visible reply. Only the delimited
// style is checked: tokens left beside another style are inert, not a misconfiguration this refuses.
func validateDelimitedTokens(pattern string, t thinkingConfig) error {
	if domain.ThinkingStyle(t.Style) != domain.ThinkingDelimited {
		return nil
	}
	var missing []string
	if t.Start == "" {
		missing = append(missing, fmt.Sprintf("model-profiles.%s.thinking.start", pattern))
	}
	if t.End == "" {
		missing = append(missing, fmt.Sprintf("model-profiles.%s.thinking.end", pattern))
	}
	if len(missing) == 0 {
		return nil
	}
	return fmt.Errorf("apogee: model-profiles.%s.thinking.style is delimited but %s is not set: "+
		"delimited strips the reasoning a model brackets with that literal token pair, so a profile "+
		"missing either half strips nothing and the thinking lands in the visible reply — set both to "+
		"the tokens the model actually emits, or pick a style that needs none",
		pattern, strings.Join(missing, " and "))
}

// validatePreOpened refuses `pre-opened: true` beside any style other than delimited. The flag is
// read by the delimited stripper alone — it is the delimited channel that the chat template opens
// ahead of the model's first byte, leaving the reply with only its End token — so under another
// style it is inert, and unlike a stray token pair (which validateDelimitedTokens leaves alone) it
// is a claim about the reply's shape that the profile then never acts on: the user who wrote it
// expects the live stream held, and would watch the reasoning land in the visible reply instead.
func validatePreOpened(pattern string, t thinkingConfig) error {
	if !t.PreOpened || domain.ThinkingStyle(t.Style) == domain.ThinkingDelimited {
		return nil
	}
	return fmt.Errorf("apogee: model-profiles.%s.thinking.pre-opened needs style: delimited — only "+
		"the delimited stripper holds the live stream until the channel's first closer, so the flag "+
		"beside any other style does nothing — set style: delimited with its start: and end: "+
		"tokens, or drop the flag", pattern)
}

// isKnownThinkingStyle reports whether s names one of the three strippers the parse seam can build,
// or is the empty value that means the default (no inline channel). It is a predicate here rather
// than a method beside the type because ThinkingStyle carries no Valid of its own, the way
// ThinkingEffort — which the effort axis above asks directly — does.
func isKnownThinkingStyle(s string) bool {
	switch domain.ThinkingStyle(s) {
	case "", domain.ThinkingNone, domain.ThinkingDelimited, domain.ThinkingHarmony:
		return true
	default:
		return false
	}
}

// isResponseReserveShare reports whether f is a `response-reserve:` value the Budget can spend: the
// open range (0, 1), plus the 0 that IS the key's absent state and resolves to apogee's built-in
// share rather than to no reserve at all. It is ONE predicate because the top-level key and a
// `servers:` entry's override are one rule wearing two error messages — the range is a property of
// the NUMBER, a share of a window, not of where in the file it was written.
//
// NaN is tested outright rather than left to the comparisons: it answers false to both bounds, so a
// range test would wave it through to the allocator, which would multiply the window by it
// (internal/context.Allocate guards the same way, for the same reason).
func isResponseReserveShare(f float64) bool {
	return !math.IsNaN(f) && f >= 0 && f < 1
}

// validateResponseReserveFraction rejects a top-level `response-reserve:` outside the range above.
// It runs at LOAD, beside the model-profile check, because the key is a SHARE and every way of
// getting it wrong is silent downstream: 1 or more holds the whole window back and leaves no prompt
// to send, a negative share has no meaning, and NaN is not a share at all. Refusing here is what
// keeps the number the user typed, and the file it is in, still nameable in the error.
func validateResponseReserveFraction(fraction float64) error {
	if !isResponseReserveShare(fraction) {
		return fmt.Errorf("apogee: response-reserve: %v is not a share of the context window — give "+
			"the part of the window to hold back for the model's reply, above 0 and below 1 "+
			"(0.2 ⇒ a fifth of the window), or remove the key to take apogee's own 0.20", fraction)
	}
	return nil
}

// toProfileEntries projects the on-disk `model-profiles:` map onto the ordered entry list the
// composition root matches a model name against (ADR 0044). The map is sorted BY PATTERN because a
// Go map has no order and three surfaces read this slice — the /settings row's diff, the resolution
// itself, and any test pinning it — so an unordered projection would report a change the user did
// not make and pick a different winner between two runs of the same file.
//
// Order is a determinism property only: profiles.Resolve ranks by pattern length and breaks ties
// lexicographically, so the winner is the same whatever order the entries arrive in.
//
// Each entry carries its roster-axis PRESENCE across as well (ADR 0057 decision 5): axis-wise
// resolution has to tell an entry that leaves `tools:` out — which defers the axis to the next
// layer — from one that writes it empty, which overrides that layer with no deltas at all. The two
// project to the same domain value, so the fact travels beside the profile rather than in it, and
// this projection is the only place it crosses from the file into the resolver.
func toProfileEntries(m map[string]modelProfileConfig) []profiles.Entry {
	patterns := slices.Sorted(maps.Keys(m))

	entries := make([]profiles.Entry, 0, len(patterns))
	for _, pattern := range patterns {
		entries = append(entries, profiles.Entry{
			Pattern:     pattern,
			Profile:     m[pattern].toModelProfile(),
			SpellsTools: m[pattern].spellsToolsAxis(),
		})
	}
	return entries
}

// applyFile writes what every key of the schema resolves to from the FILE alone onto o: the value
// the file states, or the key's built-in default where it states nothing. It is a full reset of the
// fields the config schema owns — no value from an earlier resolution survives it — which is what
// lets the two sources above the file be applied straight onto the caller's own Options.
//
// WHICH field carries a key — and what the file has to say to state it, which differs by kind (an
// empty string, a nil pointer, a zero number, a present-but-empty list) — is the key's own registry
// row (Key.fromFile). A key added to the schema is therefore read here by the act of being
// described, rather than by a branch someone had to remember to add beside thirty-seven others.
// The rows are applied in the registry's order, which is also the order a first refusal is met in;
// the order does not otherwise affect the outcome — each key writes its own field, and precedence
// is the order the SOURCES are applied in.
//
// A value a key refuses is refused HERE, in the row's own sentence, and the pass stops at it: the
// keys the file spells as text a parse can refuse land through the row's Set (checkedField,
// keyfield.go), while every other scalar is copied across as typed. The pass is
// the one projection both startup and every live re-read make, so the refusal is one sentence in
// both places — and a bad value edited into the file under a running session REFUSES on the
// re-read, through the loader's error, where it once resolved to the key's default in silence.
func applyFile(o *Options, fc fileConfig) error {
	for _, k := range KeyRegistry {
		if err := k.fromFile(o, fc); err != nil {
			return err
		}
	}
	return nil
}

// LoadFileConfig reads and parses the config file and answers with what it alone resolves to: every
// key of the schema at the value the file states, or at its built-in default where the file states
// nothing. An absent file is not an error but the common case — a config file is optional — and
// answers with the defaults. A malformed file IS a hard error: silently ignoring it would mask a
// typo'd setting — and so is a value a key refuses (applyFile), in the sentence startup refuses it
// with. readFile is injected so the loader is testable without touching the filesystem.
//
// It is the same projection resolution starts from (applyFile), which is what lets a surface that
// re-reads ONE block of the file — the /settings applies, which re-resolve the block they just
// wrote — resolve it exactly as startup did, without a second reading of the schema.
//
// A config still written in the retired schema is REFUSED here, before anything is projected: the
// decoder ignores keys the struct no longer has, so without the sniff a working `endpoint:` would
// simply stop being read and the session would report no server configured, with nothing pointing
// at the four lines that ARE the configuration. This reader never writes: the /settings applies
// re-read their block through it under a running session, and apogee does not rewrite a config file
// out from under a session, so the refusal spells the replacement out instead. The whole-file live
// re-read (the /settings and file-watcher reload) refuses the same way, through [Files.Reread].
// The one migrating read is ResolveOptions' startup pass, which performs the one-time fold of ADR
// 0036 decision 9 and announces it through notify.
func LoadFileConfig(path string, readFile func(string) ([]byte, error), notify func(string)) (Options, error) {
	fc, err := parseConfigFile(path, readFile, notify, false)
	if err != nil {
		return Options{}, err
	}
	var o Options
	if err := applyFile(&o, fc); err != nil {
		return Options{}, err
	}
	return o, nil
}

// parseConfigFile is that read and parse alone, stopping at the decoded schema: resolution needs
// the parsed file itself for the one refusal a resolved value cannot carry (a context-files name
// under a block that is switched off), so the two halves are separable here rather than folded
// into one exported call.
func parseConfigFile(path string, readFile func(string) ([]byte, error), notify func(string),
	mayMigrate bool) (fileConfig, error) {
	data, present, err := readConfigData(path, readFile, notify, mayMigrate)
	if err != nil || !present {
		return fileConfig{}, err
	}
	return decodeConfigData(path, data, notify)
}

// readConfigData reads the global config file and runs the legacy migration over it, answering the
// migrated bytes and whether there was a file at all: an empty path and an absent file both answer
// present=false with no error, since a config file is optional.
func readConfigData(path string, readFile func(string) ([]byte, error), notify func(string),
	mayMigrate bool) ([]byte, bool, error) {
	if path == "" {
		return nil, false, nil
	}
	data, err := readFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("apogee: read config %q: %w", path, err)
	}
	data, note, err := migrateLegacyConfig(path, data, time.Now(), mayMigrate)
	if err != nil {
		return nil, false, err
	}
	if note != "" {
		notify(note)
	}
	return data, true, nil
}

// decodeConfigData decodes the migrated bytes of the global file into the schema, announces the
// keys the schema does not spell, and runs the whole-file checks (checkFileConfig).
func decodeConfigData(path string, data []byte, notify func(string)) (fileConfig, error) {
	var fc fileConfig
	if err := yaml.Unmarshal(data, &fc); err != nil {
		return fileConfig{}, fmt.Errorf("apogee: parse config %q: %w", path, err)
	}
	// A key the schema does not spell is announced, never refused: the decoder above has already
	// ignored it, so the notice is the only trace a misspelled key leaves. It walks the MIGRATED
	// bytes, so a retired key the fold consumed is not reported a second time. The line reaches
	// the user at startup, and again from a live re-read of the file (the settings round trip's
	// projection collects notify and reports what is new against its baseline), so a key mistyped
	// mid-session is said at the save that introduced it.
	for _, unknown := range unknownKeys(data) {
		notify(fmt.Sprintf(unknownKeyNotice, path, unknown.key, unknown.line))
	}
	if err := checkFileConfig(&fc); err != nil {
		return fileConfig{}, err
	}
	return fc, nil
}

// checkFileConfig canonicalises the decoded `servers:` list and refuses the blocks whose defects
// are facts about the decoded document as a whole — the model profiles, the Reactions and the
// top-level reply share. It runs on the global file alone and again on the document a Project
// config was layered into (layer.go), so both are judged by one set of checks.
func checkFileConfig(fc *fileConfig) error {
	canonicaliseServers(fc)
	if err := validateModelProfiles(fc.ModelProfiles); err != nil {
		return err
	}
	if err := validateReactionBlocks(fc.Reactions); err != nil {
		return err
	}
	return validateResponseReserveFraction(fc.ResponseReserve)
}

// legacyFileConfig is the retired half of the schema — and ONLY that half: the top-level
// `endpoint:`/`api-key:`/`host-alias:`/`model:` quadruple ADR 0036 folded into the `servers:` list.
// It exists so the four keys can still be READ off a config that has them, which fileConfig can no
// longer do; a plain unmarshal ignores unknown keys, so a config apogee has quietly stopped
// understanding is indistinguishable from one that never said anything.
//
// Nothing resolves from it. Its only job is to answer "was this file written in the old schema,
// and what did it say" — the two facts the migration needs, both when it performs the one-time
// verified rewrite for the user (configmigrate.go) and when it has to refuse and spell the
// replacement out for them to paste.
type legacyFileConfig struct {
	Endpoint  string `yaml:"endpoint"`
	APIKey    string `yaml:"api-key"`
	HostAlias string `yaml:"host-alias"`
	Model     string `yaml:"model"`
}

// isEmpty reports whether the file carried none of the retired keys — the new-schema case, which
// is every config from here on.
func (lc legacyFileConfig) isEmpty() bool {
	return lc.Endpoint == "" && lc.APIKey == "" && lc.HostAlias == "" && lc.Model == ""
}

// name is what the entry these keys fold into is called: the old `host-alias:` if the config gave
// one — it did exactly this job for the startup endpoint — and otherwise the endpoint's own host,
// which is the alias the footer would have fallen back to anyway (hostFromEndpoint).
func (lc legacyFileConfig) name() string {
	if alias := strings.TrimSpace(lc.HostAlias); alias != "" {
		return alias
	}
	if host := hostFromEndpoint(lc.Endpoint); host != "" {
		return host
	}
	return "my-box"
}

// block renders the retired keys as the `servers:` entry and `server:` pointer that replace them —
// the paste-able answer that makes a refused migration a two-minute edit rather than a research
// task. The api key is echoed back because it is part of the configuration being moved; it came out
// of this same file and goes back into it.
func (lc legacyFileConfig) block() string {
	var b strings.Builder
	name := lc.name()
	b.WriteString("servers:\n")
	b.WriteString("  - name: " + name + "\n")
	b.WriteString("    endpoint: " + lc.Endpoint + "\n")
	if lc.APIKey != "" {
		b.WriteString("    api-key: " + lc.APIKey + "\n")
	}
	if lc.Model != "" {
		b.WriteString("    model: " + lc.Model + "\n")
	}
	b.WriteString("\nserver: " + name + "\n")
	return b.String()
}

// ----------------------------------------------------------------------------
// The environment and flag layers
// ----------------------------------------------------------------------------

// Environment variable names, prefixed APOGEE_ to namespace the process environment.
//
// They fall in four groups. EnvServer/EnvMode/EnvBypass and the two headless budgets
// (EnvHeadlessMaxTurns/EnvHeadlessMaxWallTime) are read through the registry rows their keys carry
// (Key.EnvVar). EnvConfig/EnvWorkspace are read by ApplyConfig directly, because
// they name the roots resolution itself runs in and so cannot be config keys. EnvEndpoint/
// EnvModel/EnvAPIKey are the raw startup overrides ADR 0036 DETACHED from the schema: they no
// longer describe config keys — they build or overlay the startup server entry — so they are
// named here and resolved by the startup-override resolver rather than by a layer.
// EnvNoUpdateCheck is the one switch that forces a config key without carrying its value: any
// non-empty value turns `update-check` off (ADR 0097), so it is applied by hand after the env
// pass (applyNoUpdateCheck) rather than through the row, whose Set would read `1` as true.
const (
	EnvEndpoint      = "APOGEE_ENDPOINT"
	EnvServer        = "APOGEE_SERVER"
	EnvModel         = "APOGEE_MODEL"
	EnvMode          = "APOGEE_MODE"
	EnvBypass        = "APOGEE_BYPASS"
	EnvAPIKey        = "APOGEE_API_KEY"
	EnvConfig        = "APOGEE_CONFIG"
	EnvWorkspace     = "APOGEE_WORKSPACE"
	EnvNoUpdateCheck = "APOGEE_NO_UPDATE_CHECK"

	EnvHeadlessMaxTurns    = "APOGEE_HEADLESS_MAX_TURNS"
	EnvHeadlessMaxWallTime = "APOGEE_HEADLESS_MAX_WALL_TIME"
)

// updateCheckPath is the registry path EnvNoUpdateCheck forces, named once for the two hand-coded
// sites that read the variable: the override itself and its /settings marker.
const updateCheckPath = "update-check"

// applyNoUpdateCheck forces `update-check` off when EnvNoUpdateCheck is set to any non-empty value.
// It is the one override ADR 0043 does not route through the registry row: the row carries no
// EnvVar because the variable does not spell the key's value — applyEnv would hand `1` to the row's
// bool Set and turn the check ON. ResolveOptions calls it right after applyEnv, so it ranks where
// every other variable does: above both files. There is no flag to outrank it.
func applyNoUpdateCheck(o *Options, getenv func(string) string) {
	if getenv(EnvNoUpdateCheck) != "" {
		o.UpdateCheck = false
	}
}

// applyEnv overlays the APOGEE_* variables; an unset (or empty) variable leaves the value below it
// standing. Which variable carries which key is the registry's to say (Key.EnvVar), so this reads
// names out of the rows rather than repeating them: a key whose row names no variable has no
// environment source at all. The variables that name no config key — APOGEE_ENDPOINT,
// APOGEE_API_KEY, APOGEE_MODEL — are not read here at all: since ADR 0036 they override the
// startup SERVER rather than a file key, so they are resolved outside this loop. A
// set-but-unparseable value — APOGEE_BYPASS=maybe, APOGEE_MODE=fast — is a hard error rather than
// a silently-ignored setting: the row's Set refuses it in the sentence the settings writer would
// use, and this pass puts the variable's name and the value in front of that sentence, so the
// refusal names its source. getenv is injected so the pass is testable without mutating the
// process environment.
func applyEnv(o *Options, getenv func(string) string) error {
	for _, k := range KeyRegistry {
		if k.fromEnv == nil || k.EnvVar == "" {
			continue
		}
		v := getenv(k.EnvVar)
		if v == "" {
			continue
		}
		if err := k.fromEnv(o, v); err != nil {
			return fmt.Errorf("apogee: invalid %s %q: %w", k.EnvVar, v, sansPrefix{err})
		}
	}
	return nil
}

// sansPrefix is a row's refusal with the package prefix taken off its front, for a site that puts
// a lead of its own in front of the sentence — the env pass's variable and value — and says
// "apogee:" once, ahead of the lead, rather than once per layer. The sentence is otherwise the
// row's, word for word, and the refusal itself stays reachable through Unwrap.
type sansPrefix struct{ err error }

func (e sansPrefix) Error() string { return strings.TrimPrefix(e.err.Error(), "apogee: ") }
func (e sansPrefix) Unwrap() error { return e.err }

// applyFlags overlays the parsed flags, writing a key only when its flag was explicitly set
// (changed reports cobra's per-flag Changed). An unset flag carries its zero default, which must
// not shadow the source below — so it is skipped. flags is the Options as the parser filled it,
// read separately from the Options being resolved because the file pass has already overwritten
// those same fields. The flag NAMES come from the registry rows, like the variable names above: a
// key whose row names no flag cannot be carried by one. `--endpoint` and `--model` are absent for
// the same reason APOGEE_ENDPOINT is (ADR 0036): they name no config key.
func applyFlags(o *Options, flags Options, changed func(string) bool) {
	for _, k := range KeyRegistry {
		if k.fromFlag == nil || k.FlagName == "" {
			continue
		}
		if !changed(k.FlagName) {
			continue
		}
		k.fromFlag(o, flags)
	}
}

// Source names which precedence source supplied a key's value, in the order they rank:
// flag > env > project > global > default. The project and global sources are the two config files
// (ADR 0096: the Project config is layered over the global file), and default is neither file nor
// an override stating the key. [Options.SourceOf] answers it per key; there is no zero value a
// resolution reports.
type Source string

const (
	SourceDefault Source = "default" // no file, variable or flag stated the key: the built-in default
	SourceGlobal  Source = "global"  // the global config file stated the key
	SourceProject Source = "project" // the Project config stated the key, over the global file
	SourceEnv     Source = "env"     // an APOGEE_* variable set the key
	SourceFlag    Source = "flag"    // an explicitly-set command-line flag set the key
)

// SourceOf reports which source supplied the value this run resolved for the key at the registry
// path: an override (Overrides) first, then the Project config layer (ProjectKeys), then the global
// file (GlobalKeys), and the built-in default otherwise. It reads the three facts resolution
// recorded because the resolved value no longer carries them — precedence collapsed the layers.
// A tighten-only list counts as the project's only when the project layer added an entry the
// global list lacks, which is exactly what ProjectKeys records for it.
func (o *Options) SourceOf(path string) Source {
	switch {
	case o.Overrides[path] != "":
		return o.Overrides[path]
	case o.ProjectKeys[path]:
		return SourceProject
	case o.GlobalKeys[path]:
		return SourceGlobal
	default:
		return SourceDefault
	}
}

// overrideSources reports which higher-precedence source beat the config file for each key this
// run, keyed by registry path. Resolution COLLAPSES the layers into one value, so afterwards the
// winner is no longer recoverable from the resolved settings — and a surface that shows a key's
// value has to be able to say "this is not what your file says": a `/settings` row rendered
// without the marker would present an environment variable's value as the file's, and offer to
// persist an edit that the override would keep swallowing for the rest of the run.
//
// The predicates are deliberately the SAME two the passes themselves are gated on (applyFlags'
// changed, applyEnv's non-empty getenv), read off the same registry rows, so the marker cannot
// claim a source that did not actually win. Keys absent from the map resolved from the file or the
// default, which is the majority and needs no entry; which of those three it was is the files'
// fact, which [Options.SourceOf] reads off ProjectKeys and GlobalKeys.
func overrideSources(changed func(string) bool, getenv func(string) string) map[string]Source {
	sources := make(map[string]Source, len(KeyRegistry))
	for _, k := range KeyRegistry {
		switch {
		case k.fromFlag != nil && k.FlagName != "" && changed(k.FlagName):
			sources[k.Path] = SourceFlag
		case k.fromEnv != nil && k.EnvVar != "" && getenv(k.EnvVar) != "":
			sources[k.Path] = SourceEnv
		}
	}
	// The hand-coded override's marker, read off applyNoUpdateCheck's own predicate (the ADR 0043
	// exception above): its row names no variable, so the loop cannot see it.
	if getenv(EnvNoUpdateCheck) != "" {
		sources[updateCheckPath] = SourceEnv
	}
	return sources
}

// ----------------------------------------------------------------------------
// The orchestrator
// ----------------------------------------------------------------------------

// ResolveOptions resolves every configured value onto opts, in precedence order: the built-in
// defaults and the config files first (one pass over the one document the Project config is
// layered into the global file as — see parseLayeredConfig), then the APOGEE_* variables, then the
// explicitly-set flags — so a flag beats a variable beats the files beat the default. Every source
// writes onto opts itself, which is what makes applying them in that order the precedence rule;
// the file pass writes every key of the schema, so no value from a previous resolution survives it.
//
// The global config file lives at <apogee-home>/config.yaml, where the home follows
// --config > APOGEE_CONFIG > ~/.apogee; the file cannot set the home (it lives inside it), so
// --config / APOGEE_CONFIG are resolved onto opts first. The workspace honours
// --workspace > APOGEE_WORKSPACE > cwd the same way, and the Project config is read from the
// Project root that workspace resolves to (internal/projectroot) — unless opts.GlobalConfigOnly
// says this Driver takes no project layer. Which keys each file stated is recorded on
// opts.GlobalKeys and opts.ProjectKeys. changed, getenv and readFile are injected so
// the whole chain is testable end-to-end, and so is hostID — the machine identity the Host
// acknowledgement ladder is selected by (ADR 0012, amendment 2026-07-21) — which is what lets a
// test pin that ladder off whatever host it runs on. [ApplyConfig] passes the live platform.HostID().
//
// What resolution deliberately does NOT produce is an endpoint: which server a session runs on is
// selected from the resolved `servers:` list afterwards (ApplyConfig), because the answer needs the
// list and the chosen name in one hand (ADR 0036).
//
// It returns the soft notices resolution produced — today only malformed `unconfined-hosts`
// entries, which are skipped rather than fatal (the ADR 0016 posture the validated-set surface
// established: a data defect degrades, it never blocks startup) — beside any refusal, so a caller
// can report both. A config that cannot be honoured IS refused here: the blocks whose defects are
// machine-independent facts about the file are validated once the sources are in, where the message
// can name the key and the value.
func ResolveOptions(opts *Options, changed func(string) bool, getenv func(string) string,
	readFile func(string) ([]byte, error), notify func(string), hostID string) ([]string, error) {
	notices, _, err := resolveOptions(opts, changed, getenv, readFile, notify, hostID, true)
	return notices, err
}

// resolveOptions is [ResolveOptions] answering, beside the notices, the [ProjectOffer] the same
// read resolved — the Project config's proposed and rejected entries, which opts never carries.
// Any error answers the zero offer. mayMigrate says whether this is the startup pass, the one read
// that may fold a retired shape.
func resolveOptions(opts *Options, changed func(string) bool, getenv func(string) string,
	readFile func(string) ([]byte, error), notify func(string), hostID string,
	mayMigrate bool) ([]string, ProjectOffer, error) {
	opts.ConfigDir = resolveConfigDir(opts.ConfigDir, changed, getenv)
	if !changed("workspace") {
		if v := getenv(EnvWorkspace); v != "" {
			opts.Workspace = v
		}
	}
	// Which files this resolution reads: the source already recorded on opts — a re-read under a
	// running session reads the files its session booted on — or the one the home and workspace
	// name, walked once here. Recorded before any refusal, so every return leaves it standing.
	if opts.Files.IsZero() {
		opts.Files = ResolveFiles(opts.ConfigDir, opts.Workspace, opts.GlobalConfigOnly, notify)
	}
	// The one reader that may MIGRATE — and only as the startup pass: a config still written in a
	// retired shape is folded here and announced through notify. A live re-read under a running
	// session ([Files.Reread] — the /settings and file-watcher reload) refuses it with
	// ErrRetiredShape instead, as LoadFileConfig does, so a file a session is running on is never
	// rewritten and no backup is written. The migration is the global file's alone: the Project
	// config is layered over the migrated global document (layer.go) and is never rewritten.
	fc, stated, err := parseLayeredConfig(opts.Files.GlobalPath(), opts.Files.ProjectRoot(), readFile,
		notify, mayMigrate)
	if err != nil {
		return nil, ProjectOffer{}, err
	}
	// The flag values, before the file pass below overwrites the three fields cobra binds: an unset
	// flag carries its zero default, so what a flag SAYS is only meaningful together with whether it
	// was changed, which is applyFlags' own test.
	flags := *opts
	// The file pass refuses a value a key cannot take in the row's own sentence — the same pass,
	// and the same sentence, a live re-read (LoadFileConfig) refuses it with.
	if err := applyFile(opts, fc); err != nil {
		return nil, ProjectOffer{}, err
	}
	opts.GlobalKeys, opts.ProjectKeys = stated.global, stated.project
	opts.DangerousRules.ProjectAdd = stated.projectDangerous
	opts.AllowRules = stated.projectAllow.effective(opts.AllowRules.Rules)
	opts.MCPServers = stated.projectServers.effective(opts.MCPServers)
	opts.Reactions = stated.projectReactions.effective(opts.Reactions)
	if err := applyEnv(opts, getenv); err != nil {
		return nil, ProjectOffer{}, err
	}
	applyNoUpdateCheck(opts, getenv)
	applyFlags(opts, flags, changed)
	// The one collapse no row can make, so it runs here and last: confine-to-workspace's EFFECTIVE
	// value also depends on whether a Host acknowledgement names THIS machine (ADR 0012 + its
	// 2026-07-21 amendment), which needs the host identity — a fact no key holds. Both halves come
	// from the FILE alone: neither has an environment variable or a flag, so the invocation
	// environment can neither flip the switch nor name a host.
	confine, notices := resolveConfineToWorkspace(opts.ConfineToWorkspace, opts.UnconfinedHosts, hostID)
	opts.ConfineToWorkspace = confine
	// A present block that cannot be honoured is a hard error: an out-of-range port would otherwise
	// surface as a degraded rung at the first presentation, long after the typo (ADR 0019 §4 degrades
	// MECHANISM failures, not config).
	if err := opts.Present.Validate(); err != nil {
		return notices, ProjectOffer{}, err
	}
	// A ui block naming a spinner style this build has no animation for is the same kind of loud
	// startup error: silently resolving it to another style would leave the user staring at a
	// spinner their config did not ask for, with nothing pointing at the typo.
	if err := opts.UI.Validate(); err != nil {
		return notices, ProjectOffer{}, err
	}
	if err := footerColorRoles(opts.UI.FooterColors); err != nil {
		return notices, ProjectOffer{}, err
	}
	// A `sessions:` block whose age is not a length of time, or whose count is not a number of
	// records, is the same kind of loud startup error — and a louder one to get wrong silently: a
	// retention policy that quietly resolved to "off" is discovered by the disk filling up months
	// later, with nothing pointing at the typo.
	if err := opts.Sessions.Validate(); err != nil {
		return notices, ProjectOffer{}, err
	}
	// And what only this machine can answer about the block: a watched home that is this apogee's
	// own, and a share group the machine lacks or the user is not in. A home that cannot be resolved
	// skips the first check rather than failing here — resolveRoots refuses it with a clearer error.
	ownHome, homeErr := ApogeeHome(opts.ConfigDir)
	if homeErr != nil {
		ownHome = ""
	}
	if err := opts.Sessions.ValidateHost(ownHome); err != nil {
		return notices, ProjectOffer{}, err
	}
	// A system-prompt block that contradicts itself — both spellings of one prompt at one level,
	// or a per-model entry carrying no prompt at all — is a defect in the FILE, independent of
	// this machine and of which model this run resolves, so it is refused here for every level.
	// Whether the SELECTED source's file reads and its placeholders are known is
	// ResolveSystemPrompt's job, after model resolution (ADR 0023).
	if err := opts.SystemPrompt.Validate(); err != nil {
		return notices, ProjectOffer{}, err
	}
	// A context-file NAME that cannot be a workspace file — empty, rooted, drive-scoped, climbing
	// out with "..", or listed twice — is the same kind of machine-independent defect in the file,
	// refused here where the message can name `context-files.names` and the value. It is asked of
	// the FILE's block rather than of the resolved list because the two spellings of "off" collapse
	// that list to nothing, and a bad name is a defect whatever `enable:` says — a block that is off
	// today gets switched on months later, by which time the typo has lost its context. Whether the
	// named files exist is deliberately not asked: discovery is the feature (contextFilesSettings).
	if err := fc.contextFiles().validate(); err != nil {
		return notices, ProjectOffer{}, err
	}
	// A `servers:` entry that could never be switched to — no name, no endpoint, or a name an
	// earlier entry already took — is refused here for the same reason: it is a defect in the file,
	// independent of this machine and of whether the session ever reaches for that server. Left to
	// the moment of the switch it would surface as an entry that cannot be selected, or a name
	// resolving to whichever entry happened to come first, long after the line was written.
	if err := ValidateServers(opts.Servers); err != nil {
		return notices, ProjectOffer{}, err
	}
	return notices, stated.offer(), nil
}

// ApplyConfig is [ResolveOptions] on the live machine plus the step that needs its result: which of
// the resolved `servers:` entries this session starts on. notify receives resolution's soft notices
// — a malformed acknowledgement is reported and skipped, never fatal — on stderr, like the other
// pre-TUI startup lines. The one-time legacy migration announces itself the same way — it is made
// by ResolveOptions' startup pass, the one migrating read: a file apogee
// rewrote on the user's behalf must say so where they will see it.
//
// One error is deliberately returned LAST, after every value has been written back:
// [StartupUndetermined], the refusal that says the config could not name a startup server. Every
// Driver still receives it, so a driver that cannot ask a human refuses exactly as it did before
// (item 3's hard errors); but the TUI answers it by starting pre-bound (ADR 0036 decisions 3 and
// 7), and it can only do that if the rest of the resolution — the servers list to pick from, the
// mode, the roots — is standing in opts by the time it reads the refusal.
func ApplyConfig(opts *Options, changed func(string) bool, getenv func(string) string, readFile func(string) ([]byte, error), notify func(string)) error {
	_, err := ApplyConfigOffer(opts, changed, getenv, readFile, notify)
	return err
}

// ApplyConfigOffer is [ApplyConfig] answering, beside the error, the [ProjectOffer] the same read
// resolved — the Project config's proposed and rejected entries, which opts never carries — built
// fresh, so it shares no backing array with opts. [StartupUndetermined] still comes back LAST with
// the offer filled, as opts is; any other error answers the zero offer. Every return leaves the
// files it read recorded on opts ([Options.Files]).
func ApplyConfigOffer(opts *Options, changed func(string) bool, getenv func(string) string,
	readFile func(string) ([]byte, error), notify func(string)) (ProjectOffer, error) {
	return applyConfigOffer(opts, changed, getenv, readFile, notify, true)
}

// applyConfigOffer is [ApplyConfigOffer] told whether it is the startup pass (mayMigrate), the one
// read that may fold a retired shape; a re-read under a running session ([Files.Reread]) is not.
func applyConfigOffer(opts *Options, changed func(string) bool, getenv func(string) string,
	readFile func(string) ([]byte, error), notify func(string), mayMigrate bool) (ProjectOffer, error) {
	notices, offer, err := resolveOptions(opts, changed, getenv, readFile, notify, platform.HostID(),
		mayMigrate)
	for _, n := range notices {
		notify(n)
	}
	if err != nil {
		return ProjectOffer{}, err
	}
	// Which server this session starts on. It is the last step of resolution rather than part of it
	// (ADR 0036): the answer needs the resolved list, the resolved name and the raw invocation
	// overrides together, and a name that matches nothing is a fact about that triple, not about
	// any one key. The overrides are read straight off opts: they name no config key, so nothing
	// above wrote the flag-bound endpoint/model fields they come from.
	//
	// A selection that cannot be made is NOT returned here: the refusal is held and returned at the
	// very end, so a Driver that answers it by asking the human (the TUI's pre-bound start) still
	// receives a fully-resolved opts to ask WITH. The startup entry is the zero one in that case,
	// which writes the empty endpoint/model/key a session with no upstream honestly has.
	raw := resolveStartupOverrides(*opts, changed, getenv)
	startup, startupErr := resolveStartupEntry(raw, opts.StartupServer, opts.Servers,
		FilePath(opts.ConfigDir), opts.ServerFlagBound)
	opts.Endpoint = startup.Endpoint
	opts.Model = startup.Model
	opts.APIKey = startup.APIKey
	// And the other two spellings of that same token: the command to run for it and the variable to
	// read it from, carried as written for the composition root to RESOLVE at the seam that needs
	// the key (KeyResolver). They travel beside the literal rather than in place of it because the
	// overlay above is a literal — an `APOGEE_API_KEY` run is a literal-source run whatever the
	// entry named — and because nothing here may run a command: resolution stays offline at load,
	// exactly as ValidateServers does (design call 4).
	opts.APIKeyCmd = startup.APIKeyCmd
	opts.APIKeyEnv = startup.APIKeyEnv
	opts.HostAlias = startup.Name
	// Whether that entry came out of the list or out of the invocation. A configured entry always
	// has a name (ValidateServers refuses one without) and the ephemeral override entry never does,
	// so namelessness IS the distinction — the same invariant the alias fallback below leans on.
	// An undetermined startup is neither: nothing was selected, so there is nothing to synthesize a
	// switch row for either.
	opts.StartupEphemeral = startupErr == nil && startup.Name == ""
	// A roster name that matches no tool — in either half of the global `tools:` block or of any
	// `model-profiles:` entry's axis — is a NOTICE, never a refusal, and so is a name written under
	// both halves of one block: the lists are how a roster is tuned on evidence, and a typo in one
	// must cost the user the tool they meant to move rather than the session. They are reported here
	// rather than where the lists are read, at the same startup boundary the confinement notices
	// come out of.
	for _, n := range rosterNotices(
		domain.ToolRosterDelta{Disabled: opts.ToolsDisabled, Enabled: opts.ToolsEnabled},
		opts.ModelProfiles,
	) {
		notify(n)
	}
	// And an `mcp-servers:` entry that narrows an environment no child of its own will ever have:
	// `env-allowlist:` is read by the stdio launch alone, so an `sse` or `streamable-http` entry
	// that spells it says nothing to anyone. Reported at this same startup boundary, and a notice
	// rather than a refusal for the roster lists' reason — the entry loads exactly as written.
	for _, n := range mcpEnvAllowlistNotices(opts.MCPServers) {
		notify(n)
	}
	// Its mirror: `headers:` / `headers-env:` ride an HTTP request, which a stdio server never
	// receives, so a stdio entry that spells either key is told so at the same boundary.
	for _, n := range mcpStdioHeaderNotices(opts.MCPServers) {
		notify(n)
	}
	// Which source won, for the keys where more than one could have: the resolved values above no
	// longer carry that fact, and the /settings pane has to mark a row the environment or a flag is
	// overriding (see overrideSources). Recorded from the same predicates the environment and flag
	// passes are gated on.
	opts.Overrides = overrideSources(changed, getenv)
	// A configured entry always has a name (ValidateServers refuses one without), so this fallback
	// is for the entry that has none: the unnamed startup entry a raw `--endpoint`/`APOGEE_ENDPOINT`
	// override builds, which has no label but still has to be called something in the footer — and,
	// since that label is also what its synthesized switch row is called, something no configured
	// entry already answers to.
	if opts.HostAlias == "" {
		opts.HostAlias = aliasFromEndpoint(opts.Endpoint, opts.Servers)
	}
	// And the entry itself, held ONCE for everything the composition root reads off it beyond the
	// flag-bound trio above — the launcher key, the fan-out pin, the reply cap, the window pin and
	// bound, the reply share, the forced dialect, the human's `description:` — each the SELECTED
	// entry's own value, carried as written for the root to resolve where it is needed (ADR 0029
	// decision 4, 0039, 0045 decision 3, 0046, 0060 decision 3, 0069). It is written AFTER the alias
	// fallback so its Name is what HostAlias is: the configured entry's own name, or the host-derived
	// label the ephemeral override entry is called by, which is what the bind names the session's
	// server and what an unattended run's seat line states. The ephemeral entry carries none of the
	// per-entry facts, which leaves an override run discovering, deriving and on the top-level keys.
	opts.StartupEntry = startup
	opts.StartupEntry.Name = opts.HostAlias
	// Held from the selection step above: everything is resolved, so the caller that can ask a
	// human has what it needs to ask, and the caller that cannot refuses with the same message it
	// has always printed.
	return offer, startupErr
}

// startupOverrides carries the raw invocation overrides ADR 0036 detached from the config schema:
// the endpoint this run is pointed at, the bearer token it sends, and the model hint it asks for.
// They are no longer config keys with a value that could be edited or persisted — they describe
// ONE run's upstream, which is why they are resolved on their own rather than through a layer, and
// why nothing ever writes them back. An empty field means the run named no override of that kind.
type startupOverrides struct {
	endpoint string
	apiKey   string
	model    string
}

// startupOverride binds one raw override to the sources it is read from. It exists for the same
// reason a registry row does — so the environment-variable and flag NAMES have exactly one home,
// and a source that is advertised is a source that is read — but it deliberately hangs off no
// registry row: since ADR 0036 these names describe no config key, and the bijection guard pins
// registry rows to `fileConfig` tags that no longer exist for them.
//
// fromFlag is nil for an override with no flag, which today is the api key: there is no
// --api-key on purpose, because a secret on the command line lands in shell history and in `ps`
// output. into is what projects a resolved text onto the struct above.
type startupOverride struct {
	envVar   string
	flagName string
	fromFlag func(opts Options) string
	into     func(o *startupOverrides, text string)
}

// startupOverrideSources is that table, in the order the overrides compose a server entry.
var startupOverrideSources = []startupOverride{
	{
		envVar:   EnvEndpoint,
		flagName: "endpoint",
		fromFlag: func(opts Options) string { return opts.Endpoint },
		into:     func(o *startupOverrides, text string) { o.endpoint = text },
	},
	{
		envVar: EnvAPIKey,
		into:   func(o *startupOverrides, text string) { o.apiKey = text },
	},
	{
		envVar:   EnvModel,
		flagName: "model",
		fromFlag: func(opts Options) string { return opts.Model },
		into:     func(o *startupOverrides, text string) { o.model = text },
	},
}

// StartupOverrideFlags names the command-line flags startup-override resolution reads — the flag
// half of the detached `APOGEE_ENDPOINT`/`APOGEE_API_KEY`/`APOGEE_MODEL` trio, which describe no
// config key and so appear in no registry row. Resolution asks the Driver's flag set whether each
// was set (cobra's Changed), so a name here that the Driver never registers is a question nothing
// can answer: the composition root's own test walks this list against its command to keep the two
// from drifting, which is why the table is readable from outside rather than restated there.
func StartupOverrideFlags() []string {
	names := make([]string, 0, len(startupOverrideSources))
	for _, src := range startupOverrideSources {
		if src.flagName != "" {
			names = append(names, src.flagName)
		}
	}
	return names
}

// resolveStartupOverrides reads the raw overrides off the flags and the environment, the flag
// beating the variable within each pair — the same precedence the config keys ride, applied to
// values that are not config keys. An explicitly-set flag wins even when its value is empty: the
// user spelled it out, and letting a variable slip back in underneath would make `--endpoint ""`
// mean something other than "no endpoint from the command line". An unset flag carries its zero
// default, which must not shadow the variable, so only cobra's Changed lets a flag speak.
func resolveStartupOverrides(opts Options, changed func(string) bool, getenv func(string) string) startupOverrides {
	var o startupOverrides
	for _, src := range startupOverrideSources {
		if src.fromFlag != nil && src.flagName != "" && changed(src.flagName) {
			src.into(&o, src.fromFlag(opts))
			continue
		}
		if v := getenv(src.envVar); v != "" {
			src.into(&o, v)
		}
	}
	return o
}

// overlay applies the key and hint overrides to a CONFIGURED entry — the no-endpoint-override
// case, where the run still starts on a listed server but sends a one-off key, or asks that
// server for a different model than its own `model:` hint names. An override that was not given
// leaves the entry's own value standing.
func (o startupOverrides) overlay(entry ServerEntry) ServerEntry {
	if o.apiKey != "" {
		entry.APIKey = o.apiKey
	}
	if o.model != "" {
		entry.Model = o.model
	}
	return entry
}

// resolveStartupEntry answers which server this session is built from, overrides first (ADR 0036
// decision 6).
//
// A raw endpoint override constructs an EPHEMERAL, unnamed entry for this run alone. It wins over
// any `server:` / `--server` name, because pointing apogee at a URL is the most explicit thing a
// user can say about where this run talks; it carries the key and hint overrides as its own
// fields; and it rescues a startup the list alone could not answer, so `APOGEE_ENDPOINT=… apogee`
// works against a config that lists nothing at all. It is unnamed because there is nothing to
// name it — the footer falls back to the endpoint's host (hostFromEndpoint) — and namelessness is
// exactly what keeps it out of the file: nothing persists an entry that has no name to persist.
//
// With no endpoint override the list is the single definition, and the key and hint overrides
// overlay the selected entry's own two optional fields.
func resolveStartupEntry(o startupOverrides, name string, servers []ServerEntry, configPath string,
	serverFlag bool) (ServerEntry, error) {
	if o.endpoint != "" {
		return ServerEntry{Endpoint: o.endpoint, APIKey: o.apiKey, Model: o.model, Ephemeral: true}, nil
	}
	entry, err := selectStartupServer(name, servers, configPath, serverFlag)
	if err != nil {
		return ServerEntry{}, err
	}
	return o.overlay(entry), nil
}

// selectStartupServer resolves the server a session starts on: the `servers:` entry named by the
// post-precedence `server:` value (`--server` > `APOGEE_SERVER` > `server:`). The entry IS the
// answer — its endpoint, key and model hint are what the session is built from, and its name is
// the alias the footer calls it — which is what makes the list the single definition (ADR 0036).
//
// The three ways there is no answer are all refused here, with the config path and a block to
// paste, because a session with no upstream can do nothing at all:
//
//   - the list is empty: nothing is configured yet;
//   - no name is chosen (first boot, or a config that never recorded one);
//   - the chosen name matches no entry — a renamed or deleted server, or a typo.
//
// None of them is reached when a raw endpoint override already answered the question
// (resolveStartupEntry, which calls this only for the no-override case).
//
// ADR 0036 gives the TUI a better answer for all three — it asks, through the `/server` picker, or
// points at `/settings` when nothing is configured — so each refusal is typed with the REASON it
// carries (StartupUndetermined) and the TUI reads that instead of printing it. The message itself
// stays the permanent answer for the non-interactive drivers (headless, probe, bench): they have no
// one to ask.
//
// serverFlag says whether the command printing that message registers `--server`, which is what
// decides the remedy the two name-shaped refusals offer (startupServerRemedy).
func selectStartupServer(name string, servers []ServerEntry, configPath string, serverFlag bool) (ServerEntry, error) {
	chosen := strings.TrimSpace(name)
	switch {
	case len(servers) == 0:
		return ServerEntry{}, &StartupUndetermined{
			Start: domain.PreboundStart{Reason: domain.PreboundNoServers},
			Msg: fmt.Sprintf("apogee: no servers are configured — apogee needs a server to "+
				"talk to.\n\nAdd one to %s and start apogee again:\n\n%s", configPath, exampleServersBlock),
		}
	case chosen == "":
		return ServerEntry{}, &StartupUndetermined{
			Start: domain.PreboundStart{Reason: domain.PreboundFirstBoot},
			Msg: fmt.Sprintf("apogee: no startup server is chosen — %s configures %s but "+
				"records no server:.\n\nName the one to start on (%s):\n\nserver: %s\n",
				configPath, ServerNameList(servers), startupServerRemedy(serverFlag), servers[0].Name),
		}
	}
	for _, s := range servers {
		if s.Name == chosen {
			return s, nil
		}
	}
	return ServerEntry{}, &StartupUndetermined{
		Start: domain.PreboundStart{Reason: domain.PreboundStaleChoice, Name: chosen},
		Msg: fmt.Sprintf("apogee: server: names %q, which no servers: entry in %s carries "+
			"(configured: %s).\n\nFix the name (%s).", chosen, configPath,
			ServerNameList(servers), startupServerRemedy(serverFlag)),
	}
}

// startupServerRemedy is the OTHER way to answer "which server", offered by the two refusals above
// that a name would fix. It follows the flag surface of the command the message is printed by: the
// root command and `apogee headless` register `--server`, and `apogee probe` — the one printer of
// these refusals that does not — would send the user to a parser that rejects it if the message
// named the flag. What every command has is the environment variable, beside the `server:` key the
// message already names.
func startupServerRemedy(serverFlag bool) string {
	if serverFlag {
		return "or pass --server <name>"
	}
	return "or set APOGEE_SERVER=<name>"
}

// StartupUndetermined is selection's refusal: the config, the flags and the environment together
// could not say which server this session starts on. It is an ERROR first — every Driver receives
// it, and one that has nobody to ask prints it and stops, which is the permanent behaviour for
// headless, probe and bench — and a reason second: the TUI recognises the type, takes the reason
// out of it, and starts pre-bound instead (ADR 0036 decisions 3, 4 and 7 — the three reasons it
// carries), because asking through the picker fixes in one keystroke what a refusal would send to
// file surgery.
//
// The message is carried rather than formatted here so each of the three cases keeps the wording
// that names ITS remedy, and so the type has exactly one job: pairing that message with the reason.
type StartupUndetermined struct {
	Start domain.PreboundStart
	Msg   string
}

// Error is the message the non-interactive drivers print — unchanged from the plain errors this
// type replaced, because the refusal a human reads is the same refusal it always was.
func (e *StartupUndetermined) Error() string { return e.Msg }

// exampleServersBlock is the smallest config that starts a session, shown by the refusals above.
// It is spelled here rather than in each message so the shape a user is told to write is one
// string, and the same one the seeded template teaches.
const exampleServersBlock = "servers:\n" +
	"  - name: my-box\n" +
	"    endpoint: http://127.0.0.1:1111\n" +
	"\nserver: my-box\n"

// hostFromEndpoint extracts the bare host (without scheme or port) from an endpoint URL —
// the fallback alias for a startup entry that carries no name. A URL that does not parse, or
// carries no host, falls back to the raw endpoint so the footer still shows something
// identifiable. An empty endpoint stays empty.
func hostFromEndpoint(endpoint string) string {
	if endpoint == "" {
		return ""
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Hostname() == "" {
		return endpoint
	}
	return u.Hostname()
}

// aliasFromEndpoint is that fallback made collision-aware, because the label is not only the
// footer's: the ephemeral startup entry is also synthesized into a switch row beside the
// configured `servers:` rows, and a bare host that happens to equal one of their names would make
// two rows answer to one label — both drawn `· current`, and name-keyed lookups resolving whichever
// row comes first. The synthesized one takes a `" (endpoint)"` suffix to say which it is. The
// comparison is the exact one those lookups switch on, so a label that only collides on case is
// left alone — nothing confuses it. One pass, no loop: a configured name that already spells the
// suffixed form is an operator who armed the collision by hand, and is accepted as-is.
func aliasFromEndpoint(endpoint string, servers []ServerEntry) string {
	alias := hostFromEndpoint(endpoint)
	if alias == "" {
		return ""
	}
	for _, s := range servers {
		if s.Name == alias {
			return alias + " (endpoint)"
		}
	}
	return alias
}

// ApogeeHome resolves the absolute apogee home directory: the configDir override when
// set, else ~/.apogee (the single uniform dotdir on every OS — owner decision, not XDG).
// It is shared by resolveRoots (the state roots) and FilePath (where config.yaml
// lives), so both agree on the home.
func ApogeeHome(configDir string) (string, error) {
	home := configDir
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("apogee: resolve home directory: %w", err)
		}
		home = filepath.Join(userHome, ".apogee")
	}
	return filepath.Abs(home)
}

// ServerNameList renders the switchable names for findServer's error (an empty list renders
// "(none)").
func ServerNameList(entries []ServerEntry) string {
	if len(entries) == 0 {
		return "(none)"
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name
	}
	return strings.Join(names, ", ")
}

// resolveConfigDir returns the apogee home honouring --config > APOGEE_CONFIG, falling
// back to the passed value (empty ⇒ the ~/.apogee default, applied downstream by
// ApogeeHome). The config file lives inside the home, so it cannot set it. Shared by the
// first-run seeder and ApplyConfig so both agree on where config lives.
func resolveConfigDir(configDir string, changed func(string) bool, getenv func(string) string) string {
	if !changed("config") {
		if v := getenv(EnvConfig); v != "" {
			return v
		}
	}
	return configDir
}

// FilePath returns the config.yaml path under the resolved apogee home, or "" if
// the home cannot be resolved (no config file then — LoadFileConfig treats "" as absent,
// and resolveRoots surfaces the home-resolution failure later with a clearer message).
func FilePath(configDir string) string {
	home, err := ApogeeHome(configDir)
	if err != nil {
		return ""
	}
	return filepath.Join(home, "config.yaml")
}

// Upstream discovery is deliberately absent from this file. It used to live here as the
// lowest-priority resolution layer (flag > env > file > discover), probing the server before the
// first paint; it now belongs to the heartbeat, which asks the same question once every
// heartbeat.Interval from inside the running session (ADR 0024). A `servers:` entry's `model` hint and `context-window:`
// are what they always were — a pinned model id and a pinned window — but neither is filled in
// from the wire any more: an unset
// model stays empty until the first beat binds one, and an unset window stays 0, which is why
// opts.contextWindow > 0 now means "the user pinned it" and nothing else.

// ----------------------------------------------------------------------------
// System-prompt selection (ADR 0023: after the model is resolved)
// ----------------------------------------------------------------------------

// ResolveSystemPrompt collapses the resolved system-prompt block into the ONE template
// domain.Config.SystemPrompt carries for the model this session is BOUND to. The composition root
// calls it AFTER model resolution, with the model as configured — which on a cold start is no
// model at all, so the global template is selected — and rebindSpecFor re-runs exactly this call
// with the model the first beat observes, so the per-model entry lands the moment a model is
// bound and again on every switch (ADR 0024).
//
// Selection is whole-entry replacement: an entry keyed on model replaces the global prompt
// entirely (a per-model file does not inherit a global text), and every other entry is inert —
// never selected, and its file never read. home is the apogee home (the directory config.yaml
// itself lives in), the base a relative system-prompt-file resolves against: the key lives in a
// global file that travels with that home, so resolving against the workspace would break one
// config across projects. readFile is injected so selection is testable without a filesystem.
//
// Everything that is only checkable for the SELECTED source happens here — the file must read,
// and the template's placeholders must be the known four. Both errors name the config key the
// prompt came from, because the same two spellings appear at every level.
//
// useDefault is the `use-default-prompt` key as resolved (default true), and it is the LAST rung
// of the ladder ADR 0064 §2 states: a matching per-model entry > the top-level text/file > the
// EMBEDDED default when useDefault allows > nothing. It governs only the nothing-configured case —
// a configured prompt at either level has already replaced everything beneath it, so the flag is
// never consulted there. The fallback is whole, like every other rung: the embedded text is never
// appended to or merged into a prompt the user wrote.
//
// The LAYERS run after all of that, and outside it (ADR 0067 §2): they are not a rung, they never
// compete with the one that won, and the selected prompt plus the layers in listed order are
// joined into the one template this returns. Two consequences are binding. Layers configured at
// all mean the embedded default NEVER fires — a run with layers and no prompt sends the layers
// alone, because a layer is an explicit act and firing fifty unasked-for lines behind it is the
// surprise ADR 0067 exists to end. And an empty layer list leaves the resolution byte-identical to
// what the ladder alone produced, so nothing the user did not enable changes anything.
func ResolveSystemPrompt(sp SystemPromptSettings, model, home string, useDefault bool, readFile func(string) ([]byte, error)) (string, error) {
	src := sp.Global
	modelKey := "" // non-empty ⇒ the selected prompt came from a system-prompt-models entry
	if m, ok := sp.Models[model]; ok {
		src, modelKey = m, model
	}

	template := src.Text
	if src.File != "" {
		path, err := ExpandUserPath(src.File)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(home, path)
		}
		data, err := readFile(path)
		if err != nil {
			return "", fmt.Errorf("apogee: read %s %q: %w", systemPromptKey("system-prompt-file", modelKey), path, err)
		}
		template = string(data)
	}
	if err := prompt.Validate(template); err != nil {
		field := "system-prompt-text"
		if src.File != "" {
			field = "system-prompt-file"
		}
		return "", fmt.Errorf("apogee: %s: %w", systemPromptKey(field, modelKey), err)
	}
	layers, err := resolveSystemPromptLayers(sp.Layers, home, readFile)
	if err != nil {
		return "", err
	}
	// Nothing configured anywhere: the embedded default (ADR 0064 §1) rather than the promptless
	// run that used to be here, unless `use-default-prompt: false` asked for exactly that. The
	// default is validated by its own test rather than here — it ships with the binary, so a bad
	// placeholder in it is a build-time defect, not a user's config error to be named.
	//
	// Layers count as configuration for this question and for no other (ADR 0067 §3): with layers
	// present the ladder has nothing left to fall back to, so the default stays where it belongs —
	// behind a config that says nothing at all.
	if template == "" && len(sp.Layers) == 0 && useDefault {
		template = DefaultSystemPrompt()
	}
	if len(layers) == 0 {
		return template, nil
	}
	// The selected prompt leads only if there is one: layers alone are sent alone, not behind the
	// blank line an empty template would otherwise leave in front of them.
	parts := layers
	if template != "" {
		parts = append([]string{template}, layers...)
	}
	return strings.Join(parts, systemPromptPartSeparator), nil
}

// systemPromptPartSeparator joins the selected prompt to the layers behind it and the layers to
// each other: the blank line ADR 0067 §4 fixes, which a reader of the rendered prompt sees as a
// paragraph break and which is what the engine already puts between the standing sources it
// composes.
const systemPromptPartSeparator = "\n\n"

// resolveSystemPromptLayers renders the `system-prompt-layers:` entries into the parts appended to
// whatever the ladder selected, in the order the file lists them (ADR 0067 §4 — no sorting, no
// deduplication, no trimming; a layer that repeats the prompt's own sentence sends it twice).
//
// A layer's file is read on EVERY run that resolves the prompt, unlike a non-matching
// system-prompt-models entry: a layer is unconditional by construction, so the travelling-config
// argument that makes an unselected entry inert does not reach it (ADR 0067 §5). Paths resolve the
// way system-prompt-file does — a leading `~` expands, a relative path joins the apogee home — and
// every layer is a template in the same closed placeholder language. Both failures name the layer
// by INDEX, because the list has no keys to quote and the index is what a reader counts down the
// file to find.
func resolveSystemPromptLayers(layers []SystemPromptLayer, home string, readFile func(string) ([]byte, error)) ([]string, error) {
	if len(layers) == 0 {
		return nil, nil
	}
	parts := make([]string, 0, len(layers))
	for i, layer := range layers {
		template := layer.Text
		if layer.File != "" {
			path, err := ExpandUserPath(layer.File)
			if err != nil {
				return nil, err
			}
			if !filepath.IsAbs(path) {
				path = filepath.Join(home, path)
			}
			data, err := readFile(path)
			if err != nil {
				return nil, fmt.Errorf("apogee: read system-prompt-layers[%d] %q: %w", i, path, err)
			}
			template = string(data)
		}
		if err := prompt.Validate(template); err != nil {
			return nil, fmt.Errorf("apogee: system-prompt-layers[%d]: %w", i, err)
		}
		parts = append(parts, template)
	}
	return parts, nil
}

// systemPromptKey names a system-prompt key for an error message, qualified by the model when the
// value came from a system-prompt-models entry — so the message points at the line to edit rather
// than at one of the several places the same key spelling appears.
func systemPromptKey(field, model string) string {
	if model == "" {
		return field
	}
	return fmt.Sprintf("system-prompt-models[%q].%s", model, field)
}

// ExpandUserPath expands a leading `~` (alone, or as `~/…`) to the user's home directory, so a
// config may name a file the way the user would type it in a shell. Any other path is returned
// unchanged — including one whose `~` is not leading, which is a legal filename character.
func ExpandUserPath(p string) (string, error) {
	if p != "~" && !strings.HasPrefix(p, "~/") {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("apogee: resolve home directory for %q: %w", p, err)
	}
	if p == "~" {
		return home, nil
	}
	return filepath.Join(home, p[len("~/"):]), nil
}
