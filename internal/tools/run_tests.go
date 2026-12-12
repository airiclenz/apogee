package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/security"
	"github.com/airiclenz/apogee/internal/subprocess"
)

// ----------------------------------------------------------------------------
// The run_tests tool (2026-08-10) — auto-detected runner, condensed output
// ----------------------------------------------------------------------------
//
// run_tests answers one question — does this project's test suite pass, and if not, which
// tests fail and why — WITHOUT handing the model the runner's log. A full `go test ./...`
// or pytest log is exactly the shape of output that buries a small model's context, which is
// the problem this tool exists to solve: the result is a verdict, the counts the runner
// reported, and the first failing tests with their first error lines, hard-capped at
// maxRunTestsResultBytes. The schema says so plainly, so a model that needs the whole log
// knows to reach for terminal instead.
//
// The runner is DETECTED from project markers rather than named by the model (ratified call
// 6): go.mod ⇒ `go test`, a pytest config ⇒ `pytest`, a package.json test script ⇒
// `npm test`, in that precedence order. Detection is a fact about the workspace, so a model
// that has never seen this repository can still run its tests — the discovery lesson this
// plan's poll round produced (capabilities are found by tool NAME, not by parameters).
//
// Detection starts at `path` (its parent directory when `path` names a file) and walks up to the
// workspace root, never below `path`: the first directory holding any marker wins, and inside
// that one directory call 6's precedence decides (2026-11-05). The runner then runs FROM that
// marker directory, handed `path` relative to it (go test, which takes packages, is handed a
// file's package directory instead) — so a project in a subdirectory (a clone under checkouts/,
// a nested Go module) is tested as itself, with its own module or config, rather than refused or
// driven from an outer root that cannot build it.
//
// A walk that reaches the workspace root with no marker is followed by a SECOND pass
// (2026-12-12): fileTestRunners, a separate list consulted only then, looks for test files in the
// start directory alone — JavaScript test files ⇒ `node --test`, handed exactly the files it
// matched; Python test files ⇒ `pytest` on those files, or, with no pytest on PATH,
// `<python> -m unittest discover` with a `-p` pattern picked from them — each run from that
// directory. The marker walk keeps its precedence: a marker anywhere on the way up, a package.json
// test script included, beats test files nearer, so the second pass only ever turns a refusal
// into a run. A refusal that can still see test files it would not run (a file target that is not
// one of them, a suite on jest, vitest or mocha) names the terminal command for them.
//
// It is a SubprocessTool with terminal's disposition (not read-only: a test suite runs the
// project's own code, which writes): the dispatch disposition confines it in Auto and gates
// it when fs-confinement is unavailable, launching through its execHost's run — in production
// subprocess.RunSubprocess, the shared core that owns the confinement handoff and the §2.4 process-group teardown. It is stateless across Turns
// (ADR 0008) — a fresh runner process per call.

const (
	// runTestsTimeout bounds one test run when the model names no budget of its own. A suite is
	// the longest-running thing an execution tool starts, so the default sits well above the 120s
	// subprocess default — and it is sized for the slowest hardware apogee is built for rather
	// than for a developer laptop: a full suite with a cold build cache on a throttled
	// single-board box runs well past five minutes, and cutting it off there reports a healthy
	// suite as a timeout. It is still a default, not the ceiling: a run that needs longer asks
	// for it through timeout_seconds, and a wedged suite still ends as a timed-out result the
	// model can read rather than a Turn nobody can end.
	runTestsTimeout = 900 * time.Second
	// maxRunTestsResultBytes hard-caps the WHOLE condensed result, closing note included.
	// Flooding a small context is the failure this tool is built to prevent, so the cap binds
	// the text that leaves the tool, not merely the part of it the condenser chose to quote.
	maxRunTestsResultBytes = 8192
	// maxCondensedFailures bounds how many failing tests are quoted; the rest are counted in
	// one line, because the eleventh failure almost never says anything the first ten did not.
	maxCondensedFailures = 10
	// maxFailureDetailLines bounds the lines quoted beneath each failing test. The runner
	// prints the assertion that failed FIRST and the stack around it after, so the head of a
	// failure is the half that says why.
	maxFailureDetailLines = 5
	// maxCondensedLineBytes clips one quoted line, so a single enormous line (a dumped diff, a
	// serialized fixture) cannot spend the whole budget on one failure.
	maxCondensedLineBytes = 200
	// maxFallbackLines is how much of the log's HEAD is quoted when a failing run carries no
	// recognisable failing test — a compile or collection error, which every supported runner
	// reports at the top of its output, before it ever runs a test.
	maxFallbackLines = 15
)

var runTestsSpec = toolSpec{
	name: "run_tests",
	// The description states the two things a model cannot learn by calling: that the runner
	// is detected (so no command is expected from it) and that the result is a SUMMARY, never
	// the log — with the escape hatch named, so needing the full output leads to terminal
	// rather than to a second run_tests call that returns the same summary. It also says WHERE
	// detection looks and where the runner runs (2026-11-05), so a model testing a project in a
	// subdirectory passes that directory as path instead of falling back to terminal.
	description: "Run the project's test suite and get a CONDENSED summary — never the full log. The runner is detected from project markers at path or the nearest directory above it (up to the workspace root): go.mod ⇒ 'go test', pytest.ini or a pyproject.toml pytest section ⇒ 'pytest', package.json with a test script ⇒ 'npm test'. It runs from the directory holding the marker. With no marker up to the root, JavaScript test files at path itself (*.test.js, *.test.mjs, *_test.js, or .js files in test/) ⇒ 'node --test' on exactly those files — unless a package.json there or above names jest, vitest or mocha — and Python test files at path itself (test_*.py, *_test.py) ⇒ 'pytest' on those files, else 'python -m unittest discover', each run from that directory. The result gives PASS/FAIL, the counts the runner reports, and the first failing tests with their first error lines, capped at 8 KB. Use terminal when you need the complete output.",
	// The timeout_seconds description is RENDERED from this tool's own default and
	// internal/subprocess's ceiling, never restated by hand: the numbers the model is told are
	// the numbers the run actually applies, so a resized budget cannot leave the advertised one
	// behind (terminal's shape).
	schema: json.RawMessage(fmt.Sprintf(`{
  "type": "object",
  "properties": {
    "path": {"type": "string", "description": "Optional subtree to test, relative to the workspace root (default: the whole project). The runner is detected at this path or the nearest directory above it that holds a marker; it runs from that directory and is handed this path relative to it, in its own native form"},
    "filter": {"type": "string", "description": "Optional test-name pattern, mapped to the detected runner's own filter flag (go: -run, pytest: -k, npm: -t, node: --test-name-pattern, unittest: -k)"},
    "timeout_seconds": {"type": "integer", "description": "Optional timeout in seconds for the whole run (default %d, max %d). Raise it when the suite is slow rather than re-running a timed-out one"}
  }
}`,
		int(runTestsTimeout.Seconds()),
		int(subprocess.MaxSubprocessTimeout.Seconds()),
	)),
}

type runTestsArgs struct {
	Path           string `json:"path"`
	Filter         string `json:"filter"`
	TimeoutSeconds int    `json:"timeout_seconds"`
}

// runTestsBudget resolves the budget one run is governed by from the optional timeout_seconds: an
// absent or zero value falls back to runTestsTimeout — this tool's OWN default, never the 120s
// subprocess one a zero Timeout would otherwise select — and a positive value is handed through
// untouched, because internal/subprocess.run is the single place the ceiling is applied.
func runTestsBudget(requested int) time.Duration {
	if requested <= 0 {
		return runTestsTimeout
	}
	return time.Duration(requested) * time.Second
}

