// Package tools holds the built-in Tool implementations that sit behind the public
// domain.Tool interface — an open extension point (ADR 0002). Tools are stateless
// across Turns: their only durable side effect is filesystem writes, and nothing
// live is held across the quiescent boundary (ADR 0008).
//
// Phase 1 (P1.4) lands the minimal local set — read_file, write_file, list_dir, and
// a pure-Go grep (no external programs, §3a) — each scoped to a sandbox root at
// construction (tools.NewReadFile(root), …) so no TOOL depends on domain.Config — only the
// composer HostToolsOf reads it, once, into HostTools — and a test can point any tool at a
// t.TempDir(). Every path argument is
// resolved through path-safety, which rejects traversal escapes outside the root.
//
// A tool reports an expected failure (bad arguments, missing file, path escape) as a
// ToolResult with IsError set, so the model sees and can react to it; the Go error
// return is reserved for ctx cancellation. NewDefaultRegistry assembles the built-ins
// into a domain.ToolRegistry — the seam the loop's dispatch (P1.2) wires.
//
// A successful result has TWO halves, and they are for different readers. Content is the
// prose half, written for the MODEL, and its wording is free to change. A domain.ToolSummary
// attached beside it (okSummary, tools.go) is the structured half, written for a HOST — the
// TUI's tool card today, a headless or bench renderer later — carrying as data the facts the
// tool already computed for its own header. Exactly NINETEEN built-ins attach one: read_file
// and git_show (ReadSpan), list_dir (ListedEntries), grep (MatchedLines),
// view_diff (DiffStat), web_search (SearchHits), git_status (ChangedFiles, the three section
// counts its report states), web_fetch and http_request (FetchedBody, the status line and
// whether the body hit the response cap), and the four writing tools
// write_file, single_find_and_replace, multi_find_and_replace and edit_existing_file
// (EditRegions, the changed regions of the write they just applied), and the two one-shot
// execution tools terminal and python_exec (ProcessEnding, how the run ended: the code its exit
// marker states, and whether apogee killed it at its time limit or at the denial watch), and the
// four Console tools console_open, console_send, console_read and console_close (ProcessEnding
// again, the state their tail's closing line states: running, exited with its code, or killed,
// and whether the denial watch stopped it; a refusal that reached no Console carries none) — the
// ones whose outcome a host would otherwise have to re-derive from the sentence (a fetch's
// truncation is otherwise only the content's closing marker line, a run's code only its
// `[exit code N]` line, a console's state only its `exited with code N` / `killed` line). The rest
// deliberately do not, and that is not an omission to fill in later: quoting a fixed one-line
// sentence (ask_user, present_document) or compressing
// free-form output to a first line plus a count (the other git tools,
// diagnostics) is RENDERING, not scavenging — there is no re-derived fact there for a type to
// fix. sub_agent is the one summary attached outside this package: its tool here is only the
// recursion point's placeholder, and the engine that runs the delegation attaches its
// DelegationOutcome (internal/agent, childEnding.summary). A summary is optional by construction, so ADR 0002's open extension point is
// untouched (a tool that emits none renders from its prose exactly as before); it is never
// persisted and never sent to the model; and an error result carries one only from terminal and
// python_exec (errSummary, tools.go), whose failed run's ending is the very fact a host reads,
// and from a sub_agent delegation that faulted or never started (internal/agent, childEnding),
// whose DelegationOutcome is likewise that fact — a fault's steered count, or why it never ran.
//
// Phase 3 (P3.7) adds the file-editing family: single/multi find-replace, a patch-aware
// edit_existing_file, and a pure-Go view_diff. It also added a read-and-locate open_file,
// merged into read_file on 2026-08-11 — read_file's optional locate parameter carries that
// half now, so the roster asks one tool to read a file instead of two. The write
// tools among them carry the unexported workspaceScopedWriter marker so the dispatch
// disposition path-bounds rather than confines them (ADR 0012 D1).
//
// Phase 3 (P3.8) adds the execution tools (terminal, python-exec) and (P3.9) the git
// tools (git_branch, git_commit, git_diff_range) — SubprocessTools that shell out to a
// detected program (the system shell/interpreter, the system git) and degrade gracefully
// when it is absent (§3a). The disposition confines the write-capable ones in Auto (or
// gates them when fs-confinement is unavailable); git_diff_range carries the
// readOnlySubprocess marker (readonly_subprocess.go), so it is classified RO-subproc and runs
// freely in every mode, Plan included.
//
// Phase 3 (P3.10) adds the diagnostics tool — a read-only SubprocessTool that checks Go
// in-process (internal/syntaxcheck for syntax, always available) plus an optional go vet, and
// degrades gracefully to a clear "no diagnostics available" for languages with no
// provider (§3a).
//
// Phase 3 (P3.11) adds the network and host tools: web_fetch (GET), http_request (general
// request), and web_search (DuckDuckGo by default; a config'd custom endpoint, or "off" to
// disable) — in-process net/http
// ExternalEffectTools of kind network (the disposition auto-runs them in Auto, url-filtered,
// and routes them through ExternalEffects for the bench). They are url-filtered BECAUSE they
// route through one funnel (network.go's networkTool.do, the single path from a tool to the
// network), which applies the host's security.URLGuard — whose default-on, resolved-IP SSRF
// floor blocks loopback / private / metadata addresses pre-flight AND at dial time, closing
// DNS-rebinding — and renders every failure message host-scoped. Embedding the funnel is the
// only way to obtain the unexported url-filter marker, and the disposition keys on that marker
// rather than on the declared effect kind: a network tool without it gates in Auto instead of
// running unattended (ADR 0012 Amendment 2026-07-25). ask_user routes a
// free-text question to the host's Asker delegate (the public analogue of Approver); it is
// ReadOnly (runs in Plan, mode-independent) and is registered only when an Asker is supplied
// (NewDefaultRegistryWithHost threads the URLGuard, search endpoint, and Asker from Config).
// The MCP tools land in P3.15.
//
// find_files (2026-08-10) is the NAME half of discovery, beside grep's content half: a
// read-only walk returning workspace-relative paths whose BASE NAME matches a comma-separated
// glob list — grep's own include syntax, parsed by grep's own parser, so the two tools cannot
// drift on what a glob means or on a malformed one matching nothing. It is always recursive
// (a capability a model must not have to find in a parameter — list_dir's recursive flag was
// missed by two independent polls, which is why this is a named tool and list_dir is
// untouched), skips grepExcludeDirs, and paginates like grep. It attaches no ToolSummary: what
// it reports IS the list of names, and its header states the count in prose.
//
// git_status (2026-08-10) joins the P3.9 git family as its fourth member: a read-only report
// of the current branch, the ahead/behind divergence from its upstream when one exists, and
// the staged / unstaged / untracked path lists. It reads git's porcelain v2 format with -z, so
// a path with a space, a quote, or a newline arrives verbatim rather than C-quoted (the parse
// itself lives in internal/gitstatus, a pure parser other git readers share), and it
// caps EACH list (maxGitStatusPaths) while stating the full count in the section header — a
// tree mid-refactor must not flood a small model's context. It passes --ignore-submodules=dirty
// because git's default of none makes git status run `git status --porcelain=2` inside every
// submodule, whose own config (.git/modules/<name>/config) repoLocalCommandConfig never scans —
// dirty drops that child spawn while still reporting a submodule whose recorded commit moved.
// Like git_diff_range it declares ReadOnly() and still carries the subprocess marker for the
// execution mechanics, while the readOnlySubprocess marker is what classifies the call:
// RO-subproc, which the ladder gives the read-only row in every mode.
//
// git_log (2026-08-10) is the family's fifth member and the history half of git_status's
// working-tree half: one line per commit — short hash, iso-strict date, subject — for an
// optional ref (default HEAD) and an optional max_count (default 20, ceiling 100, because a
// full log is exactly the kind of output that buries a small model). Its ref takes the same
// two-part guard as git_diff_range's (the conservative character class plus an explicit
// leading-"-" rejection), and its argv ends in "--" for the reason buildBranchArgs does:
// `git log <name>` on a name that is a tracked PATH rather than a ref is a pathspec log, which
// answers a different question with exit 0 — a wrong history reported as success. Like
// git_diff_range and git_status it declares ReadOnly() and carries the readOnlySubprocess marker
// that classifies it RO-subproc, the class the ladder runs on the read-only row in every mode.
// Since 2026-09-15 it takes an optional path, placed after that "--" so git reads it as a
// pathspec and nothing else, and git_branch's list marks every remote-tracking ref " (remote)"
// from the one branch process it already ran.
//
// git_show (2026-09-15) is the family's sixth member and the read the working tree cannot
// answer: one file as it was at a revision (`git show <ref>:./<path>` — the committed version,
// an older one, or a file a later commit deleted). Its ref takes git_log's two-part guard, its
// path the workspace fence (security.ResolveInRoot) before it is handed to git workspace-relative, and
// what it renders is read_file's own shape through renderFile — the header, the range
// arguments, locate, and the open-ended 400-line cap — so a model that knows read_file knows
// git_show. It declares ReadOnly() and carries the readOnlySubprocess marker like the other
// three reads; --no-textconv is the hardening that matters here, since git would otherwise run
// the repository's textconv driver on a blob named by path.
//
// copy_file and move_file (2026-08-10) are the P3.7 family's move-bytes-that-already-exist half:
// two write tools taking a source and a destination instead of a path and a payload. Both refuse
// an occupied destination unless the call passes overwrite (a silent clobber is the one mistake a
// model cannot take back — the undo journal below is the HUMAN's lever, never the model's, and it
// still cannot tell an intended clobber from an accident), move_file refuses a directory at either
// end (a directory rename would run unjournalled) while copy_file (2026-09-15) copies a directory
// SOURCE recursively — the tree enumerated through its own fence, every destination journalled as
// one undo step, each file copied by the single-file primitive — and both go through the
// security.Fence's os.Root-pinned verbs — Fence.CopyFileFrom for the copy, Fence.Rename plus
// Fence.CopyFile and Fence.Remove for the move — so the fence is decided at OPERATION time at
// BOTH ends, never on a re-walked path string.
// The two ends need not share a root: copy_file (2026-08-12) resolves its SOURCE over the READ
// scope, so an ABSOLUTE path the workspace refuses may still match a configured read-only root (the
// skills library) and be read through an os.Root pinned at THAT root, while its DESTINATION stays
// pinned to the workspace — the only end either tool writes. move_file keeps BOTH ends
// workspace-fenced: a move removes its source, which is a write, and extra roots are read-only.
// A copy lands with the source's mode (a 0755
// script copied 0644 is a broken copy) and is atomic at the destination name, like every other
// write here; a move renames, falling back to copy-then-remove for a filesystem that cannot
// rename across the two paths. They carry the workspaceScopedWriter marker, and it resolves their
// DESTINATION — where the write lands — because the source is fenced by the operation itself
// (destinationArgWriteTarget, workspace_scoped.go). Neither reaches writeTarget.write — a copy and a
// move never hold in memory the bytes they land — so both take their undo pre-images through that
// funnel's SIBLING, the value's journaled method — a single-file copy on the destination's own,
// the directory copy and the move on its multi-path form, journaledTargets over the values they
// resolve (writeTarget.mutation; write_target.go — ADR 0051) — which captures every path a
// mutation touches before its body runs and commits exactly the ones the body reports as landed. The two are the whole of this package's
// undo capture, which TestUndoCaptureHasExactlyTwoCallers keeps true. copy_file hands the funnel its DESTINATION
// alone, since a copy's source is a read; move_file hands it BOTH ends as two records — the
// source post-absent, the destination holding the moved bytes — identically on the rename fast
// path and the copy-then-remove fallback. Each half is committed only once the body reports THAT
// half landed, which is what lets a split move (the copy landing, the removal refused) record the
// destination and nothing else.
//
// delete_file (2026-08-10) closes that family with its remove-bytes half: one path, files only (a
// directory is a different blast radius), removed through Fence.Remove's pinned os.Root so the fence
// is decided at REMOVE time. It names a single file, so its marker resolves `path` like every other
// single-file writer. Its dangerous-action classification is the one ADR 0012's ruleset already
// assigns and needs no new rule: that ruleset is precision-over-recall — almost-never-legitimate AND
// catastrophic — and deleting one workspace file is an ordinary refactoring step, the near-miss the
// shipped rules deliberately do not fire on. The wiring that matters is structural and already
// there: `path` is not a payloadKey, so the credential/persistence rules inspect a delete_file
// target and hard-refuse it in every mode, ahead of the ladder. It journals the bytes it is about
// to unlink, with the mode the file carried, because that copy is the only one left the moment
// Fence.Remove returns — the model-facing description still says there is no undo, and from the
// MODEL's side that stays true: `/undo` is a human command and no tool exposes it (ADR 0051).
//
// run_tests (2026-08-10) asks diagnostics' question of the whole project instead of one file:
// it DETECTS the runner from project markers — go.mod ⇒ `go test`, a pytest config ⇒ `pytest`,
// a package.json test script ⇒ `npm test`, in that order, and with no marker up to the root a
// second pass that finds test files in the start directory — JavaScript ⇒ `node --test` on exactly
// those files, Python ⇒ `pytest` on them or, without pytest, `<python> -m unittest discover`
// (2026-12-12) — and returns a CONDENSED verdict, never
// the log: PASS/FAIL, the counts the runner reports (or the failing count derived from the blocks
// recognised), and the first failing tests with their first error lines, the whole result
// hard-capped at 8 KiB with a closing note naming the full output size and the command to re-run
// under terminal. Flooding a small context is the failure it exists to prevent, so the cap binds
// the text that leaves the tool. Detection rather than a model-supplied command is the same
// discovery lesson find_files embodies: a capability found by tool NAME beats one found by
// parameter. It is a write-capable SubprocessTool on terminal's disposition — a suite runs the
// project's own code — over the execHost's run, with a 5-minute ceiling and the inherited
// environment the toolchains need, minus apogee's own credentials.
//
// present_document (ADR 0019) is the Asker pattern applied to showing a finished document:
// the model names a deliverable it has written and the HOST picks the mechanism (the
// presentation ladder — the transcript baseline always, the OS opener on a local desktop, a
// doc-server URL when remote, a configured present.command when the user has opted that rung in
// for model-named documents), so no platform reasoning reaches the model. It is ReadOnly and
// mode-independent through the host's Presenter delegate, registered only when one is
// supplied, and its result names the rung actually reached so the model can relay it
// truthfully; a failed mechanism degrades to the baseline rather than failing the call.
//
// The Console family (ADR 0059) breaks this package's one-process-per-call shape: console_open,
// console_send, console_read and console_close drive ONE interactive program — a REPL, a dev
// server, a shell — across many Turns, through a small integer id the model carries. The process
// itself is live host state on the engine (the console registry, internal/console, held on the
// Agent beside the undo journal), never on a tool instance, because SwapTools rebuilds these four
// mid-session and a rebuilt tool must find the same Consoles; and it is PROCESS-lived, so a
// snapshot, a fork or a resumed session comes back holding no Consoles at all and a stale id is
// simply an unknown one. The family splits across the classification line rather than sitting on
// one side of it: open and send carry the subprocess marker (the shell on the other end executes
// what it is sent, so the call is confined or gated, and the Resolution is taken per send —
// an open Console is never a standing permission), while read and close take the read-only floor
// and run in Plan.
//
// All four ship DEFAULT-OFF (domain.DefaultOffTool) — the first built-ins to do so, and the
// ratification ADR 0057 §6 asked for. They are registered code nobody is offered until a global
// `tools.enabled:` entry or a matching Model profile's roster axis lifts them, so the default
// menu is exactly the menu it was before the family existed while KnownToolNames still spells all
// four: `tools.enabled: [console_open]` is a lift, never a typo.
//
// # The tool files, one line each
//
// Thirty-four files carry the built-ins, grouped by what a call to them can do — which is
// also what the dispatch disposition keys on (ADR 0012). A file holds a tool FAMILY, not
// always a single tool: the two-tool file_ops.go and the six-tool git.go each keep a
// family's shared argument shape and error wording in one place.
//
// Reading and discovery. read_file.go is read_file, the line-spanned read that attaches a
// ReadSpan, bounds an open-ended call to 400 lines / 40 KiB, refuses a bad range or a binary,
// and, when its optional locate term is given, also reports the absolute line numbers where a
// substring sits and windows the content around them. Its PDF text extraction is NOT here: the sniff, the walk, the
// [Page N] markers and the model-facing failure wording live in internal/doctext, which the @file
// resolver reads the same documents through. list_dir.go is list_dir, the
// depth-bounded listing. grep.go is grep — the pure-Go content search plus the include-glob
// parser, match spans and pagination that find_files borrows so the two cannot drift.
// find_files.go is find_files, the NAME half of discovery beside grep's content half.
//
// Writing and editing (the P3.7 family). write_file.go is write_file, the whole-file atomic
// write. file_edit.go is edit_existing_file, the patch-aware hunk apply. find_replace.go
// carries the pair single_find_and_replace and multi_find_and_replace. file_ops.go carries the
// two move-bytes-that-already-exist tools — copy_file and move_file — over internal/security's
// os.Root-pinned primitives, and delete_file.go is that family's remove-bytes half, delete_file
// over the same primitives. diff.go is view_diff, the pure-Go LCS diff
// that reports on that family and is itself read-only.
//
// Execution. terminal.go is terminal, the one-shot shell command through platform.Shell.
// python_exec.go is python_exec, the one-shot interpreter run. run_tests.go is run_tests: the
// runner detection (go.mod / pytest config / package.json, then test files), the failure parsing per runner,
// and the 8 KiB condensed verdict. diagnostics.go is diagnostics — the Go syntax verdict in
// process from internal/syntaxcheck (syntaxcheck.CheckGo, the one syntax engine the syntax
// trailer below also runs; the door renders its own `abs:line:col: msg` line), an optional
// go vet, and the graceful "no provider" for every other language. git.go is the
// whole git family: git_branch, git_commit, git_diff_range, git_status, git_log and git_show, with the
// ref guards they share and gitRead, the one read call the four
// RO-subproc tools spawn through (a gitRef, minted by the guard alone, is the only revision it
// takes). The ENGINE's own read-side git (the tracked-file mutation floor,
// internal/agent/treesnapshot.go) does not come through this package: it asks the same
// gitexec.Host directly, so no bookkeeping git of apogee's spawns outside the funnel either.
// The funnel itself is not here: the exec fence on git, the
// allowlisted environment, the per-invocation hardening and the repo-local command-config
// refusal (which neutralises a repo-local merge driver rather than refusing it) live in
// internal/gitexec, and what git.go holds are the thin wrappers this package's
// tools and tests reach them by.
//
// The Console family (ADR 0059) — a persistent interactive program the model drives across
// Turns, held as live host state on the engine rather than as one process per call.
// console_common.go is the family's shared floor: the id argument, the registry lookup and the
// refusal it renders, the wait-window ceilings, and the collector-and-renderer that turns a
// Console's output into a result. console_open.go is console_open, the Subprocess-marked tool
// that starts the program under a pseudo-terminal, and console_send.go is console_send, which
// types into one — Subprocess-marked too, because the shell on the other end executes what it
// is sent. console_read.go and console_close.go are the family's read-only half: console_read
// reports what a Console has printed since it was last heard from, and console_close stops one
// and hands back the tail nobody read. All four ship DEFAULT-OFF (ADR 0057).
//
// The subprocess plumbing. exec_host.go is execHost, the operating system as ONE value — PATH
// lookup, the subprocess runner, the platform shell rules and the Console opener — that
// builtinTools builds once and hands to the five execution tools, console_send (which types with
// the host's Enter key and reads whether its Console open could confine), the six git tools and
// the two git-staging file operations, with the shell resolution and the PATH-scoped environment as its
// methods; every one-shot launch a tool makes goes through that host's run — the execution
// tools' and diagnostics' go vet directly, the git family's and the staging helper's through
// gitexec, handed the host as execHost.git(). exec_common.go carries the environment scrub and
// the denial labels, plus runSubprocess and RunHookSubprocess — the one exported door onto that
// funnel, which launches through runSubprocess — so a HOOK that must spawn (an engine-origin Go
// Reaction) gets the same exec fence on its argv[0], scrub, teardown, cap and clamp instead of an
// exec.Command of its own. Neither the §2.4 teardown contract nor the spawn itself is this package's to own:
// planTreeKill, the ProcessTeardown seam, the POSIX process group and the Windows Job Object
// live in internal/platform (teardown.go and its two per-OS halves), and the run — the ceilings,
// the default timeout, the confinement handoff, the kill-on-denial watch and the raw Windows
// command line — lives in internal/subprocess, which internal/gitexec spawns through too. The
// execution tools build the core's subprocess.SubprocessSpec and read its SubprocessResult
// directly (2026-09-15; the package's mirror of those two shapes is gone); what stays here is
// runSubprocess itself, over the same subprocess.RunSubprocess execHost.run is in production. A test fakes a field of the host it
// hands the tool (capturedRunHost, fakeLookHost), never a package var: the package has no
// function- or platform.Host-typed top-level var, and exec_host_test.go's
// TestNoPackageLevelExecSeam holds it to none through go/types. That guard reads every non-test
// .go file here by extension, blind to build constraints, so this package holds no OS-tagged
// production file (_windows.go, _other.go, //go:build): an OS-split pair fails its type-check as
// a redeclaration. Per-OS behaviour lives in internal/platform behind an untagged function, as the
// console codepage does (consolecp_windows.go / consolecp_other.go, reached through
// subprocess.SubprocessSpec.DecodeConsoleOutput) (2026-10-11; docs/plans/archived/2026-10-11 - 01 -
// p1-p2-bugs-plan.md).
//
// Network. network.go is the funnel itself — networkTool.do, the single path from a tool to
// the network — carrying the URLGuard pre-flight, the one per-call deadline, the response cap,
// and the unexported url-filter marker the disposition keys on; its client, and with it the
// dial-time checks, is internal/security's guarded client (URLGuard.GuardedClient under
// DialFloor), the same builder the MCP HTTP transports use.
// web_fetch.go is web_fetch (GET plus its body rendering — an HTML page as readable text unless
// raw asks for the markup), http_request.go is http_request (any method, headers, body), and
// web_search.go is web_search — provider selection between the built-in DuckDuckGo, a
// configured custom endpoint and off, plus the SetEndpoint re-point. web_search_render.go is
// that tool's rendering half: the DuckDuckGo HTML parse, best-effort by design. htmltext.go is
// the HTML-to-text cleaner both share — cleanHTMLText, whose fragment form folds a search
// snippet to one line and whose page form drops script and style bodies and keeps block breaks.
//
// Host delegates and the recursion point. ask_user.go is ask_user over the host's Asker,
// including the queueing that keeps concurrent askers off one prompt. present_document.go is
// present_document over the host's Presenter ladder, naming the rung actually reached.
// load_skill.go is load_skill over the host's SkillLookup — the model's own door onto the skill
// catalog (ADR 0065), rendering a found body the way the loop renders an attached one and a miss
// as candidate ids to ask again with. sub_agent.go is sub_agent — the recursion point that
// drives a nested Agent and deliberately carries none of the disposition markers. fan_out.go is
// fan_out, the Workflow the model asks for (ADR 0087): a placeholder like sub_agent that dispatch
// runs itself, registered default-off, publishing `run_on` under the seat-choice gate and
// `background` only where the workflow tool is offered. delegation_offer.go registers no tool: it
// is DelegationOffer, the one value naming the variant a roster publishes for both — OfferOf reads
// it, and ChildRoster narrows a roster to the offer a delegate's child carries (ADR 0069 D3).
// workflow.go is workflow, the model's control
// over the background workflows fan_out starts (ADR 0089 D4) — status, stop, message — another
// default-off placeholder dispatch answers itself, offered only where the Driver offers background
// workflows (HostTools.OffersBackground: the TUI, never a headless run or a daemon firing).
// task_list.go is task_list, the model's own checklist (ADR 0072): a whole-list replace over the
// list the engine holds and reaches the call through (internal/tasklist), read-only because
// writing down what you mean to do touches nothing the host owns. finish.go is finish, the receipt
// a workflow item's child hands back (ADR 0087): never in the default registry, built per child with
// its schema and check drawn from the stage's workflow.ReceiptSpec, read-only for the same reason.
//
// # The package spine, one line each
//
// Fifteen files register no tool. tools.go is the shared toolSpec (name, description, JSON
// schema) every built-in embeds, the size ceilings they all read, and the result helpers —
// including okSummary, which attaches the structured half. registry.go is HostTools and its
// one composer from domain.Config (HostToolsOf, shared by the engine and the composition root),
// the two assemblers, NewDefaultRegistry and NewDefaultRegistryWithHost, that turn the built-ins
// into a domain.ToolRegistry, and the roster ladder they apply on the way — EffectiveRoster
// over the build's default-off declarations, the global lists and the profile axis (ADR 0057).
// path_safety.go (2026-09-22) is what this package adds on top of internal/security's one
// symlink-aware boundary, which every tool and test here calls by its own names —
// security.ResolveInRoot for containment, security.SafeReadFile and security.SafeOpen for the
// TOCTOU-safe reads — rather than through aliases: the ErrPathEscape sentinel they all match,
// confinementBox, the read the exec sites hand security.ResolveProgram, and statInRoot, the
// one-descriptor stat. It also carries the account of the approved escape (ADR 0049): dispatch
// stamps the typed domain.WriteEscapePermit on the context, writeScopeOf reads it into the
// security.Fence the write scope holds, and the write family's own read-back and pre-flight stat
// pin to whatever that Fence Governs. The undo write
// funnels are NOT here: they are the write-side value's own methods (write_target.go), where the
// capture is a method of the value every writer holds (ADR 0051 §3). path_read.go is
// the READ half carved out beside it: the one-handle bounded read every read tool goes through,
// the binary sniff grep and read_file share (looksBinary), the model-facing wording a fenced
// failure is rendered as, and readScope — the READ-only
// multi-root resolver that tries the workspace first and then any extra read-only roots the
// host mounts, returning the matched root so a caller pins every later fenced operation to it —
// plus ReadMounts (an alias of domain.ReadMounts, which holds its contract), the one value a read
// tool is wired with, searchTarget, the resolved subject
// grep and find_files walk, and ReadScopedText, that scope exported as a bounded text read for
// an engine-side caller that reads files with no tool call (a sub_agent's `context` files). path_virtual.go is that resolver's VIRTUAL half: read-only trees the
// host mounts under a NAME (`shipped:<id>`) rather than under a host path, because they have none
// — the mount-reference grammar, the fs.FS-backed target every read tool serves them through, and
// the write-side refusal that keeps the spelling from ever becoming a colon-named workspace file.
// path_suggest.go is the "did you mean" half of a refusal: suggestSiblings, which reads the
// missing path's parent THROUGH the fence and answers the prefix-matching entries spelled the way
// the model spelled the path, and notFoundMessage, which appends them to a tool's own not-found
// wording — one helper rather than a near-miss search copied into every read tool.
// nearmatch.go is the same courtesy on the WRITE side, for the text a find-replace could not
// find: closestRegion, which answers with the file region that came closest — a
// whitespace-only difference named by its line range, else the best-scoring window of trimmed
// lines — quoted back as numbered, escaped, capped rows, and occurrenceLines, which names the
// line of every occurrence a "found N times" refusal counted. Report only: no near match is ever
// applied, the file is never written, and with nothing to point at the message is the former
// bare sentence to the byte. nearname.go is the courtesy on a tool NAME the model mis-spelled:
// ClosestToolName, the prefix-then-edit-distance match dispatch appends to its unknown-tool
// refusal when the repair guard is off.
// workspace_scoped.go is the
// unexported workspaceScopedWriter marker and the write-target resolvers that say WHICH
// argument a given writer lands on. write_target.go is the WRITE side's scope value, readScope's
// twin: writeScope, what one execution may write and through which fence (the security.Fence —
// the root paired with the typed approved-escape permit — and the undo journal, read off the
// context once), and the writeTarget
// methods a write verb goes through once it has asked its scope for the call's argument — read,
// stat, perm, refuseVirtual, notFound, note, write, journaled and mutation — so a verb's every
// reach for its path is the one resolution dispatch classified. It also holds BOTH undo write
// funnels (ADR 0051): write, the one filesystem reach of the content verbs (write_file and the
// three edit tools, which hold the bytes they land), and journaled with its multi-path form
// journaledTargets — taking the values the directory copy and the move assemble (writeTarget.mutation) —
// for copy_file, move_file and delete_file, which land bytes this process never holds and may
// touch two paths. The capture the two take — capturePreImage on the value,
// commit and commitReadBack on the preImage it returns — lives beside them, and
// TestUndoCaptureHasExactlyTwoCallers refuses any spelling of it outside this file, which is what
// makes the two funnels the whole of this package's undo capture.
// readonly_subprocess.go is its sibling on the READ side: the
// unexported readOnlySubprocess marker and IsReadOnlySubprocess, which say that a subprocess call
// is one of apogee's own hardened read-side git reads — and with it the minting conditions a tool
// must keep to carry it (contract §4, amended 2026-09-06). classify.go is what those markers are
// FOR: Classify and the eight ToolClass values — the blast-radius class the autonomy ladder
// (internal/agent/resolution.go) keys on, decided here beside the markers it reads (2026-09-15)
// so the class leaves this package as a value while the markers themselves stay unexported; its
// header is the check-order table, which is the invariant.
// regions.go is the one Edit-region builder the four writing
// tools share — editRegions, which cuts diff.go's line-diff operations into the changed regions
// with their line numbers and up to three context lines each side, tiled so neighbouring regions
// never claim the same line twice (ADR 0052) — kept here rather than in any one tool's file
// precisely because a per-tool copy could drift on what a region is while painting into the same
// body. Beside it, okEditRegions is the success result those tools return through, and the one
// place the shared "a pair with no regions attaches no summary" rule is applied.
// syntaxtrailer.go is syntaxTrailer, the in-process syntax verdict the four writing tools append
// to their own success sentence: internal/syntaxcheck run over the bytes just written, rendered as
// the trailing "syntax check:" lines the model reads. It is prose only — never an error, never a
// refusal — and it lives beside regions.go for the same reason: one wording for all five write
// returns rather than a per-tool copy that could drift.
// git_stage.go is stageGitPaths, the best-effort git index update move_file and delete_file
// share: one index probe for the source path's trackedness, one `git add -A` over :(literal)
// pathspecs, and the note a caller appends to its result so the model reads that the index
// changed. It lives here rather than in either tool so the two cannot grow parallel staging
// code paths, and its header owns the undo interplay both of them reference (/undo restores
// worktree bytes, never the index).
// redact.go is RedactSecrets, the OUTPUT side of the credential scrub whose input side is
// exec_common.go's subprocessEnv: a pure replacement of every value in the engine's secret value
// set (built by internal/agent, handed in resolved) with "[redacted]", longest value first so a
// prefix never leaves the longer one's tail behind.
// It is the sibling of security's ScrubURLError (urlscrub.go) — that one keeps a request URL out
// of an error string, this one keeps a configured secret's value out of any text apogee passes on —
// and it registers nothing, so a caller outside this package (an `advise:` answer, a `gate:`
// reason, and every tool result, delegation report, Workflow result and tool-error text
// internal/agent's dispatch hands on) reaches it as a plain function. Its write-side half is markerGuard: the four tools that write file content
// (write_file, edit_existing_file and the two find-and-replace tools) refuse new content carrying
// "[redacted]" while the file holds a secret value, fed the same set through HostTools.SecretValues.
// ignoredargs.go is NoteIgnoredArguments, the one line a built-in's result gains when its call
// carried a top-level argument key the schema does not declare — the key decodeArgs' stdlib
// unmarshal drops without a word — naming the ignored keys and the declared ones. Its opt-in is
// the unexported undeclaredArgumentsNoter every toolSpec carries and finish declines, so an MCP
// or host tool never matches. It reads a result Execute already returned and refuses nothing.
//
// And doc.go this map.
package tools
