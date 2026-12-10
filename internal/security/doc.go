// Package security holds Apogee's human-in-the-loop safety guardrails — the layer
// that runs in EVERY mode, distinct from Auto-mode Confinement (the OS-level
// Confiner in package platform). These are footgun-guards and trustworthy-trail
// machinery, NOT a security boundary: the boundary is the Confiner; this layer
// catches a small model's obvious catastrophic mistakes and bounds its blast radius
// (ADR 0012, D6).
//
// The guards, all reusable and tighten-only:
//
//   - Path-safety (ResolveInRoot / EvalRealPath, ErrPathEscape): the consolidated,
//     symlink- and junction-aware, traversal-rejecting workspace boundary the file tools call —
//     one guard instead of a copy per tool. The actual read/write the write tools then
//     perform goes through the TOCTOU-safe SafeReadFile (safeio.go) / Fence.WriteFile
//     (fence.go), which operate via an os.Root pinned at the workspace root so the validated
//     path IS the path written — an escaping-symlink component (incl. one swapped in concurrently
//     by a confined subprocess) is refused, not followed (closes the H1 symlink-swap race).
//     A bounded read goes through SafeOpen, which returns the pinned handle itself: the
//     caller fstats and limit-reads the very descriptor it opened, so the size bound
//     shares the guarantee (see the SCOPE note in safeio.go). SafeOpen hands back only a
//     regular file or a directory — a pipe, socket or device is refused (ErrNotRegular)
//     from a non-blocking open, so a planted FIFO cannot wedge the reading tool.
//     A symlink that stays INSIDE the root is a separate question, because the fence has
//     no reason to refuse it and following it still moves the operation off the path the
//     operator approved: writes REFUSE a parent chain that crosses one (ErrSymlinkedParent
//     — the write reaches its target through real directories or touches nothing), while
//     reads FOLLOW it and the reading tool discloses where the name resolved. Neither half
//     is a boundary: a component swapped after the check can still redirect within the
//     root, which is the Confiner's business, not this layer's.
//     The fence makes exactly ONE exception, and only when the operator made it: a write
//     the ladder GATED and the human approved carries a permitted target — the resolved path
//     the approval pane disclosed — and lands there, one path wide, re-resolved at write time
//     (the Permit of a security.Fence — fence.go, writepermit.go, ADR 0049). Without a permit
//     nothing about the fence changes. Since 2026-09-22 the Fence is the ONLY spelling of that
//     pair: the free wrappers that took root and permit apart as strings are gone, and an undo
//     record (undo.Mutation) carries the Fence its write ran under, so a revert can claim no
//     wider bound than the write had.
//   - URL-safety (URLGuard): scheme/host allow-deny for the network tools
//     (web-fetch / http-request, P3.11), deny-first precedence.
//   - The dangerous-action guard (DangerousActionGuard): the default-on footgun
//     floor, two tiers (hard-refuse / force-approval), narrow precision-over-recall
//     literal/regex matching, with config-merge semantics (global may add OR remove,
//     project may only add — MergeDangerousRules, the ADR 0012 merge seam the
//     `dangerous-rules:` key feeds). It matches a call's ACTION text —
//     the tool, its target paths, its command lines and code — and never the payload a
//     write carries, so a document that merely quotes a guarded path is not an action.
//     That payload exemption is the calling tool's OWN declaration (domain.ArgRolePayload —
//     write_file's content, grep's pattern, http_request's body), never a key's name, and it
//     drops a declared top-level argument's whole value only: a nil tool, an MCP tool (which
//     declares no roles) and every undeclared key are inspected in full, nested values
//     included, so no tool can rename an action into a payload-shaped key to slip past the
//     floor. Three more tool-declared argument classes narrow it further, each with its own
//     reach. A declared delegation prompt (domain.ArgRolePrompt —
//     sub_agent's task and name) is out of EVERY rule's sight: prose handed to another
//     agent describes an action instead of performing one, and the delegated agent's own
//     calls are each inspected one level down at the action site, so the exemption moves
//     the coverage rather than losing it. A declared read-source argument
//     (domain.ArgRoleReadSource — copy_file's source) is out of the WRITE-shaped rules'
//     sight only (Rule.WritesOnly), which a read-only tool skips outright, so listing or
//     materializing the home skill library under ~/.apogee is not judged a "write". A
//     declared shell command line (domain.ArgRoleShellCommand — terminal's and console_open's
//     command) is read for what it WRITES by the one write-shaped rule that opted in
//     (Rule.ShellWriteView — write-git-control-plane; shellwrites.go), so `cat .git/config`
//     is the read it is while `echo x > .git/config` still refuses. The Project config's
//     refusal (ProjectConfigRule — `write-project-config`, ADR 0096 §5), which the engine builds
//     from the Project root beside the configured set, reads the project-config write view
//     instead (Rule.ProjectConfigView): git commands, git_commit's staged files and a cp's
//     sources are reads there. Tools that declare nothing stay fully inspected. The two
//     recursive-delete rules alone read the segmented view (Rule.SegmentedView): the full text
//     with a ` ; ` at each line break and between two arguments, so their scan over an `rm`'s
//     operands stops where the command does.
//   - The circuit-breaker (CircuitBreaker): halts a runaway loop of back-to-back identical
//     failing calls, surfacing an ErrorEvent rather than spinning.
//   - The audit decision (AuditDecision): how a call was gated. The executor emits it on
//     a domain.AuditEvent, and the event stream is the call / decision trail.
//
// Guards bundles the executor-facing always-on set (dangerous-action + breaker) the tool
// executor threads around every call so all tools — and a sub-agent (D2) — inherit them. The package imports internal/domain, internal/realpath (a leaf
// that imports nothing internal; the one resolver EvalRealPath delegates to), internal/gitconfigkeys
// (a leaf too; the git config-key catalogue shellwrites.go compiles), the standard library and
// exactly one third-party module — golang.org/x/net/idna, the IDNA mapping urlsafety.go's
// NormalizeURL applies so the guard's verdict names the host net/http will actually
// dial. ADR 0010's direction rule is untouched: this package is imported BY
// internal/tools and internal/agent, never the other way, so there is no cycle.
//
// # The files, one line each
//
// The executor bundle. guard.go is Guards itself — the always-on set the tool executor threads
// around every call (PreExecute, RecordExecution) and the AuditDecision vocabulary its verdicts
// carry — plus ForSubAgent, the split that hands a sub-agent its own breaker while keeping the
// dangerous-action floor shared and read-only, which is the floor it must not be able to
// re-derive (ADR 0013).
//
// The dangerous-action guard, in two files so the ruleset reads as a list rather than as
// machinery. dangerous.go is the mechanism: the two Tiers, the Rule and Decision types (including
// the WritesOnly class that keeps a write-shaped rule off declared reads), Inspect,
// and the inspectable-text derivation that reads a call's ACTION — tool name, target paths,
// command lines, code — while skipping the top-level payload keys the calling tool declares
// (domain.ArgRolePayload) and, for every rule,
// the prompt keys a dispatch merely forwards (domain.ArgRolePrompt), so neither a document that
// quotes a guarded path nor a delegated task that names one is an action. rules.go is the
// content: DefaultDangerousRules, the narrow precision-over-recall built-in floor with a comment
// per rule saying where its boundary is, ProjectConfigRule, the Project config's Tier-1 refusal
// built from the Project root, and MergeDangerousRules, which encodes who may loosen it
// (global may add or remove, project may only add — ADR 0012) — the merge seam that ADR fixes,
// fed by the `dangerous-rules:` key (ADR 0096 §6), and RulesFromDomain / DomainRules, the
// conversions between Rule and the engine's domain.DangerousRule that domain.Config carries the
// merged set in. shellwrites.go is the shell
// write view those two lean on: writeTargetsOf, the verb-aware reading of a command line that
// keeps its redirect targets, the operands of mutating or unknown leaders and the files an output
// option or verb writes (`--output=file`, `uniq in out`, `sed 'w file'`) and drops what a
// read leader names, for the rule that opted in (Rule.ShellWriteView) on a tool that declared
// its command-line argument (domain.ArgRoleShellCommand) — plus projectConfigTargetsOf, the same
// reading with git commands and a cp's sources as reads, for Rule.ProjectConfigView. The git
// config keys whose `git config` write it names .git/config for (GitCommandConfigName) are not
// spelled here: the pattern is compiled from internal/gitconfigkeys, the one catalogue
// internal/gitexec's repo-local probe reads too. Its
// tokenizer's heredoc reading is exported as WithoutHeredocBodies, the line with every heredoc
// body removed, for the terminal / console_open pre-flight to parse.
// allowmatch.go reads the same lines for the opposite question — may a persisted yes answer
// this call? MatchAllowRules decides whether every simple command of a `terminal` line is covered
// by a word-prefix Allow rule (ADR 0096 §2). A line must first pass an allowlist of constructs
// the view reads exactly as sh and bash do (scanMatchableShellLine: plain words, quoted literals,
// bare `$NAME`, `;` `&&` `||` `|`, no word empty once unquoted, and the tokenizer reading the very
// same words) — anything else asks — and then asks on a wrapper, reserved
// word, shell builtin outside a short safe list (allowAskBuiltins spares `cd`, `.`, `source`, `echo`,
// `pwd`, `true`, `false`) or `NAME=value` prefix and on any `cd` but a plain relative one in the line's leading run
// of `cd`s, joined by `&&`, that lands in an existing workspace directory once symlinks are
// resolved (allowedCdDestination);
// SuggestAllowRules proposes the rules the approval pane prefills. Both are pure.
// gitverbs.go reads the same lines for a third question — does this line reach a git remote?
// RunsGitNetworkVerb reports whether any simple command runs push, fetch, pull, clone,
// ls-remote, `remote update` or `submodule update`, past wrappers, assignments and git's
// global options (found through gitGlobalOptions, the subcommand split gitTargets uses too).
// RunsGit, the escalation trust guard's trigger (ADR 0113 decision 8, adr-0113-amend-1210), asks
// only whether any simple command runs git at all, an alias included.
// RunsGitElsewhere answers a fourth for the escalation trust guard (ADR 0113 decision 8): does
// any git command of the line run against another directory or repository than the line's
// start — a `cd`, `pushd`, a GIT_DIR-style assignment, `env -C`, `git -C`, `--git-dir`,
// `--work-tree`, `--bare`? Pure as well.
// cmdline_git.go asks the guard's two questions of a line a non-POSIX terminal hands Windows cmd:
// CmdLineRunsGit unites RunsGit and RunsGitElsewhere with a cmd reading — carets and quotes
// dropped, `git.exe` by any path, and cmd's own moves (`cd`, `chdir`, a drive word, `start /D`,
// and a command hidden by a variable expansion before git: a `%…%` or `!…!` word in command
// position or in an `if` command, followed by a git segment, unless the word names git itself).
//
// secrets.go is the one rule whose evidence is not in the call at all but in what git has staged:
// SecretFindings, the pure scan of a shadow-index staged diff (added lines only, attributed to
// their `+++ b/` file) and of the staged paths (basename globs, `.pub` and the env templates
// exempt) for secret material — private-key blocks, AWS / GitHub / Slack tokens, JWTs, key and
// env file names — plus SecretsHint, the pinned Fix-row wording, and SecretsRuleID, the
// commit-secrets rule dispatch raises to TierForceApproval on a git_commit that would carry
// any of it (ADR 0080). Pure by contract: dispatch precomputes the diff and the paths (D6).
//
// The runaway halt. circuitbreaker.go trips a (tool, arguments) signature after
// DefaultCircuitBreakerThreshold back-to-back identical FAILING calls; any executed call of
// another signature, success or failure, zeroes the streak and re-arms the tripped call, and a
// refusal is never recorded, so it changes nothing.
//
// The filesystem boundary, split check-from-use because the gap between them is the race.
// pathsafety.go is the CHECK — ResolveInRoot (symlink- and junction-aware, traversal-rejecting,
// validating a not-yet-existing write target against its nearest existing ancestor), ErrPathEscape,
// ErrRootInaccessible (the root itself deleted, renamed or not a directory — deliberately not an
// escape, so the caller blames the root and not the argument), and the EvalRealPath /
// WorkspaceRelative helpers every surface that prints a path goes through.
// The resolution itself is not this package's: EvalRealPath is internal/realpath's ResolveLenient
// under the name the callers know, the one resolver every real-path question goes to.
// fence.go is the USE on the write side — security.Fence, the workspace Root and the typed
// approved-escape Permit (domain.WriteEscapePermit) as one value, with the mutating verbs
// WriteFile, Remove, CopyFile, CopyFileFrom and Rename as its methods, each performed through an
// os.Root pinned at the root it is fenced by so the validated path IS the path touched (H1), with
// the same-directory staging file and rename that makes a write atomic at the target name.
// Fence.Governs is the ADR 0049 question asked once — does this argument re-resolve to exactly
// the permitted target? — and every verb routes through it; Rename alone consults no permit,
// because one rename through one root cannot span the fence. All but one verb pin every end at
// the SAME (workspace) root; CopyFileFrom is the exception that pins a root at each end, because
// a copy's source is a read and may come from a read-only root the destination fence knows
// nothing about — its write half is bounded by the destination root exactly as the others are.
// safeio.go is the USE on the read side and the shared machinery — SafeReadFile, its bounded
// SafeReadFileCapped and SafeOpen, the read primitives, which take no permit and are not Fence verbs (ADR 0049 D2); the staging
// and copy helpers the verbs are built from live here too. It also carries the in-root symlink
// policy the fence does not decide: ErrSymlinkedParent and
// refuseSymlinkedParents, the write-side refusal of a parent chain that crosses a link, applied
// to every chain a verb MUTATES (WriteFile's target, Rename's two ends, Remove's target and
// CopyFileFrom's destination) and to no chain it merely reads. SafeOpen
// returns only a regular file or a directory (ErrNotRegular for a pipe, socket or device) and
// opens non-blocking so a planted FIFO cannot wedge it: safeio_open_unix.go is that flag,
// syscall.O_NONBLOCK, for every non-Windows target; safeio_open_windows.go is its zero on
// Windows, which has no such flag and no pipe inside a workspace tree.
// rootfs.go is the read side's fs.FS form — RootFS, a folder served through an os.Root so a
// symlink resolving outside it (and any absolute symlink) is refused while a relative in-root one
// is followed, for readers handed an fs.FS (a skill folder, a workflow workspace). Each call opens
// its own root and closes it before returning, so no handle on the folder outlives the call (a
// held one stops Windows removing, renaming or moving it), and a folder that will not open fails
// every call with that open error.
// writepermit.go is the fence's one exception and the whole of it: the approved escape target
// (ADR 0049). openMutationRoot — the single place every Fence verb decides which root bounds
// it — plus the re-resolution that reproduces dispatch's classification rather than trusting
// it, the deepest-existing-ancestor anchor the approved write is pinned to, and the
// symlinked-target refusal. The permit question (Fence.Governs) is asked FIRST and on the
// RESOLVED path, so an argument that re-resolves to exactly the permitted target answers with
// that target's own ancestor even when it is spelled inside the workspace — the disclosed
// workspace-internal symlink pointing out. Every OTHER call takes the lexical branch unchanged:
// today's workspace root, byte-for-byte, for a path spelled inside it, and a refusal for one
// that is not.
// execsafety.go measures that same boundary in the other direction: RefuseExecFromWritablePath
// keeps an argv[0] that resolves inside the writable box from ever being executed, so bytes a
// confined call was allowed to WRITE cannot become the program a later unconfined call RUNS.
// ResolveProgram beside it is that fence's complete form — resolve on PATH, refuse a relative
// answer, then apply the refusal — and the ONLY exec entry, not merely the newest one: every site
// resolves through it — the shells, the Reaction door tools.RunHookSubprocess, MCP stdio, the
// settings editor, git, python_exec, run_tests, diagnostics, rung 1's OS opener, the MCP
// OAuth login's browser opener,
// the keystore's store probe, internal/config's api-key command — so no site can
// acquire a program without also acquiring the judgement on it. Exactly three exceptions are
// declared: internal/platform/confinetest, a test-support package; the injected look defaults
// callers hand to ResolveProgram itself; and internal/platform's namespace backend, which takes
// bwrap only from a fixed list of absolute system paths (/usr/bin, /bin, /usr/local/bin,
// /run/current-system/sw/bin) and never from PATH, so there is no PATH answer for the fence to
// judge — a bwrap found only on PATH is named in the backend's reason and never run.
//
// The network boundary, likewise in two layers. urlsafety.go is URLGuard, judged on the URL as
// WRITTEN: scheme and host allow-deny with deny-first precedence, plus NormalizeURL and its
// IDNA / non-ASCII handling, and the NewURLGuard / NormalizeHostPattern pair that turns a host's
// configured `url-safety:` lists into that guard — the one seam both composition roots build it
// through, and the reason a config entry matches the host the transport actually dials.
// ssrf.go is the floor beneath it, judged on the RESOLVED IP instead —
// the denied v4 and v6 ranges, the NAT64-embedded decode, and the dial-time SafeDialControl /
// PinnedDialControl that re-check the address the connection actually goes to, so a name that
// rebinds between the check and the connect cannot walk past it.
// httpclient.go is the USE over both: GuardedClient, the one recipe for "a client for this vetted
// destination" — egress-proxy resolution, the dial-time control a DialPolicy picks (the blanket
// floor or the destination's own pin, the proxy pinned either way), the fixed transport and the
// never-follow redirect policy — with its typed ErrProxyUnusable / PinError refusals. The
// pre-flight stays with each adapter. urlscrub.go guards the same boundary from the failure side:
// SafeHost names a request by its bare host, ScrubURLError renders a transport error with the
// request URL stripped out, and RedactSubstring removes a string in both its raw and its
// %q-escaped spelling — so a config'd API key in a URL's query never reaches a model-facing
// message; OriginRedactor, mcp's, cuts a configured endpoint to its bare scheme://host[:port]
// wherever error text quotes it, so a token in its userinfo, path or query stays out too.
//
// And doc.go this map.
package security