// testRunner describes one supported test runner: how it is detected, how its argv is built
// from the two optional arguments, and how its output is read back. The marker runners (ratified
// call 6) and the second pass's file-detected runners are values of this type, so another runner
// is a table entry rather than another branch inside Execute.
type testRunner struct {
	// name is the runner as the model is told about it, and what the verdict line states.
	name string
	// program is the executable probed on PATH. It is empty for a python runner.
	program string
	// python reports that the program is a Python interpreter, picked by the select-and-probe step
	// python_exec shares (selectPythonInterpreter) rather than looked up by one name; args follow
	// the interpreter.
	python bool
	// marker is the sentence naming what detection looked for, quoted back when nothing matched.
	// It is empty for a second-pass runner, whose fileTestRunner carries that sentence.
	marker string
	// detect reports whether this runner's marker is present in dir — a workspace-relative slash
	// path, "" for the root — read through the fence of the workspace at root. It is nil for a
	// second-pass runner (fileTestRunner), which is found by its test files instead.
	detect func(root, dir string) bool
	// args builds the argv AFTER the program for an optional target — the call's path, rebased
	// onto the marker directory — and an optional test-name filter, each in this runner's native
	// spelling. A runner that sets runs leaves it nil.
	args func(target testTarget, filter string) []string
	// runs, when set, stands in for args: one argv per run, for a runner whose single invocation
	// cannot cover every file it was handed (unittest's -p takes one pattern). The runs share the
	// call's budget and their results are read as one (RunTests.runAll).
	runs func(target testTarget, filter string) [][]string
	// failureHead reports whether a line announces a failing test — the anchor a condensed
	// failure block starts at.
	failureHead func(line string) bool
	// failureDetail, when set, reports whether a line under a failure headline belongs to that
	// failure — for a runner that does not indent its failure's message (unittest prints the
	// exception at the margin, below the traceback). Nil means the indentation rule
	// (collectFailureBlocks).
	failureDetail func(line string) bool
	// summary returns the runner's OWN tally line when it prints one, else "". A runner that
	// reports no counts (go test) leaves this nil and the condenser derives one.
	summary func(out string) string
	// collectedNone, when set, reports that the output says the run collected no tests at all —
	// which the result reports as no tests collected rather than as a pass.
	collectedNone func(out string) bool
}

// argvs returns the argv of each run, after the program, for a target and a filter: runs's when
// the runner sets it, else args's single one.
func (r testRunner) argvs(target testTarget, filter string) [][]string {
	if r.runs != nil {
		return r.runs(target, filter)
	}
	return [][]string{r.args(target, filter)}
}

// noTestsCollected reports that a finished run collected no tests — a non-pass, whatever its exit
// code. A run cut short by its timeout never counts: it did not get to say.
func (r testRunner) noTestsCollected(res subprocess.SubprocessResult) bool {
	return !res.TimedOut && r.collectedNone != nil && r.collectedNone(res.CombinedOutput)
}

// isFailureDetail reports whether line, under a failure headline, belongs to that failure:
// failureDetail's answer when the runner sets one, else whether the runner indented it.
func (r testRunner) isFailureDetail(line string) bool {
	if r.failureDetail != nil {
		return r.failureDetail(line)
	}
	return isIndented(line)
}

// testTarget is the part of the project a run is pointed at, as the runner started in the
// marker directory spells it. The zero value is the whole project.
type testTarget struct {
	// path is the target relative to the marker directory, slash-separated: "" for the marker
	// directory itself (or no path at all), else a directory or a file below it.
	path string
	// isFile reports that path names a file rather than a directory. pytest and jest take a file
	// natively; go test does not, so its runner narrows a file to the file's own package.
	isFile bool
	// files is set by the second pass alone: the test files it matched, relative to the directory
	// the runner runs from — every match for a directory target, the file itself for a file
	// target. A runner of that pass is handed these rather than a directory to discover from.
	files []string
}

// testRunners is the detection order (ratified call 6): the first marker that matches wins, so
// a polyglot repository with both a go.mod and a package.json resolves the same way every time
// rather than by directory-listing order.
var testRunners = []testRunner{goTestRunner, pytestRunner, npmTestRunner}

// goTestRunner runs the Go toolchain's own test driver over a package pattern.
var goTestRunner = testRunner{
	name:    "go test",
	program: "go",
	marker:  "go.mod (go test)",
	detect:  func(root, dir string) bool { return markerFileExists(markerPath(dir, "go.mod"), root) },
	args: func(target testTarget, filter string) []string {
		argv := []string{"test"}
		if filter != "" {
			argv = append(argv, "-run", filter)
		}
		return append(argv, goPackagePattern(target))
	},
	// go test heads every failing test with "--- FAIL: <name>", indented for a subtest.
	failureHead: func(line string) bool { return strings.HasPrefix(strings.TrimSpace(line), "--- FAIL:") },
}

// pytestRunner runs pytest over an optional path, filtered with -k.
var pytestRunner = testRunner{
	name:    "pytest",
	program: "pytest",
	marker:  "pytest.ini, or a pyproject.toml carrying a [tool.pytest…] section (pytest)",
	detect:  detectPytest,
	args: func(target testTarget, filter string) []string {
		var argv []string
		if filter != "" {
			argv = append(argv, "-k", filter)
		}
		if target.path != "" {
			argv = append(argv, target.path)
		}
		return argv
	},
	failureHead: pytestFailureHead,
	summary:     pytestSummary,
}

// npmTestRunner runs the project's own `npm test` script.
var npmTestRunner = testRunner{
	name:    "npm test",
	program: "npm",
	marker:  `package.json with a "test" script (npm test)`,
	detect:  detectNPMTest,
	args: func(target testTarget, filter string) []string {
		argv := []string{"test"}
		if filter == "" && target.path == "" {
			return argv
		}
		// npm forwards nothing to the script behind `npm test` unless the arguments follow a
		// "--" separator, so it is added exactly when there is something to forward.
		argv = append(argv, "--")
		// npm itself defines no filter flag — the JS test runner behind the script does. "-t"
		// is the jest/vitest spelling of --testNamePattern, which covers most of that
		// ecosystem; a project on another runner passes its own flags through terminal.
		if filter != "" {
			argv = append(argv, "-t", filter)
		}
		if target.path != "" {
			argv = append(argv, target.path)
		}
		return argv
	},
	failureHead: npmFailureHead,
	summary:     npmSummary,
}

// fileTestRunner is an entry of the second pass: test files found in the start directory rather
// than by a marker, consulted only after the marker walk reached the workspace root with nothing,
// and the runners that take them.
type fileTestRunner struct {
	// marker is the sentence naming the files looked for, quoted back when nothing matched.
	marker string
	// runners take the files found, in order: a runner whose program is missing falls through to
	// the next, and the last one's absence is what the result reports.
	runners []testRunner
	// find returns the test files this runner takes in dir — a workspace-relative slash directory,
	// "" for the root — relative to it and in a stable order, or nil when there are none or a
	// marker in the searched directories (the marker walk's list) rules this runner out.
	find func(root, dir string, searched []string) []string
}

// fileTestRunners is the second pass, in order; the first runner that finds test files wins.
var fileTestRunners = []fileTestRunner{nodeTestRunner, pythonTestRunner}

// nodeTestRunner runs node's built-in test runner over the JavaScript test files it found. The
// TAP reporter is asked for by name, so the output read back has one shape on every node version
// and terminal, whatever node's default reporter is there.
var nodeTestRunner = fileTestRunner{
	marker: "JavaScript test files named *.test.js, *.test.mjs or *_test.js, or .js files in test/, when no package.json names jest, vitest or mocha (node --test)",
	runners: []testRunner{{
		name:    "node --test",
		program: "node",
		args: func(target testTarget, filter string) []string {
			argv := []string{"--test", "--test-reporter=tap"}
			if filter != "" {
				argv = append(argv, "--test-name-pattern="+filter)
			}
			// Exactly the matched files: node handed none recurses below its cwd, and node 18/20
			// take no glob (argv reaches node with no shell to expand one).
			return append(argv, target.files...)
		},
		failureHead: npmFailureHead,
		summary:     nodeSummary,
	}},
	find: nodeTestFiles,
}

// pythonTestRunner takes the Python test files it found with pytest when pytest is on PATH, and
// otherwise with the standard library's unittest, which every Python carries.
var pythonTestRunner = fileTestRunner{
	marker:  "Python test files named test_*.py or *_test.py (pytest, else python -m unittest)",
	runners: []testRunner{pytestFilesRunner, unittestRunner},
	find:    pythonTestFiles,
}

// pytestFilesRunner is pytest as the second pass runs it: handed exactly the files it found, as
// node is, filtered with -k.
var pytestFilesRunner = testRunner{
	name:    "pytest",
	program: "pytest",
	args: func(target testTarget, filter string) []string {
		var argv []string
		if filter != "" {
			argv = append(argv, "-k", filter)
		}
		return append(argv, target.files...)
	},
	failureHead: pytestFailureHead,
	summary:     pytestSummary,
}

// unittestRunner runs `<python> -m unittest discover` from the directory the files were found in.
// discover takes no file, and its -p takes ONE fnmatch pattern, so the pattern is picked from the
// files (unittestPatterns): a file target is its own pattern, and a directory holding both naming
// shapes gets one run per pattern. "*test*.py", which would cover both, is never used: it also
// matches conftest.py, which imports pytest — absent, or this runner would not be running.
var unittestRunner = testRunner{
	name:   "python -m unittest",
	python: true,
	runs: func(target testTarget, filter string) [][]string {
		var runs [][]string
		for _, pattern := range unittestPatterns(target) {
			argv := []string{"-m", "unittest", "discover"}
			if filter != "" {
				argv = append(argv, "-k", filter)
			}
			runs = append(runs, append(argv, "-s", ".", "-p", pattern))
		}
		return runs
	},
	failureHead:   unittestFailureHead,
	failureDetail: unittestFailureDetail,
	summary:       unittestSummary,
	collectedNone: unittestCollectedNone,
}

// The two Python test-file naming shapes, as the fnmatch patterns unittest's -p takes.
const (
	unittestPrefixPattern = "test*.py"
	unittestSuffixPattern = "*_test.py"
)

// unittestPatterns returns the -p pattern of each unittest run for a target: the file itself for
// a file target, else test*.py when any file found is named test_*, then *_test.py when any file
// is named *_test.py and not test_* too.
func unittestPatterns(target testTarget) []string {
	if target.isFile && len(target.files) == 1 {
		return []string{path.Base(target.files[0])}
	}
	var prefixed, suffixed bool
	for _, name := range target.files {
		if strings.HasPrefix(name, "test_") {
			prefixed = true
		} else {
			suffixed = true
		}
	}
	var patterns []string
	if prefixed {
		patterns = append(patterns, unittestPrefixPattern)
	}
	if suffixed {
		patterns = append(patterns, unittestSuffixPattern)
	}
	return patterns
}

// RunTests runs the workspace's own test suite through a detected runner and reports a
// condensed verdict. It is a SubprocessTool (domain.SubprocessTool) sharing terminal's
// disposition: confined in Auto, gated when fs-confinement is unavailable, and not read-only —
// a test suite runs the project's code, which writes.
type RunTests struct {
	toolSpec
	root string
	// secretEnv holds the host-configured credential variables to drop from the runner's
	// environment beside apogee's own (HostTools.SecretEnv), read at each call; nil or empty drops
	// apogee's own alone.
	secretEnv *domain.SecretEnv
	// host is the operating system the tool launches through (execHost).
	host execHost
}

// NewRunTests returns a run_tests tool that detects and runs the suite of the project at root,
// with the secretEnv variables dropped from the runner's environment on top of apogee's own
// credentials (nil ⇒ apogee's own alone — the scrub as it was before the host could name any).
// It runs on the real operating system (defaultExecHost); builtinTools builds the five execution
// tools on one host through newRunTests.
func NewRunTests(root string, secretEnv []string) *RunTests {
	return newRunTests(root, domain.NewSecretEnv(secretEnv), defaultExecHost())
}

// newRunTests is NewRunTests with the host the tool launches through supplied — one execHost
// shared by the execution tools in production, a host carrying fakes in a test.
func newRunTests(root string, secretEnv *domain.SecretEnv, host execHost) *RunTests {
	return &RunTests{toolSpec: runTestsSpec, root: root, secretEnv: secretEnv, host: host}
}

// ReadOnly reports that run_tests is write-capable (false): a test suite is the project's own
// code, which may write files, so the loop must confine or gate it rather than run it freely.
func (t *RunTests) ReadOnly() bool { return false }

// Subprocess reports that run_tests launches an OS subprocess (the detected runner) — the
// marker the disposition keys on to confine it in Auto rather than gating it.
func (t *RunTests) Subprocess() bool { return true }

// Execute detects the runner, runs it under the requested budget or the run-tests default, and
// returns the condensed result: a success result when the suite passed, an error result when it
// failed (so the model sees the failure the way it sees a non-zero terminal exit). No marker, a
// missing runner program, a path escape, and an option-shaped argument are all surfaced as
// results; only ctx cancellation or a confinement-unavailable demotion is a Go error.
func (t *RunTests) Execute(ctx context.Context, call domain.ToolCall) (domain.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return domain.ToolResult{}, err
	}

	args, fail, ok := decodeToolArgs[runTestsArgs](call)
	if !ok {
		return fail, nil
	}

	// The path is resolved BEFORE detection, because detection starts from it: a bad path is
	// refused as itself rather than as a project with no runner.
	subtree, start, errMsg := t.subtree(args.Path)
	if errMsg != "" {
		return errorResult(call.ID, errMsg), nil
	}

	runner, markerDir, searched, ok := detectTestRunner(t.root, start)
	candidates := []testRunner{runner}
	var testFiles []string
	if !ok {
		// The second pass runs only now, and from the start directory alone: a marker anywhere
		// on the walk already won above.
		candidates, testFiles, ok = detectByTestFiles(t.root, start, relativeToMarker(subtree, start), searched)
		markerDir = start
	}
	if !ok {
		return errorResult(call.ID, noTestRunnerMessage(searched, t.suggestTestCommand(start, searched))), nil
	}

	filter := strings.TrimSpace(args.Filter)
	if looksLikeOption(filter) {
		// The runner is handed an argv (no shell), so a filter beginning with "-" is the one
		// remaining argument-injection class — the same guard the git tools put on a ref.
		return errorResult(call.ID, `filter must not begin with "-": it would be read as an option flag by `+candidates[0].name), nil
	}

	// The candidates are tried in order, a missing program falling through to the next (pytest to
	// unittest); the last one's absence is the result.
	var program, programName string
	for i, candidate := range candidates {
		path, name, refusal, err := t.resolveRunnerProgram(ctx, candidate)
		if err != nil {
			return domain.ToolResult{}, err
		}
		if refusal != "" {
			// A runner the model can write is the plant-then-exec chain itself —
			// node_modules/.bin ahead of the system entries is the everyday shape of it. The
			// fence's refusal passes through verbatim, never a fall-through: it names the resolved
			// path, so the cause is legible rather than arriving as the "not available" message
			// below, which would send the operator installing a runner they already have.
			return errorResult(call.ID, refusal), nil
		}
		if path != "" {
			runner, program, programName = candidate, path, name
			break
		}
		if i == len(candidates)-1 {
			// Graceful degradation (§3a): the marker or the test files say which runner this
			// project uses, so a missing program is a clear, actionable result rather than a
			// crash or a hard dep.
			return errorResult(call.ID, runnerUnavailableMessage(candidate, markerDir, len(testFiles) > 0)), nil
		}
	}

	// The program is still judged against the workspace root above — the fence is the
	// workspace's, wherever inside it the runner starts.
	// subtree's start is its parent exactly when the path names a file (t.subtree).
	target := testTarget{path: relativeToMarker(subtree, markerDir), isFile: subtree != start, files: testFiles}
	runs := runner.argvs(target, filter)
	budget := runTestsBudget(args.TimeoutSeconds)
	res, err := t.runAll(ctx, program, filepath.Join(t.root, filepath.FromSlash(markerDir)), runs, budget)
	if err != nil {
		return domain.ToolResult{}, err
	}

	condensed := condenseTestOutput(runner, displayRuns(t.host.shell.Quote, programName, runs), markerDir, res, budget)
	if res.ExitCode != 0 || res.TimedOut || runner.noTestsCollected(res) {
		return errorResult(call.ID, condensed), nil
	}
	return okResult(call.ID, condensed), nil
}

// resolveRunnerProgram finds runner's executable through the workspace fence: the absolute path to
// launch and the name the closing note's command spells it by, or a refusal naming an executable
// the model can write. An empty path and refusal mean the program is not available — no such name
// on PATH, or, for a python runner, no candidate interpreter whose probe it passed. A non-nil
// error is the interpreter probe's own Go error (ctx cancellation, a confinement demotion).
func (t *RunTests) resolveRunnerProgram(ctx context.Context, runner testRunner) (path, name, refusal string, err error) {
	if runner.python {
		interp, refusal, err := selectPythonInterpreter(ctx, t.host, t.root, t.secretEnv.Names())
		if err != nil || refusal != "" {
			return "", "", refusal, err
		}
		// python_exec runs an interpreter that failed every probe anyway; a test run counts it as
		// none, so the result says no usable Python was found rather than failing obscurely.
		if interp.path == "" || interp.probe.verdict == probeUnusable {
			return "", "", "", nil
		}
		return interp.path, interp.name, "", nil
	}
	path, err = security.ResolveProgram(t.host.look, runner.program, t.root, confinementBox(ctx))
	if errors.Is(err, security.ErrExecFromWritablePath) {
		return "", "", err.Error(), nil
	}
	if err != nil {
		return "", "", "", nil
	}
	return path, runner.program, "", nil
}

// runAll runs program with each argv of runs in turn, from dir, and returns their results read as
// one. A single run's result comes back as it is. Several share the call's budget — a later run
// gets what the earlier ones left — and are joined: the outputs in order, the first non-zero exit
// code, and a timeout when any run hit one or the budget was spent before a run could start.
//
// The environment is the caller's MINUS the credential variables (plain subprocessEnv, with PATH
// left unscoped — unlike terminal and python_exec, which take subprocessEnvScopedPath, because a
// workspace-resident runner such as node_modules/.bin/jest IS the test command here; the
// contract's 2026-08-13 amendment): a test suite reads the toolchain's own variables (build
// caches, virtualenv, NODE_PATH) and an allowlist written for git would break runs that work in
// the user's shell — but the runner it starts is repo-authored code, which under this threat model
// is untrusted bytes with no business reading the key apogee talks to its inference server with.
func (t *RunTests) runAll(ctx context.Context, program, dir string, runs [][]string, budget time.Duration) (subprocess.SubprocessResult, error) {
	// The deadline is measured against the budget the subprocess core will actually apply.
	deadline := time.Now().Add(min(budget, subprocess.MaxSubprocessTimeout))
	var joined subprocess.SubprocessResult
	outputs := make([]string, 0, len(runs))
	for i, argv := range runs {
		timeout := budget
		if i > 0 {
			if timeout = time.Until(deadline); timeout <= 0 {
				joined.TimedOut = true
				break
			}
		}
		res, err := t.host.run(ctx, subprocess.SubprocessSpec{
			Argv:    append([]string{program}, argv...),
			Dir:     dir,
			Timeout: timeout,
			Env:     subprocessEnv(t.secretEnv.Names()),
		})
		if err != nil {
			return subprocess.SubprocessResult{}, err
		}
		if len(runs) == 1 {
			return res, nil
		}
		outputs = append(outputs, res.CombinedOutput)
		if joined.ExitCode == 0 {
			joined.ExitCode = res.ExitCode
		}
		joined.DrainWedged = joined.DrainWedged || res.DrainWedged
		joined.Truncated = joined.Truncated || res.Truncated
		if res.TimedOut {
			joined.TimedOut = true
			break
		}
	}
	joined.CombinedOutput = strings.Join(outputs, "\n")
	return joined, nil
}

// subtree resolves the optional path argument to its workspace-relative slash form, or "" when the
// call names none or names the root. start is the directory runner detection begins at: rel
// itself for a directory, its parent for a file, "" for the root. errMsg is the model-facing
// refusal (empty when the path is fine): an option-shaped path, a path that escapes the fence,
// and a path that is not there are each reported as themselves rather than as a runner error the
// model would have to decode.
func (t *RunTests) subtree(input string) (rel, start, errMsg string) {
	input = strings.TrimSpace(input)
	if input == "" {
		return "", "", ""
	}
	if looksLikeOption(input) {
		return "", "", `path must not begin with "-": it would be read as an option flag by the test runner`
	}
	abs, err := security.ResolveInRoot(input, t.root)
	if err != nil {
		return "", "", err.Error()
	}
	rel = filepath.ToSlash(workspaceRelative(abs, t.root))
	info, err := statInRoot(rel, t.root)
	if err != nil {
		return "", "", notFoundOrRefusal(err, "path not found: ", t.root, filepath.FromSlash(rel), input)
	}
	if rel == "." {
		return "", "", ""
	}
	if info.IsDir() {
		return rel, rel, ""
	}
	return rel, parentDir(rel), ""
}

// parentDir returns the workspace-relative slash parent of rel, "" when that parent is the root.
func parentDir(rel string) string {
	parent := path.Dir(rel)
	if parent == "." || parent == "/" {
		return ""
	}
	return parent
}

// relativeToMarker rebases a workspace-relative subtree onto the marker directory the runner runs
// from — the target as the runner, started there, spells it: "" when the two are the same
// directory, the subtree untouched when the marker sits at the root. markerDir is always subtree
// itself or one of its ancestors, because detection only ever walks up from it.
func relativeToMarker(subtree, markerDir string) string {
	switch {
	case markerDir == "":
		return subtree
	case subtree == markerDir:
		return ""
	default:
		return strings.TrimPrefix(subtree, markerDir+"/")
	}
}

// goPackagePattern renders a target as the package argument `go test` takes: the whole module
// when none was named, a directory WITH its own subpackages — "test this part of the project" is
// what a model means by a directory, and go's plain directory form would silently test only the
// one package — and a file as its own package directory alone ("." for a file in the marker
// directory itself), because go test reads a file argument as a lone-file package and a
// "<file>/..." pattern as a directory that is not there.
func goPackagePattern(target testTarget) string {
	if target.isFile {
		dir := parentDir(target.path)
		if dir == "" {
			return "."
		}
		return "./" + dir
	}
	if target.path == "" {
		return "./..."
	}
	return "./" + strings.Trim(target.path, "/") + "/..."
}

// detectTestRunner walks from start — a workspace-relative slash directory, "" for the root — up
// to the workspace root and returns the first runner found: the nearest directory holding any
// marker wins, and inside that directory the ratified precedence order decides. markerDir is the
// directory the marker sits in ("" for the root), searched lists every directory probed, nearest
// first, and ok is false when none of them carries a marker. The walk never goes below start.
func detectTestRunner(root, start string) (runner testRunner, markerDir string, searched []string, ok bool) {
	dir := start
	for {
		searched = append(searched, dir)
		for _, candidate := range testRunners {
			if candidate.detect(root, dir) {
				return candidate, dir, searched, true
			}
		}
		if dir == "" {
			return testRunner{}, "", searched, false
		}
		dir = parentDir(dir)
	}
}

// detectByTestFiles is the second pass, run once the marker walk found nothing: the first
// fileTestRunners entry that finds test files in start — the directory the walk began at — wins.
// fileTarget is the call's file relative to start, "" for a directory target; a file target is
// run only when that file is itself one the entry found, and then alone. runners are the entry's,
// tried in order; files is what the runner is handed, relative to start; searched is the walk's
// list, which an entry's find may consult for a marker that rules it out.
func detectByTestFiles(root, start, fileTarget string, searched []string) (runners []testRunner, files []string, ok bool) {
	for _, candidate := range fileTestRunners {
		found := candidate.find(root, start, searched)
		if fileTarget != "" {
			if !slices.Contains(found, fileTarget) {
				continue
			}
			found = []string{fileTarget}
		}
		if len(found) > 0 {
			return candidate.runners, found, true
		}
	}
	return nil, nil, false
}

// runnerUnavailableMessage reports a detected runner whose program is not on PATH, naming what
// selected it — the project's markers, or the test files the second pass found in dir — so the
// result says why that runner was expected.
func runnerUnavailableMessage(runner testRunner, dir string, byTestFiles bool) string {
	selection := "the project's markers select " + runner.name
	if byTestFiles {
		selection = "the test files found in " + searchedDirsPhrase([]string{dir}) + " select " + runner.name
	}
	missing := fmt.Sprintf("no %q executable was found on PATH", runner.program)
	if runner.python {
		missing = "no usable Python interpreter was found on PATH (looked for " + strings.Join(pythonCandidates, ", ") + ")"
	}
	return fmt.Sprintf("%s not available: %s, but %s", runner.name, selection, missing)
}

// noTestRunnerMessage tells the model exactly which markers were looked for, in which directories
// — searched is detectTestRunner's list, nearest first, "" naming the root — which test files the
// second pass looked for in the first of them, and where to go instead: a project with a Makefile
// target or a bespoke script is not a broken project, it is one whose test command only the
// user's own tooling knows. Naming the directories keeps a miss from reading as "nothing
// anywhere" when the marker sits beside or below the searched ones. suggestion, when not empty,
// is the closing sentence naming a concrete terminal command for test files the second pass saw
// but would not run (RunTests.suggestTestCommand); empty, the sentence sends the model to the
// project's own test command.
func noTestRunnerMessage(searched []string, suggestion string) string {
	markers := make([]string, 0, len(testRunners))
	for _, runner := range testRunners {
		markers = append(markers, runner.marker)
	}
	testFiles := make([]string, 0, len(fileTestRunners))
	for _, candidate := range fileTestRunners {
		testFiles = append(testFiles, candidate.marker)
	}
	if suggestion == "" {
		suggestion = "Use terminal to run this project's own test command."
	}
	return "no test runner detected in " + searchedDirsPhrase(searched) + ": looked for " +
		strings.Join(markers, "; ") + "; and, in " + searchedDirsPhrase(searched[:1]) + " itself, " +
		strings.Join(testFiles, "; ") + ". " + suggestion
}

// suggestTestCommand returns the refusal's closing sentence for test files the second pass can see
// in start — a workspace-relative slash directory, "" for the root — but did not run: the files
// beside a file target that is not one of them, or a JavaScript suite whose package.json names
// jest, vitest or mocha. The sentence names the terminal command for them and its workdir. It is
// "" when start holds no such files.
//
// An entry with several runners suggests its last — the one asking least of the host (unittest
// ships with every Python; pytest may be absent) — spelled with the first interpreter candidate.
func (t *RunTests) suggestTestCommand(start string, searched []string) string {
	var program string
	var runs [][]string
	for _, candidate := range fileTestRunners {
		files := candidate.find(t.root, start, searched)
		if len(files) == 0 {
			continue
		}
		runner := candidate.runners[len(candidate.runners)-1]
		program = runner.program
		if runner.python {
			program = pythonCandidates[0]
		}
		runs = runner.argvs(testTarget{files: files}, "")
		break
	}
	if runs == nil {
		framework := ""
		for _, dir := range searched {
			if framework = jsTestFramework(t.root, dir); framework != "" {
				break
			}
		}
		files := jsTestFiles(t.root, start)
		if framework == "" || len(files) == 0 {
			return ""
		}
		program = "npx"
		runs = [][]string{append(slices.Clone(jsFrameworkCommands[framework]), files...)}
	}
	sentence := "Use terminal to run the test files in " + searchedDirsPhrase([]string{start}) + ": `" +
		clipLine(displayRuns(t.host.shell.Quote, program, runs)) + "`"
	if start != "" {
		sentence += " (workdir " + clipLine(start) + ")"
	}
	return sentence + "."
}

// jsFrameworkCommands are the npx arguments that run each of jsTestFrameworks's suites on the
// files named after them, as the no-runner refusal suggests them.
var jsFrameworkCommands = map[string][]string{
	"jest":   {"jest"},
	"vitest": {"vitest", "run"},
	"mocha":  {"mocha"},
}

// searchedDirsPhrase reads the searched directories out as the refusal spells them: workspace-
// relative slash paths, the root as "the workspace root", and the list as "a and b" or
// "a, b, and c". Each directory is clipped like the full-log hint's workdir, on the same grounds:
// it is derived from the model's path.
func searchedDirsPhrase(searched []string) string {
	names := make([]string, 0, len(searched))
	for _, dir := range searched {
		if dir == "" {
			names = append(names, workspaceRootPhrase)
			continue
		}
		names = append(names, clipLine(dir))
	}
	switch len(names) {
	case 0:
		return workspaceRootPhrase
	case 1:
		return names[0]
	case 2:
		return names[0] + " and " + names[1]
	default:
		return strings.Join(names[:len(names)-1], ", ") + ", and " + names[len(names)-1]
	}
}

// workspaceRootPhrase is how a model-facing message names the workspace root directory.
const workspaceRootPhrase = "the workspace root"

// markerPath joins a marker file's name onto the workspace-relative slash directory it is probed
// in, in the host's own separator — the form the fenced stat and read take.
func markerPath(dir, name string) string {
	return filepath.Join(filepath.FromSlash(dir), name)
}

// markerFileExists reports whether name — a workspace-relative path — is a regular file, statted
// THROUGH the fence (a marker reached by a symlink pointing out of the workspace is not this
// project's).
func markerFileExists(name, root string) bool {
	info, err := statInRoot(name, root)
	return err == nil && !info.IsDir()
}

// readMarkerFile returns the content of a marker file at a workspace-relative path, or "" when it is
// absent, unreadable, over the read cap, or refused by the fence — every one of which means the
// same thing here: this marker does not select a runner.
func readMarkerFile(name, root string) string {
	data, refusal := readWorkspaceFileBounded(name, root)
	if refusal != "" {
		return ""
	}
	return string(data)
}

// detectPytest reports the pytest marker: a pytest.ini, or a pyproject.toml that CONFIGURES
// pytest. The pyproject half looks for the "[tool.pytest" table prefix rather than the mere
// presence of the file, because almost every modern Python project has a pyproject.toml and
// only some of them are tested with pytest.
func detectPytest(root, dir string) bool {
	if markerFileExists(markerPath(dir, "pytest.ini"), root) {
		return true
	}
	return strings.Contains(readMarkerFile(markerPath(dir, "pyproject.toml"), root), "[tool.pytest")
}

// detectNPMTest reports the npm marker: a package.json whose scripts carry a non-empty "test"
// entry. A package.json without one gives `npm test` nothing to run, so it is not a marker.
func detectNPMTest(root, dir string) bool {
	var pkg struct {
		Scripts struct {
			Test string `json:"test"`
		} `json:"scripts"`
	}
	if err := json.Unmarshal([]byte(readMarkerFile(markerPath(dir, "package.json"), root)), &pkg); err != nil {
		return false
	}
	return strings.TrimSpace(pkg.Scripts.Test) != ""
}

// nodeTestDirName is the directory whose .js files node --test takes as test files.
const nodeTestDirName = "test"

// nodeTestFiles returns the JavaScript test files node --test is handed in dir — a workspace-
// relative slash directory, "" for the root — relative to it, in a stable order: the files in dir
// named *.test.js, *.test.mjs or *_test.js (every .js file when dir is itself a test/ directory),
// then the .js files directly in dir/test. Nothing deeper is listed, so node runs no file the
// model did not point it at. It returns nil when a package.json in any searched directory names
// jest, vitest or mocha: such a suite leans on that runner's globals and fails under node's own.
func nodeTestFiles(root, dir string, searched []string) []string {
	files := jsTestFiles(root, dir)
	if len(files) == 0 {
		return nil
	}
	if slices.ContainsFunc(searched, func(d string) bool { return namesJSTestFramework(root, d) }) {
		return nil
	}
	return files
}

// jsTestFiles lists the JavaScript test files in dir that nodeTestFiles describes, whatever runner
// the project's package.json names.
func jsTestFiles(root, dir string) []string {
	isTestDir := path.Base(dir) == nodeTestDirName
	var files []string
	for _, name := range regularFileNames(root, dir) {
		if isNodeTestFileName(name) || (isTestDir && strings.HasSuffix(name, ".js")) {
			files = append(files, name)
		}
	}
	for _, name := range regularFileNames(root, path.Join(dir, nodeTestDirName)) {
		if strings.HasSuffix(name, ".js") {
			files = append(files, nodeTestDirName+"/"+name)
		}
	}
	return files
}

// isNodeTestFileName reports whether a file name follows one of the JavaScript test-file naming
// conventions node --test is handed by name.
func isNodeTestFileName(name string) bool {
	for _, suffix := range []string{".test.js", ".test.mjs", "_test.js"} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

// jsTestFrameworks are the JS test runners whose suites node --test cannot run: their test files
// call the framework's globals (describe, it, expect) or import the framework itself.
var jsTestFrameworks = []string{"jest", "vitest", "mocha"}

// namesJSTestFramework reports whether dir's package.json names one of jsTestFrameworks — as a
// dependency, a dev dependency, or a top-level config key ("jest": {…}). An absent or unparsable
// package.json names none.
func namesJSTestFramework(root, dir string) bool {
	return jsTestFramework(root, dir) != ""
}

// jsTestFramework returns the first of jsTestFrameworks that dir's package.json names, as
// namesJSTestFramework reads it, or "" when it names none.
func jsTestFramework(root, dir string) string {
	var pkg map[string]json.RawMessage
	if err := json.Unmarshal([]byte(readMarkerFile(markerPath(dir, "package.json"), root)), &pkg); err != nil {
		return ""
	}
	var dependencies, devDependencies map[string]json.RawMessage
	// A dependency table of the wrong shape names nothing; the key check below still applies.
	_ = json.Unmarshal(pkg["dependencies"], &dependencies)
	_ = json.Unmarshal(pkg["devDependencies"], &devDependencies)
	for _, framework := range jsTestFrameworks {
		_, isConfig := pkg[framework]
		_, isDependency := dependencies[framework]
		_, isDevDependency := devDependencies[framework]
		if isConfig || isDependency || isDevDependency {
			return framework
		}
	}
	return ""
}

// pythonTestFiles returns the Python test files in dir — a workspace-relative slash directory, ""
// for the root — named test_*.py or *_test.py, sorted. Nothing deeper is listed, and conftest.py
// and other helpers never match. searched is unused: no marker rules Python test files out.
func pythonTestFiles(root, dir string, _ []string) []string {
	var files []string
	for _, name := range regularFileNames(root, dir) {
		if isPythonTestFileName(name) {
			files = append(files, name)
		}
	}
	return files
}

// isPythonTestFileName reports whether a file name follows one of the two Python test-file naming
// conventions, test_*.py and *_test.py.
func isPythonTestFileName(name string) bool {
	return strings.HasSuffix(name, ".py") && (strings.HasPrefix(name, "test_") || strings.HasSuffix(name, "_test.py"))
}

// globMetacharacters are the characters a test runner that takes globs (node 22+) would expand
// in a file argument.
const globMetacharacters = "*?[]{}"

// regularFileNames lists the names of the regular files directly in dir — a workspace-relative
// slash directory, "" for the root — sorted, the directory opened THROUGH the fence. A directory
// that is missing, unreadable, not a directory, or refused by the fence lists nothing, and a
// symlink is never a regular file here. A name an argv cannot carry as a plain path is left out:
// one beginning with "-" would be read as an option, one with a glob metacharacter expanded.
func regularFileNames(root, dir string) []string {
	d, err := security.SafeOpen(root, filepath.FromSlash(dir))
	if err != nil {
		return nil
	}
	defer func() { _ = d.Close() }()
	entries, err := d.ReadDir(-1)
	if err != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || looksLikeOption(name) || strings.ContainsAny(name, globMetacharacters) {
			continue
		}
		names = append(names, name)
	}
	// A directory HANDLE yields entries in filesystem order; the argv must not depend on it.
	slices.Sort(names)
	return names
}

// displayCommand renders the command that produced a result, as the model would type it into
// terminal — the closing note names it so "I need the whole log" has an obvious next step. program
// is the name the runner was found by; an argument holding a shell metacharacter is quoted with
// quote (the platform shell's), so a -p pattern or a filter with a space pastes as one argument.
func displayCommand(quote func(string) string, program string, args []string) string {
	words := make([]string, 0, len(args)+1)
	words = append(words, program)
	for _, arg := range args {
		if arg == "" || strings.ContainsAny(arg, shellMetacharacters) {
			arg = quote(arg)
		}
		words = append(words, arg)
	}
	return strings.TrimSpace(strings.Join(words, " "))
}

// displayRuns renders the command of each run (displayCommand), joined by "; " — the same runs in
// the same order, each whatever the last one's verdict.
func displayRuns(quote func(string) string, program string, runs [][]string) string {
	commands := make([]string, 0, len(runs))
	for _, args := range runs {
		commands = append(commands, displayCommand(quote, program, args))
	}
	return strings.Join(commands, "; ")
}

// shellMetacharacters are the characters a POSIX shell, PowerShell or cmd would read as syntax
// rather than as part of a plain argument: whitespace, globs, quotes, redirections, separators and
// expansions.
const shellMetacharacters = " \t\n*?[]{}()<>|&;$`'\"\\!#~%^"

// condenseTestOutput renders a finished run for the model: the verdict, the counts the runner
// reported (or the failing count derived from the blocks recognised here), the first failing
// tests with their first error lines, and a closing note stating the FULL output size beside the
// command that produced it — and, when the runner ran from a marker directory below the root
// (workdir, workspace-relative; "" for the root), the terminal workdir that command needs, so
// the rerun the note suggests runs where this one did. The model is told plainly that it is reading a summary, so it can
// reach for terminal when it needs everything; the whole result is capped.
//
// A failing run with no recognisable failing test — a compile error, a pytest collection error —
// falls back to the HEAD of the log, because that is where every supported runner reports the failure
// that stopped it before any test ran. A run that collected no tests at all (noTestsCollected) is
// neither a pass nor a quoted failure: the result says so and points at terminal.
func condenseTestOutput(runner testRunner, display, workdir string, res subprocess.SubprocessResult, budget time.Duration) string {
	// The command echo is model-supplied text (a filter is copied into it verbatim), so it is
	// clipped like any other quoted line BEFORE the footer reserves room for it. Unclipped, a
	// filter longer than the cap would push the footer alone past the byte limit this tool
	// advertises — the one thing capCondensed cannot cut back.
	display = clipLine(display)
	rerun := "terminal"
	if workdir != "" {
		// The workdir is clipped on the same grounds: it is derived from the model's path.
		rerun = "terminal (workdir " + clipLine(workdir) + ")"
	}
	lines := strings.Split(res.CombinedOutput, "\n")
	noTests := runner.noTestsCollected(res)
	failed := res.ExitCode != 0 || res.TimedOut || noTests
	blocks := collectFailureBlocks(runner, lines)

	var b strings.Builder
	verdict := "PASS"
	switch {
	case noTests:
		verdict = "NO TESTS"
	case failed:
		verdict = "FAIL"
	}
	fmt.Fprintf(&b, "%s (%s)", verdict, runner.name)
	switch {
	case noTests:
		b.WriteString(" — no tests were collected")
	case res.TimedOut:
		// The budget the RUN was given, not the package default — and never the requested value:
		// a model asking for more than the subprocess ceiling is silently cut back to it, so the
		// line would otherwise name a budget no run ever had.
		fmt.Fprintf(&b, " — timed out after %s", min(budget, subprocess.MaxSubprocessTimeout))
	case failed:
		fmt.Fprintf(&b, " — exit code %d", res.ExitCode)
	}
	b.WriteByte('\n')

	if counts := runner.tally(res.CombinedOutput, len(blocks)); counts != "" {
		b.WriteString(counts + "\n")
	}

	// The two meta lines — how many failures were left uncounted, and what this result is a
	// summary OF — are held back as a footer rather than written into the body, because the cap
	// below cuts the body and those two lines are the ones a cut result can least afford to lose.
	footer := make([]string, 0, 2)
	switch {
	case noTests:
		b.WriteString("The run found no test to run: use terminal to run this project's own test command.\n")
	case len(blocks) > 0:
		shown := blocks
		if len(shown) > maxCondensedFailures {
			shown = shown[:maxCondensedFailures]
		}
		for _, block := range shown {
			b.WriteString(strings.Join(block, "\n") + "\n")
		}
		if left := len(blocks) - len(shown); left > 0 {
			footer = append(footer, fmt.Sprintf("[… %d more failing test%s]", left, plural(left)))
		}
	case failed:
		for _, line := range headLines(lines, maxFallbackLines) {
			b.WriteString(line + "\n")
		}
	}

	footer = append(footer, fmt.Sprintf("[condensed from %d bytes of output; run `%s` with %s for the full log]",
		len(res.CombinedOutput), display, rerun))
	return capCondensed(b.String(), footer)
}

// tally renders the counts line: the runner's own summary sentence when it prints one, else the
// number of failing tests this condenser recognised. A passing run of a runner that reports no
// counts (go test) has nothing to state, and says nothing rather than inventing a figure.
func (r testRunner) tally(out string, failures int) string {
	if r.summary != nil {
		if s := r.summary(out); s != "" {
			return s
		}
	}
	if failures > 0 {
		return fmt.Sprintf("%d failing test%s", failures, plural(failures))
	}
	return ""
}

// collectFailureBlocks walks the output and returns one block per failing test: the line that
// announces it plus the first maxFailureDetailLines lines the runner INDENTED beneath it, each
// clipped. A block ends at the next failure headline, so a long stack trace cannot swallow the
// next test's name.
//
// Indentation is what separates a failure's own message from the log around it: every supported runner
// indents the assertion it reports under the test that failed, while a line at column 0 is the log
// moving on — the suite's own stdout, a package summary, the next section's rule. Without that
// rule a test that prints while it runs donates its noise to the previous failure's block. A runner
// that prints its failure's message at the margin (unittest) supplies its own rule instead
// (testRunner.failureDetail). Lines before the first headline belong to no block and are dropped; the fallback path is what covers a
// failure that never reached a test at all.
func collectFailureBlocks(runner testRunner, lines []string) [][]string {
	var blocks [][]string
	for _, raw := range lines {
		line := clipLine(raw)
		if runner.failureHead(raw) {
			blocks = append(blocks, []string{line})
			continue
		}
		if len(blocks) == 0 || strings.TrimSpace(line) == "" || !runner.isFailureDetail(line) {
			continue
		}
		last := len(blocks) - 1
		if len(blocks[last]) > maxFailureDetailLines {
			continue
		}
		blocks[last] = append(blocks[last], line)
	}
	return blocks
}

// isIndented reports whether a line is written under something rather than at the log's own
// margin — the test above uses it to tell a failure's detail from the next thing the runner said.
func isIndented(line string) bool {
	return strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")
}

// headLines returns the first n non-blank lines, each clipped — the fallback quotation for a
// failing run whose output carries no recognisable failing test.
func headLines(lines []string, n int) []string {
	head := make([]string, 0, n)
	for _, raw := range lines {
		line := clipLine(raw)
		if strings.TrimSpace(line) == "" {
			continue
		}
		head = append(head, line)
		if len(head) == n {
			break
		}
	}
	return head
}

// clipLine trims a line's carriage return and cuts it to maxCondensedLineBytes, marking the cut
// so the model knows the line continued. ToValidUTF8 drops the partial rune a byte cut can leave.
func clipLine(line string) string {
	line = strings.TrimRight(line, "\r")
	if len(line) <= maxCondensedLineBytes {
		return line
	}
	return strings.ToValidUTF8(line[:maxCondensedLineBytes], "") + "…"
}

// capCondensed enforces the hard cap on the whole result: the footer is reserved room FIRST (it is
// what tells the model how much it is not seeing, so it is the last thing to lose) and the body is
// cut back to a line boundary to fit around it.
func capCondensed(body string, footer []string) string {
	foot := strings.Join(footer, "\n")
	body = strings.TrimRight(body, "\n")
	limit := maxRunTestsResultBytes - len(foot) - 1 // -1 for the newline that joins the two
	if limit < 0 {
		limit = 0
	}
	if len(body) > limit {
		body = clipToLine(body, limit)
	}
	if body == "" {
		return foot
	}
	return body + "\n" + foot
}

// clipToLine cuts s to at most limit bytes, preferring the last complete line so the result never
// ends mid-sentence; a single line longer than the limit is cut where it must be, with any
// partial rune dropped.
func clipToLine(s string, limit int) string {
	s = s[:limit]
	if i := strings.LastIndexByte(s, '\n'); i > 0 {
		return s[:i]
	}
	return strings.ToValidUTF8(s, "")
}

// pytestFailureHead recognises pytest's two ways of announcing a failing test: the short summary
// lines ("FAILED tests/test_x.py::test_y - AssertionError") and the underscore rule that heads
// each failure section.
func pytestFailureHead(line string) bool {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "FAILED ") || strings.HasPrefix(trimmed, "ERROR ") {
		return true
	}
	return strings.HasPrefix(trimmed, "____") && strings.HasSuffix(trimmed, "____")
}

// pytestSummary returns pytest's own tally line ("=== 1 failed, 2 passed in 0.10s ===") with its
// rule of "=" stripped, or "" when the output carries none. The LAST such line is the run's, not
// a per-section header's.
func pytestSummary(out string) string {
	lines := strings.Split(out, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "=") {
			continue
		}
		tally := strings.TrimSpace(strings.Trim(line, "="))
		if strings.Contains(tally, "passed") || strings.Contains(tally, "failed") || strings.Contains(tally, "error") {
			return tally
		}
	}
	return ""
}

// npmFailureHead recognises the failure marks the common JS runners print: jest's "●" block
// heading and "✕" test line, and a TAP "not ok" line — the one node --test's TAP reporter prints,
// which is why nodeTestRunner shares it.
func npmFailureHead(line string) bool {
	trimmed := strings.TrimSpace(line)
	for _, mark := range []string{"●", "✕", "✗", "not ok "} {
		if strings.HasPrefix(trimmed, mark) {
			return true
		}
	}
	return false
}

// npmSummary returns jest's/vitest's own tally line ("Tests: 1 failed, 2 passed, 3 total"), or ""
// when the script behind `npm test` prints none.
func npmSummary(out string) string {
	lines := strings.Split(out, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if strings.HasPrefix(line, "Tests:") {
			return line
		}
	}
	return ""
}

// nodeTapCounts are the tally lines node's TAP reporter ends a run with ("# tests 3"), in the order
// the counts line states them.
var nodeTapCounts = []string{"tests", "pass", "fail"}

// nodeSummary returns node's own TAP tally — its "# tests N", "# pass N" and "# fail N" lines,
// read as "tests 3, pass 2, fail 1" — or "" when the output carries none. The LAST of each is the
// run's.
func nodeSummary(out string) string {
	counts := make(map[string]string, len(nodeTapCounts))
	for _, line := range strings.Split(out, "\n") {
		trimmed := strings.TrimSpace(line)
		for _, key := range nodeTapCounts {
			if count, ok := strings.CutPrefix(trimmed, "# "+key+" "); ok {
				counts[key] = strings.TrimSpace(count)
			}
		}
	}
	tally := make([]string, 0, len(nodeTapCounts))
	for _, key := range nodeTapCounts {
		if count, ok := counts[key]; ok {
			tally = append(tally, key+" "+count)
		}
	}
	return clipLine(strings.Join(tally, ", "))
}

// unittestFailureHead recognises unittest's headline for a failing test: "FAIL: test_x (mod.Case.test_x)"
// for a failed assertion, "ERROR: …" for an exception — or a module that would not import, which
// unittest reports as a failed test of its own. unittest prints both at the margin.
func unittestFailureHead(line string) bool {
	return strings.HasPrefix(line, "FAIL: ") || strings.HasPrefix(line, "ERROR: ")
}

// unittestFailureDetail reports whether a line under a unittest headline is that failure's message:
// unittest prints the traceback's frames indented and the exception — the line saying why — at the
// margin below them, so the margin lines are kept and the frames, the "Traceback" line, the rules
// of "-" and "=", and the run's closing tally are not.
func unittestFailureDetail(line string) bool {
	trimmed := strings.TrimSpace(line)
	switch {
	case isIndented(line), isUnittestRule(trimmed), strings.HasPrefix(trimmed, "Traceback ("):
		return false
	case unittestRanCount(trimmed) >= 0, isUnittestStatus(trimmed):
		return false
	}
	return true
}

// isUnittestRule reports whether a trimmed line is one of the rules of "-" or "=" unittest draws
// between failures and above its tally.
func isUnittestRule(trimmed string) bool {
	return len(trimmed) >= 10 && (strings.Trim(trimmed, "-") == "" || strings.Trim(trimmed, "=") == "")
}

// unittestRanCount returns N from unittest's "Ran N tests in 0.001s" line, or -1 when the trimmed
// line is not one.
func unittestRanCount(trimmed string) int {
	fields := strings.Fields(trimmed)
	if len(fields) < 3 || fields[0] != "Ran" || !strings.HasPrefix(fields[2], "test") {
		return -1
	}
	n, err := strconv.Atoi(fields[1])
	if err != nil || n < 0 {
		return -1
	}
	return n
}

// isUnittestStatus reports whether a trimmed line is unittest's closing status: "OK", "OK (skipped=1)",
// "FAILED (failures=1, errors=2)", or "NO TESTS RAN" (Python 3.12 and later, for a run that found
// nothing).
func isUnittestStatus(trimmed string) bool {
	return trimmed == "OK" || trimmed == "NO TESTS RAN" ||
		strings.HasPrefix(trimmed, "OK (") || strings.HasPrefix(trimmed, "FAILED (")
}

// unittestTally sums the tests every "Ran N tests" line in out reports and gathers the closing
// statuses, in order; ran is false when out carries no such line.
func unittestTally(out string) (tests int, statuses []string, ran bool) {
	for _, line := range strings.Split(out, "\n") {
		trimmed := strings.TrimSpace(line)
		if n := unittestRanCount(trimmed); n >= 0 {
			tests += n
			ran = true
			continue
		}
		if isUnittestStatus(trimmed) {
			statuses = append(statuses, trimmed)
		}
	}
	return tests, statuses, ran
}

// unittestSummary returns unittest's own tally — "Ran 3 tests: FAILED (failures=1)", the counts
// summed and the statuses joined when the call took one run per pattern — or "" when the output
// carries no "Ran" line.
func unittestSummary(out string) string {
	tests, statuses, ran := unittestTally(out)
	if !ran {
		return ""
	}
	tally := fmt.Sprintf("Ran %d test%s", tests, plural(tests))
	if len(statuses) > 0 {
		tally += ": " + strings.Join(statuses, "; ")
	}
	return clipLine(tally)
}

// unittestCollectedNone reports that unittest ran and found nothing: its "Ran" lines sum to zero.
// Before Python 3.12 such a run says "OK" and exits 0; it is still no evidence that anything passes.
func unittestCollectedNone(out string) bool {
	tests, _, ran := unittestTally(out)
	return ran && tests == 0
}

// plural returns the "s" a count needs, so a one-failure result does not read "1 failing tests".
func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

var (
	_ domain.Tool           = (*RunTests)(nil)
	_ domain.SubprocessTool = (*RunTests)(nil)
)
