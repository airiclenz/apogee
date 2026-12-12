package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/subprocess"
)

// writeProject writes a fixture project (paths are slash-separated, relative to the root) into a
// fresh temp dir and returns its root.
func writeProject(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		full := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir for %s: %v", name, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	return root
}

// runTestsCall drives the tool over root with the given arguments, on the real operating system.
func runTestsCall(t *testing.T, root string, args map[string]any) domain.ToolResult {
	t.Helper()
	return runTestsCallOn(t, root, defaultExecHost(), args)
}

// runTestsCallOn is runTestsCall with the host the tool launches through supplied — one carrying
// a fake look or a recording run, so the call neither depends on the test host's PATH nor starts
// a runner.
func runTestsCallOn(t *testing.T, root string, host execHost, args map[string]any) domain.ToolResult {
	t.Helper()
	res, err := newRunTests(root, nil, host).Execute(context.Background(), domain.ToolCall{
		ID: "c1", Tool: "run_tests", Arguments: jsonArgs(t, args),
	})
	if err != nil {
		t.Fatalf("Execute returned a Go error (reserved for cancellation): %v", err)
	}
	return res
}

// TestRunTestsDetectsRunnerByMarkerPrecedence pins ratified call 6: which runner a project gets is
// a fact about its markers, in one fixed order — a polyglot repository must resolve the same way
// every time rather than by whichever marker a directory listing happened to yield first.
func TestRunTestsDetectsRunnerByMarkerPrecedence(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		files map[string]string
		want  string // the runner's name, "" when none should be detected
	}{
		{
			name:  "go.mod selects go test",
			files: map[string]string{"go.mod": "module example.test/x\n\ngo 1.21\n"},
			want:  "go test",
		},
		{
			name:  "pytest.ini selects pytest",
			files: map[string]string{"pytest.ini": "[pytest]\n"},
			want:  "pytest",
		},
		{
			name:  "pyproject with a pytest section selects pytest",
			files: map[string]string{"pyproject.toml": "[project]\nname = \"x\"\n\n[tool.pytest.ini_options]\ntestpaths = [\"tests\"]\n"},
			want:  "pytest",
		},
		{
			name:  "pyproject without pytest config selects nothing",
			files: map[string]string{"pyproject.toml": "[project]\nname = \"x\"\n"},
			want:  "",
		},
		{
			name:  "package.json with a test script selects npm test",
			files: map[string]string{"package.json": `{"name":"x","scripts":{"test":"jest"}}`},
			want:  "npm test",
		},
		{
			name:  "package.json without a test script selects nothing",
			files: map[string]string{"package.json": `{"name":"x","scripts":{"build":"tsc"}}`},
			want:  "",
		},
		{
			name: "go.mod outranks package.json",
			files: map[string]string{
				"go.mod":       "module example.test/x\n\ngo 1.21\n",
				"package.json": `{"name":"x","scripts":{"test":"jest"}}`,
			},
			want: "go test",
		},
		{
			name: "pytest outranks package.json",
			files: map[string]string{
				"pytest.ini":   "[pytest]\n",
				"package.json": `{"name":"x","scripts":{"test":"jest"}}`,
			},
			want: "pytest",
		},
		{
			name:  "an unmarked project selects nothing",
			files: map[string]string{"README.md": "no tests here\n"},
			want:  "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runner, markerDir, _, ok := detectTestRunner(writeProject(t, tc.files), "")
			if !ok {
				if tc.want != "" {
					t.Fatalf("no runner detected, want %q", tc.want)
				}
				return
			}
			if tc.want == "" {
				t.Fatalf("detected %q, want no runner", runner.name)
			}
			if runner.name != tc.want {
				t.Errorf("detected %q, want %q", runner.name, tc.want)
			}
			if markerDir != "" {
				t.Errorf("marker directory = %q, want the root (\"\")", markerDir)
			}
		})
	}
}

// TestRunTestsDetectionWalksUpFromStart pins the search itself: it starts at the given directory,
// climbs to the workspace root and stops at the FIRST directory holding any marker — so the nearest
// project wins even over a higher-precedence marker further up — and it never looks below where it
// started. searched is every directory probed, nearest first, "" naming the root.
func TestRunTestsDetectionWalksUpFromStart(t *testing.T) {
	t.Parallel()

	const goMod = "module example.test/x\n\ngo 1.21\n"
	const npmPkg = `{"name":"x","scripts":{"test":"jest"}}`

	cases := []struct {
		name         string
		files        map[string]string
		start        string
		wantRunner   string // "" when none should be detected
		wantDir      string
		wantSearched []string
	}{
		{
			name:         "a marker at start is found there",
			files:        map[string]string{"sub/proj/go.mod": goMod},
			start:        "sub/proj",
			wantRunner:   "go test",
			wantDir:      "sub/proj",
			wantSearched: []string{"sub/proj"},
		},
		{
			name:         "a marker two levels up is reached from below",
			files:        map[string]string{"a/b/pytest.ini": "[pytest]\n", "a/b/c/d/test_y.py": ""},
			start:        "a/b/c/d",
			wantRunner:   "pytest",
			wantDir:      "a/b",
			wantSearched: []string{"a/b/c/d", "a/b/c", "a/b"},
		},
		{
			name:         "the nearest marker outranks a higher-precedence one above it",
			files:        map[string]string{"go.mod": goMod, "web/package.json": npmPkg},
			start:        "web",
			wantRunner:   "npm test",
			wantDir:      "web",
			wantSearched: []string{"web"},
		},
		{
			name:         "a root marker is reached from a marker-less subtree",
			files:        map[string]string{"go.mod": goMod, "internal/x/a.go": "package x\n"},
			start:        "internal/x",
			wantRunner:   "go test",
			wantDir:      "",
			wantSearched: []string{"internal/x", "internal", ""},
		},
		{
			name:         "a marker below start is never found",
			files:        map[string]string{"sub/go.mod": goMod},
			start:        "",
			wantSearched: []string{""},
		},
		{
			name:         "nothing at or above start detects nothing",
			files:        map[string]string{"a/b/README.md": "no tests\n"},
			start:        "a/b",
			wantSearched: []string{"a/b", "a", ""},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runner, markerDir, searched, ok := detectTestRunner(writeProject(t, tc.files), tc.start)
			if ok != (tc.wantRunner != "") {
				t.Fatalf("detected = %v (%q), want a runner: %v", ok, runner.name, tc.wantRunner != "")
			}
			if ok && runner.name != tc.wantRunner {
				t.Errorf("detected %q, want %q", runner.name, tc.wantRunner)
			}
			if markerDir != tc.wantDir {
				t.Errorf("marker directory = %q, want %q", markerDir, tc.wantDir)
			}
			if !slices.Equal(searched, tc.wantSearched) {
				t.Errorf("searched = %q, want %q", searched, tc.wantSearched)
			}
		})
	}
}

// TestRunTestsRunsFromTheMarkerDirectory pins what the model's path does to the launch: the runner
// starts in the directory holding the nearest marker at or above path, and is handed path relative
// to that directory — so a nested module is built as itself, and a root-marked project with a
// marker-less path launches exactly as it always has.
func TestRunTestsRunsFromTheMarkerDirectory(t *testing.T) {
	t.Parallel()

	const goMod = "module example.test/x\n\ngo 1.21\n"

	cases := []struct {
		name     string
		files    map[string]string
		path     string
		wantDir  string // workspace-relative slash path, "" for the root
		wantArgv []string
	}{
		{
			name:     "a nested go.mod at path runs the whole nested module",
			files:    map[string]string{"go.mod": goMod, "sub/proj/go.mod": goMod},
			path:     "sub/proj",
			wantDir:  "sub/proj",
			wantArgv: []string{"test", "./..."},
		},
		{
			name:     "a path below the nested module is its package pattern",
			files:    map[string]string{"sub/proj/go.mod": goMod, "sub/proj/pkg/a.go": "package pkg\n"},
			path:     "sub/proj/pkg",
			wantDir:  "sub/proj",
			wantArgv: []string{"test", "./pkg/..."},
		},
		{
			name:     "a file path is positional relative to the marker directory",
			files:    map[string]string{"py/pytest.ini": "[pytest]\n", "py/tests/test_x.py": ""},
			path:     "py/tests/test_x.py",
			wantDir:  "py",
			wantArgv: []string{"tests/test_x.py"},
		},
		{
			name:     "a pytest.ini two levels below the root is reached from deeper",
			files:    map[string]string{"a/b/pytest.ini": "[pytest]\n", "a/b/c/d/test_y.py": ""},
			path:     "a/b/c/d",
			wantDir:  "a/b",
			wantArgv: []string{"c/d"},
		},
		{
			name:     "an npm marker runs its script from its own directory",
			files:    map[string]string{"web/package.json": `{"name":"x","scripts":{"test":"jest"}}`, "web/src/x.js": ""},
			path:     "web/src",
			wantDir:  "web",
			wantArgv: []string{"test", "--", "src"},
		},
		{
			name:     "a root-only marker keeps the root and today's argv",
			files:    map[string]string{"go.mod": goMod, "internal/x/a.go": "package x\n"},
			path:     "internal/x",
			wantDir:  "",
			wantArgv: []string{"test", "./internal/x/..."},
		},
		{
			name:     "a go file path runs that file's package alone",
			files:    map[string]string{"go.mod": goMod, "internal/foo/foo_test.go": "package foo\n"},
			path:     "internal/foo/foo_test.go",
			wantDir:  "",
			wantArgv: []string{"test", "./internal/foo"},
		},
		{
			name:     "a go file at the module root runs the root package, not the module",
			files:    map[string]string{"go.mod": goMod, "foo_test.go": "package x\n"},
			path:     "foo_test.go",
			wantDir:  "",
			wantArgv: []string{"test", "."},
		},
		{
			name:     "a go file beside a nested go.mod runs that module's root package",
			files:    map[string]string{"sub/proj/go.mod": goMod, "sub/proj/foo_test.go": "package x\n"},
			path:     "sub/proj/foo_test.go",
			wantDir:  "sub/proj",
			wantArgv: []string{"test", "."},
		},
		{
			name:     "a jest file path stays the file",
			files:    map[string]string{"web/package.json": `{"name":"x","scripts":{"test":"jest"}}`, "web/src/x.test.js": ""},
			path:     "web/src/x.test.js",
			wantDir:  "web",
			wantArgv: []string{"test", "--", "src/x.test.js"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			program := filepath.Join(t.TempDir(), "runner")
			h, captured := capturedRunHost(t)
			h.look = fakeLook(true, program)

			root := writeProject(t, tc.files)
			res := runTestsCallOn(t, root, h, map[string]any{"path": tc.path})

			if len(captured.Argv) == 0 {
				t.Fatalf("no spec reached the host's run: %q", res.Content)
			}
			if want := filepath.Join(root, filepath.FromSlash(tc.wantDir)); captured.Dir != want {
				t.Errorf("spec.Dir = %q, want %q", captured.Dir, want)
			}
			if got := captured.Argv[1:]; !slices.Equal(got, tc.wantArgv) {
				t.Errorf("argv after the program = %q, want %q", got, tc.wantArgv)
			}
		})
	}
}

// TestRunTestsRunsNodeOnMarkerlessTestFiles pins the second pass: a walk that reaches the root with
// no marker runs `node --test` from the start directory, handed exactly the test files it matched
// there — never a bare directory, a glob, or no argument (node would then recurse below its cwd) —
// while a marker anywhere on the walk still beats test files nearer.
func TestRunTestsRunsNodeOnMarkerlessTestFiles(t *testing.T) {
	t.Parallel()

	tap := []string{"--test", "--test-reporter=tap"}
	cases := []struct {
		name     string
		files    map[string]string
		path     string
		filter   string
		wantDir  string // workspace-relative slash path, "" for the root
		wantArgv []string
	}{
		{
			name:     "a *.test.js file is detected",
			files:    map[string]string{"a.test.js": ""},
			wantArgv: append(slices.Clone(tap), "a.test.js"),
		},
		{
			name:     "a *.test.mjs file is detected",
			files:    map[string]string{"a.test.mjs": ""},
			wantArgv: append(slices.Clone(tap), "a.test.mjs"),
		},
		{
			name:     "a *_test.js file is detected",
			files:    map[string]string{"a_test.js": ""},
			wantArgv: append(slices.Clone(tap), "a_test.js"),
		},
		{
			name:     "a .js file in test/ is detected",
			files:    map[string]string{"test/a.js": ""},
			wantArgv: append(slices.Clone(tap), "test/a.js"),
		},
		{
			name: "every match is handed by name, nothing nested or non-test",
			files: map[string]string{
				"b.test.js": "", "a_test.js": "", "c.test.mjs": "", "test/d.js": "", "test/notes.md": "",
				"plain.js": "", "sub/b.test.js": "", "test/unit/e.js": "", "-x.test.js": "",
			},
			wantArgv: append(slices.Clone(tap), "a_test.js", "b.test.js", "c.test.mjs", "test/d.js"),
		},
		{
			name:     "a directory target runs from that directory on its files",
			files:    map[string]string{"web/a.test.js": "", "web/lib.js": "", "b.test.js": ""},
			path:     "web",
			wantDir:  "web",
			wantArgv: append(slices.Clone(tap), "a.test.js"),
		},
		{
			name:     "a test/ directory target takes its .js files",
			files:    map[string]string{"test/a.js": "", "test/b.js": ""},
			path:     "test",
			wantDir:  "test",
			wantArgv: append(slices.Clone(tap), "a.js", "b.js"),
		},
		{
			name:     "a file target that matches runs alone",
			files:    map[string]string{"web/a.test.js": "", "web/b.test.js": ""},
			path:     "web/a.test.js",
			wantDir:  "web",
			wantArgv: append(slices.Clone(tap), "a.test.js"),
		},
		{
			name:     "a filter maps to --test-name-pattern",
			files:    map[string]string{"a.test.js": ""},
			filter:   "adds",
			wantArgv: append(slices.Clone(tap), "--test-name-pattern=adds", "a.test.js"),
		},
		{
			name:     "a package.json with no test script and no framework is no obstacle",
			files:    map[string]string{"package.json": `{"name":"x","devDependencies":{"typescript":"5"}}`, "a.test.js": ""},
			wantArgv: append(slices.Clone(tap), "a.test.js"),
		},
		{
			name:     "a marker above beats test files nearer",
			files:    map[string]string{"web/package.json": `{"name":"x","scripts":{"test":"jest"}}`, "web/src/x.test.js": ""},
			path:     "web/src/x.test.js",
			wantDir:  "web",
			wantArgv: []string{"test", "--", "src/x.test.js"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			program := filepath.Join(t.TempDir(), "runner")
			h, captured := capturedRunHost(t)
			h.look = fakeLook(true, program)
			args := map[string]any{}
			if tc.path != "" {
				args["path"] = tc.path
			}
			if tc.filter != "" {
				args["filter"] = tc.filter
			}

			root := writeProject(t, tc.files)
			res := runTestsCallOn(t, root, h, args)

			if len(captured.Argv) == 0 {
				t.Fatalf("no spec reached the host's run: %q", res.Content)
			}
			if want := filepath.Join(root, filepath.FromSlash(tc.wantDir)); captured.Dir != want {
				t.Errorf("spec.Dir = %q, want %q", captured.Dir, want)
			}
			if got := captured.Argv[1:]; !slices.Equal(got, tc.wantArgv) {
				t.Errorf("argv after the program = %q, want %q", got, tc.wantArgv)
			}
		})
	}
}

// TestRunTestsSecondPassKeepsTheRefusal pins where the second pass declines: it inspects the start
// directory alone, runs a file target only when that file is itself a test file, and stands aside
// for a suite on jest, vitest or mocha — whose files lean on that runner and fail under node's.
func TestRunTestsSecondPassKeepsTheRefusal(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		files map[string]string
		path  string
	}{
		{
			name:  "a non-test file target beside test files",
			files: map[string]string{"notes.py": "", "x.test.js": ""},
			path:  "notes.py",
		},
		{
			name:  "test files only in a directory above the start",
			files: map[string]string{"x.test.js": "", "sub/README.md": ""},
			path:  "sub",
		},
		{
			name:  "test files only below the start",
			files: map[string]string{"sub/x.test.js": ""},
		},
		{
			name:  "a package.json beside them depending on jest",
			files: map[string]string{"package.json": `{"devDependencies":{"jest":"29"}}`, "x.test.js": ""},
		},
		{
			name:  "a package.json one searched directory up depending on vitest",
			files: map[string]string{"package.json": `{"dependencies":{"vitest":"1"}}`, "web/x.test.js": ""},
			path:  "web",
		},
		{
			name:  "a package.json configuring mocha",
			files: map[string]string{"package.json": `{"mocha":{"spec":"test"}}`, "test/a.js": ""},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, captured := capturedRunHost(t)
			h.look = fakeLook(true, filepath.Join(t.TempDir(), "runner"))
			var args map[string]any
			if tc.path != "" {
				args = map[string]any{"path": tc.path}
			}

			res := runTestsCallOn(t, writeProject(t, tc.files), h, args)

			if len(captured.Argv) != 0 {
				t.Fatalf("no runner may start, got argv %q", captured.Argv)
			}
			if !res.IsError || !strings.HasPrefix(res.Content, "no test runner detected in ") {
				t.Errorf("want the no-runner refusal, got %q", res.Content)
			}
		})
	}
}

// TestRunTestsMissingNodeNamesTheTestFiles pins the second pass's degradation: a missing node is
// reported as the test files having selected it, never as markers the project does not have.
func TestRunTestsMissingNodeNamesTheTestFiles(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{"web/a.test.js": ""})

	res := runTestsCallOn(t, root, fakeLookHost(false, ""), map[string]any{"path": "web"})

	want := `node --test not available: the test files found in web select node --test, but no "node" executable was found on PATH`
	if !res.IsError || res.Content != want {
		t.Errorf("unavailable result = %q (error %v), want %q", res.Content, res.IsError, want)
	}
}

// pythonLook is a PATH lookup that finds exactly the named programs, each at its own absolute path
// outside any workspace, and nothing else — the per-name answer fakeLook cannot give, so a test can
// leave pytest off PATH while python3 is on it.
func pythonLook(t *testing.T, names ...string) func(string) (string, error) {
	t.Helper()
	dir := t.TempDir()
	return func(name string) (string, error) {
		if slices.Contains(names, name) {
			return filepath.Join(dir, name), nil
		}
		return "", exec.ErrNotFound
	}
}

// recordingRunHost returns the real host with its run recording every spec it is handed — the
// interpreter version probe included — and answering each with answer(spec).
func recordingRunHost(t *testing.T, answer func(subprocess.SubprocessSpec) subprocess.SubprocessResult) (execHost, *[]subprocess.SubprocessSpec) {
	t.Helper()
	h := defaultExecHost()
	var specs []subprocess.SubprocessSpec
	var mu sync.Mutex
	h.run = func(_ context.Context, spec subprocess.SubprocessSpec) (subprocess.SubprocessResult, error) {
		mu.Lock()
		defer mu.Unlock()
		specs = append(specs, spec)
		return answer(spec), nil
	}
	return h, &specs
}

// testRuns returns the specs a recording host saw that are not interpreter version probes — the
// test runs themselves, in order.
func testRuns(specs []subprocess.SubprocessSpec) []subprocess.SubprocessSpec {
	var runs []subprocess.SubprocessSpec
	for _, spec := range specs {
		if !isPythonVersionProbe(spec) {
			runs = append(runs, spec)
		}
	}
	return runs
}

// TestRunTestsRunsPythonOnMarkerlessTestFiles pins the Python half of the second pass: with no marker
// up to the root, test_*.py and *_test.py files in the start directory run under pytest, handed by
// name, when pytest is on PATH — and otherwise under `<python> -m unittest discover`, whose one -p
// pattern is picked from the files seen (a file target is its own pattern; both naming shapes get one
// run each), with the interpreter from python_exec's select-and-probe step.
func TestRunTestsRunsPythonOnMarkerlessTestFiles(t *testing.T) {
	t.Parallel()

	unittest := func(extra ...string) []string { return append([]string{"-m", "unittest", "discover"}, extra...) }
	cases := []struct {
		name      string
		files     map[string]string
		path      string
		filter    string
		onPath    []string
		failProbe string // the interpreter whose version probe exits non-zero
		wantDir   string
		wantProg  string // the program each run launches, by name
		wantRuns  [][]string
	}{
		{
			name:     "a pytest config above beats test files nearer",
			files:    map[string]string{"a/b/pytest.ini": "", "a/b/c/d/test_y.py": ""},
			path:     "a/b/c/d",
			onPath:   []string{"pytest", "python3"},
			wantDir:  "a/b",
			wantProg: "pytest",
			wantRuns: [][]string{{"c/d"}},
		},
		{
			name:     "test_*.py files run under pytest by name",
			files:    map[string]string{"test_b.py": "", "test_a.py": "", "conftest.py": "", "helpers.py": "", "sub/test_c.py": ""},
			onPath:   []string{"pytest", "python3"},
			wantProg: "pytest",
			wantRuns: [][]string{{"test_a.py", "test_b.py"}},
		},
		{
			name:     "*_test.py files run under pytest, filtered with -k",
			files:    map[string]string{"web/a_test.py": ""},
			path:     "web",
			filter:   "adds",
			onPath:   []string{"pytest", "python3"},
			wantDir:  "web",
			wantProg: "pytest",
			wantRuns: [][]string{{"-k", "adds", "a_test.py"}},
		},
		{
			name:     "with no pytest, test_*.py files run under unittest with test*.py",
			files:    map[string]string{"test_a.py": "", "conftest.py": ""},
			onPath:   []string{"python3"},
			wantProg: "python3",
			wantRuns: [][]string{unittest("-s", ".", "-p", "test*.py")},
		},
		{
			name:     "with no pytest, *_test.py files run under unittest with *_test.py and -k",
			files:    map[string]string{"web/a_test.py": ""},
			path:     "web",
			filter:   "adds",
			onPath:   []string{"python3"},
			wantDir:  "web",
			wantProg: "python3",
			wantRuns: [][]string{unittest("-k", "adds", "-s", ".", "-p", "*_test.py")},
		},
		{
			name:     "both naming shapes get one unittest run per pattern",
			files:    map[string]string{"test_a.py": "", "b_test.py": ""},
			onPath:   []string{"python3"},
			wantProg: "python3",
			wantRuns: [][]string{unittest("-s", ".", "-p", "test*.py"), unittest("-s", ".", "-p", "*_test.py")},
		},
		{
			name:     "a file target is its own -p pattern",
			files:    map[string]string{"web/test_a.py": "", "web/test_b.py": ""},
			path:     "web/test_b.py",
			onPath:   []string{"python3"},
			wantDir:  "web",
			wantProg: "python3",
			wantRuns: [][]string{unittest("-s", ".", "-p", "test_b.py")},
		},
		{
			name:     "a file target runs alone under pytest too",
			files:    map[string]string{"test_a.py": "", "test_b.py": ""},
			path:     "test_a.py",
			onPath:   []string{"pytest"},
			wantProg: "pytest",
			wantRuns: [][]string{{"test_a.py"}},
		},
		{
			name:      "an interpreter whose probe fails is skipped for the next",
			files:     map[string]string{"test_a.py": ""},
			onPath:    []string{"python3", "python"},
			failProbe: "python3",
			wantProg:  "python",
			wantRuns:  [][]string{unittest("-s", ".", "-p", "test*.py")},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, specs := recordingRunHost(t, func(spec subprocess.SubprocessSpec) subprocess.SubprocessResult {
				if isPythonVersionProbe(spec) && filepath.Base(spec.Argv[0]) == tc.failProbe {
					return failedProbeAnswer
				}
				if isPythonVersionProbe(spec) {
					return pythonVersionAnswer(3, 12)
				}
				return subprocess.SubprocessResult{}
			})
			h.look = pythonLook(t, tc.onPath...)
			args := map[string]any{}
			if tc.path != "" {
				args["path"] = tc.path
			}
			if tc.filter != "" {
				args["filter"] = tc.filter
			}

			root := writeProject(t, tc.files)
			res := runTestsCallOn(t, root, h, args)

			runs := testRuns(*specs)
			if len(runs) != len(tc.wantRuns) {
				t.Fatalf("got %d runs, want %d: %q", len(runs), len(tc.wantRuns), res.Content)
			}
			for i, run := range runs {
				if got := filepath.Base(run.Argv[0]); got != tc.wantProg {
					t.Errorf("run %d launches %q, want %q", i, got, tc.wantProg)
				}
				if want := filepath.Join(root, filepath.FromSlash(tc.wantDir)); run.Dir != want {
					t.Errorf("run %d spec.Dir = %q, want %q", i, run.Dir, want)
				}
				if got := run.Argv[1:]; !slices.Equal(got, tc.wantRuns[i]) {
					t.Errorf("run %d argv after the program = %q, want %q", i, got, tc.wantRuns[i])
				}
			}
		})
	}
}

// TestRunTestsUnittestFooterQuotesThePattern pins the rerun the closing note names for a unittest
// run: the -p pattern is a glob, so it is quoted for the platform shell — pasted bare, the shell would
// expand it against the directory before unittest ever saw it — and the two runs of a directory with
// both naming shapes are both named, their results joined under one summed tally.
func TestRunTestsUnittestFooterQuotesThePattern(t *testing.T) {
	t.Parallel()
	h, _ := recordingRunHost(t, func(spec subprocess.SubprocessSpec) subprocess.SubprocessResult {
		if isPythonVersionProbe(spec) {
			return pythonVersionAnswer(3, 12)
		}
		return subprocess.SubprocessResult{CombinedOutput: "..\n----------------------------------------------------------------------\nRan 2 tests in 0.001s\n\nOK\n"}
	})
	h.look = pythonLook(t, "python3")

	res := runTestsCallOn(t, writeProject(t, map[string]string{"test_a.py": "", "b_test.py": ""}), h, nil)

	quote := h.shell.Quote
	wantCommand := "python3 -m unittest discover -s . -p " + quote("test*.py") + "; python3 -m unittest discover -s . -p " + quote("*_test.py")
	if res.IsError {
		t.Fatalf("two passing runs must pass: %q", res.Content)
	}
	if want := "run `" + wantCommand + "` with terminal for the full log]"; !strings.HasSuffix(res.Content, want) {
		t.Errorf("closing note = %q, want it to end %q", res.Content, want)
	}
	if !strings.Contains(res.Content, "Ran 4 tests: OK; OK") {
		t.Errorf("the joined runs' tally must be summed: %q", res.Content)
	}
}

// TestRunTestsUnittestRunCollectingNothingIsNotAPass pins that a unittest run reporting no tests —
// "Ran 0 tests … OK" with exit 0 before Python 3.12, "NO TESTS RAN" with exit 5 from it on — is no
// evidence the suite passes: the result says no tests were collected and points at terminal.
func TestRunTestsUnittestRunCollectingNothingIsNotAPass(t *testing.T) {
	t.Parallel()

	for name, ran := range map[string]subprocess.SubprocessResult{
		"OK with exit 0":       {CombinedOutput: "\n----------------------------------------------------------------------\nRan 0 tests in 0.000s\n\nOK\n"},
		"NO TESTS RAN, exit 5": {CombinedOutput: "\n----------------------------------------------------------------------\nRan 0 tests in 0.000s\n\nNO TESTS RAN\n", ExitCode: 5},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, _ := recordingRunHost(t, func(spec subprocess.SubprocessSpec) subprocess.SubprocessResult {
				if isPythonVersionProbe(spec) {
					return pythonVersionAnswer(3, 12)
				}
				return ran
			})
			h.look = pythonLook(t, "python3")

			res := runTestsCallOn(t, writeProject(t, map[string]string{"test_a.py": ""}), h, nil)

			if !res.IsError {
				t.Errorf("a run that collected no tests must not pass: %q", res.Content)
			}
			if want := "NO TESTS (python -m unittest) — no tests were collected\n"; !strings.HasPrefix(res.Content, want) {
				t.Errorf("result = %q, want it to start %q", res.Content, want)
			}
			if !strings.Contains(res.Content, "use terminal to run this project's own test command") {
				t.Errorf("the result must point at terminal: %q", res.Content)
			}
		})
	}
}

// TestRunTestsUnittestSkipsConftest runs the unittest fallback on a real interpreter: a conftest.py
// beside the tests imports pytest, which is absent here by construction, so a -p pattern that matched
// it would turn a passing suite into an import error.
func TestRunTestsUnittestSkipsConftest(t *testing.T) {
	t.Parallel()
	realPython(t)
	h := defaultExecHost()
	h.look = func(name string) (string, error) {
		if name == "pytest" {
			return "", exec.ErrNotFound
		}
		return exec.LookPath(name)
	}
	root := writeProject(t, map[string]string{
		"conftest.py": "import pytest_is_not_installed_here\n",
		"test_a.py":   "import unittest\n\nclass T(unittest.TestCase):\n    def test_ok(self):\n        self.assertEqual(1, 1)\n",
	})

	res := runTestsCallOn(t, root, h, nil)

	if res.IsError || !strings.HasPrefix(res.Content, "PASS (python -m unittest)\nRan 1 test: OK") {
		t.Errorf("the suite must pass without importing conftest.py: %q", res.Content)
	}
}

// TestRunTestsPythonDegradesGracefully pins the Python second pass's unavailable and refused results:
// the fall-through runs from pytest to unittest only, so pytest and every interpreter missing — or
// every interpreter failing its probe — reports unittest not available, naming the test files that
// selected it; and a runner the model can write is refused as itself, never fallen through.
func TestRunTestsPythonDegradesGracefully(t *testing.T) {
	t.Parallel()

	const unavailable = `python -m unittest not available: the test files found in web select python -m unittest, ` +
		`but no usable Python interpreter was found on PATH (looked for python3, python)`
	t.Run("pytest and python both missing", func(t *testing.T) {
		t.Parallel()
		root := writeProject(t, map[string]string{"web/test_a.py": ""})
		res := runTestsCallOn(t, root, fakeLookHost(false, ""), map[string]any{"path": "web"})
		if !res.IsError || res.Content != unavailable {
			t.Errorf("result = %q (error %v), want %q", res.Content, res.IsError, unavailable)
		}
	})
	t.Run("every interpreter fails its probe", func(t *testing.T) {
		t.Parallel()
		h, specs := recordingRunHost(t, func(subprocess.SubprocessSpec) subprocess.SubprocessResult { return failedProbeAnswer })
		h.look = pythonLook(t, "python3", "python")
		res := runTestsCallOn(t, writeProject(t, map[string]string{"web/test_a.py": ""}), h, map[string]any{"path": "web"})
		if !res.IsError || res.Content != unavailable {
			t.Errorf("result = %q (error %v), want %q", res.Content, res.IsError, unavailable)
		}
		if runs := testRuns(*specs); len(runs) != 0 {
			t.Errorf("no test run may start, got %q", runs[0].Argv)
		}
	})
	t.Run("a pytest inside the workspace is refused, not fallen through", func(t *testing.T) {
		t.Parallel()
		root := writeProject(t, map[string]string{"test_a.py": "", ".venv/bin/pytest": ""})
		h, specs := recordingRunHost(t, func(subprocess.SubprocessSpec) subprocess.SubprocessResult { return subprocess.SubprocessResult{} })
		h.look = func(name string) (string, error) {
			if name == "pytest" {
				return filepath.Join(root, ".venv", "bin", "pytest"), nil
			}
			return pythonLook(t, "python3")(name)
		}
		res := runTestsCallOn(t, root, h, nil)
		if !res.IsError || strings.Contains(res.Content, "not available") || !strings.Contains(res.Content, ".venv") {
			t.Errorf("want the fence's refusal naming the planted pytest, got %q", res.Content)
		}
		if len(*specs) != 0 {
			t.Errorf("nothing may run, got %q", (*specs)[0].Argv)
		}
	})
}

// TestRunTestsRefusalSuggestsACommandForTheFilesItSees pins the refusal's closing sentence when the
// start directory holds test files the second pass would not run: a file target that is not one of
// them, or a JavaScript suite on jest, vitest or mocha. The model is handed the terminal command for
// those files — with the workdir it needs — instead of only "run this project's own test command".
func TestRunTestsRefusalSuggestsACommandForTheFilesItSees(t *testing.T) {
	t.Parallel()

	quote := defaultExecHost().shell.Quote
	cases := []struct {
		name  string
		files map[string]string
		path  string
		want  string
	}{
		{
			name:  "a non-test file target beside Python test files",
			files: map[string]string{"notes.py": "", "test_a.py": ""},
			path:  "notes.py",
			want:  "Use terminal to run the test files in the workspace root: `python3 -m unittest discover -s . -p " + quote("test*.py") + "`.",
		},
		{
			name:  "a non-test file target beside JavaScript test files",
			files: map[string]string{"web/notes.js": "", "web/a.test.js": ""},
			path:  "web/notes.js",
			want:  "Use terminal to run the test files in web: `node --test --test-reporter=tap a.test.js` (workdir web).",
		},
		{
			name:  "a jest suite one searched directory up",
			files: map[string]string{"package.json": `{"devDependencies":{"jest":"29"}}`, "web/a.test.js": ""},
			path:  "web",
			want:  "Use terminal to run the test files in web: `npx jest a.test.js` (workdir web).",
		},
		{
			name:  "a vitest suite",
			files: map[string]string{"package.json": `{"dependencies":{"vitest":"1"}}`, "a.test.js": "", "b.test.js": ""},
			want:  "Use terminal to run the test files in the workspace root: `npx vitest run a.test.js b.test.js`.",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, captured := capturedRunHost(t)
			h.look = fakeLook(true, filepath.Join(t.TempDir(), "runner"))
			var args map[string]any
			if tc.path != "" {
				args = map[string]any{"path": tc.path}
			}

			res := runTestsCallOn(t, writeProject(t, tc.files), h, args)

			if len(captured.Argv) != 0 {
				t.Fatalf("no runner may start, got argv %q", captured.Argv)
			}
			if !res.IsError || !strings.HasPrefix(res.Content, "no test runner detected in ") || !strings.HasSuffix(res.Content, ". "+tc.want) {
				t.Errorf("refusal =\n%q\nwant it to end\n%q", res.Content, tc.want)
			}
		})
	}
}

// TestRunTestsRefusesABadPathBeforeDetection pins the order: detection starts FROM the path, so a
// path that is not there is refused as itself — never reported as a project with no runner, which
// would send the model looking for a marker instead of fixing its path.
func TestRunTestsRefusesABadPathBeforeDetection(t *testing.T) {
	t.Parallel()

	res := runTestsCall(t, writeProject(t, map[string]string{"README.md": "no tests here\n"}), map[string]any{"path": "nope"})
	if !res.IsError {
		t.Fatalf("a missing path must be refused: %q", res.Content)
	}
	if !strings.Contains(res.Content, "path not found") {
		t.Errorf("refusal should say %q: %q", "path not found", res.Content)
	}
	if strings.Contains(res.Content, "no test runner detected") {
		t.Errorf("a bad path must be refused before detection runs: %q", res.Content)
	}
}

// TestRunTestsFullLogHintNamesTheMarkerWorkdir pins the rerun the closing note suggests: a runner
// that ran from a nested marker directory is only reproducible from there, so the note names that
// terminal workdir; a root run keeps the note it has always had.
func TestRunTestsFullLogHintNamesTheMarkerWorkdir(t *testing.T) {
	t.Parallel()

	const goMod = "module example.test/x\n\ngo 1.21\n"

	cases := []struct {
		name  string
		files map[string]string
		path  string
		want  string
	}{
		{
			name:  "a nested run names its workdir",
			files: map[string]string{"sub/proj/go.mod": goMod},
			path:  "sub/proj",
			want:  "[condensed from 0 bytes of output; run `go test ./...` with terminal (workdir sub/proj) for the full log]",
		},
		{
			name:  "a root run keeps today's note",
			files: map[string]string{"go.mod": goMod},
			path:  "",
			want:  "[condensed from 0 bytes of output; run `go test ./...` with terminal for the full log]",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			program := filepath.Join(t.TempDir(), "go")
			h, _ := capturedRunHost(t)
			h.look = fakeLook(true, program)

			res := runTestsCallOn(t, writeProject(t, tc.files), h, map[string]any{"path": tc.path})

			if !strings.HasSuffix(res.Content, tc.want) {
				t.Errorf("closing note = %q, want it to end %q", res.Content, tc.want)
			}
		})
	}
}

// TestRunTestsNoMarkerIsAnErrorNamingTheMarkers pins the whole no-marker result for each shape of
// walk: the model is told what was looked for, in which directories (nearest first, the root
// spelled out — a miss that does not say where it looked reads as "nothing anywhere"), and where
// to go instead, so an unmarked project is an actionable answer rather than a dead end it retries.
func TestRunTestsNoMarkerIsAnErrorNamingTheMarkers(t *testing.T) {
	t.Parallel()

	lookedFor := func(start string) string {
		return ": looked for go.mod (go test); " +
			"pytest.ini, or a pyproject.toml carrying a [tool.pytest…] section (pytest); " +
			`package.json with a "test" script (npm test); and, in ` + start + " itself, " +
			"JavaScript test files named *.test.js, *.test.mjs or *_test.js, or .js files in test/, " +
			"when no package.json names jest, vitest or mocha (node --test); " +
			"Python test files named test_*.py or *_test.py (pytest, else python -m unittest). " +
			"Use terminal to run this project's own test command."
	}
	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{
			name: "a nested path two levels down names both levels and the root",
			args: map[string]any{"path": "a/b"},
			want: "no test runner detected in a/b, a, and the workspace root" + lookedFor("a/b"),
		},
		{
			name: "a one-directory path names it and the root",
			args: map[string]any{"path": "sub"},
			want: "no test runner detected in sub and the workspace root" + lookedFor("sub"),
		},
		{
			name: "no path names only the root",
			args: nil,
			want: "no test runner detected in the workspace root" + lookedFor("the workspace root"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root := writeProject(t, map[string]string{
				"Makefile":      "test:\n\t./run.sh\n",
				"a/b/README.md": "no tests here\n",
				"sub/README.md": "no tests here\n",
			})

			res := runTestsCall(t, root, tc.args)

			if !res.IsError {
				t.Fatalf("a walk that finds no marker must be an error result: %q", res.Content)
			}
			if res.Content != tc.want {
				t.Errorf("refusal =\n%q\nwant\n%q", res.Content, tc.want)
			}
		})
	}
}

// TestRunTestsCommandConstructionPerRunner pins the filter and subtree mapping for all three
// runners without needing any of them installed — the argv IS the mapping, and a wrong flag would
// otherwise only surface on a host that happens to have pytest or npm.
func TestRunTestsCommandConstructionPerRunner(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		runner testRunner
		target testTarget
		filter string
		want   []string
	}{
		{name: "go: whole module", runner: goTestRunner, want: []string{"test", "./..."}},
		{
			name: "go: subtree carries its own subpackages", runner: goTestRunner,
			target: testTarget{path: "internal/tools"}, want: []string{"test", "./internal/tools/..."},
		},
		{
			name: "go: a file is its own package directory alone", runner: goTestRunner,
			target: testTarget{path: "internal/foo/foo_test.go", isFile: true},
			want:   []string{"test", "./internal/foo"},
		},
		{
			name: "go: a file in the marker directory is the package there", runner: goTestRunner,
			target: testTarget{path: "foo_test.go", isFile: true}, want: []string{"test", "."},
		},
		{
			name: "go: filter maps to -run", runner: goTestRunner,
			filter: "TestFoo", want: []string{"test", "-run", "TestFoo", "./..."},
		},
		{name: "pytest: no arguments", runner: pytestRunner, want: nil},
		{
			name: "pytest: filter maps to -k, subtree is positional", runner: pytestRunner,
			target: testTarget{path: "tests"}, filter: "adds", want: []string{"-k", "adds", "tests"},
		},
		{
			name: "pytest: a file target stays the file", runner: pytestRunner,
			target: testTarget{path: "tests/test_x.py", isFile: true}, want: []string{"tests/test_x.py"},
		},
		{name: "npm: bare script", runner: npmTestRunner, want: []string{"test"}},
		{
			name: "npm: arguments follow the -- separator", runner: npmTestRunner,
			target: testTarget{path: "src"}, filter: "adds", want: []string{"test", "--", "-t", "adds", "src"},
		},
		{
			name: "npm: a file target stays the file", runner: npmTestRunner,
			target: testTarget{path: "src/x.test.js", isFile: true}, want: []string{"test", "--", "src/x.test.js"},
		},
		{
			name: "node: the matched files follow the TAP reporter", runner: nodeTestRunner.runners[0],
			target: testTarget{files: []string{"a.test.js", "test/b.js"}},
			want:   []string{"--test", "--test-reporter=tap", "a.test.js", "test/b.js"},
		},
		{
			name: "node: filter maps to --test-name-pattern", runner: nodeTestRunner.runners[0],
			target: testTarget{files: []string{"a.test.js"}}, filter: "adds",
			want: []string{"--test", "--test-reporter=tap", "--test-name-pattern=adds", "a.test.js"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.runner.args(tc.target, tc.filter); !slices.Equal(got, tc.want) {
				t.Errorf("args(%+v, %q) = %v, want %v", tc.target, tc.filter, got, tc.want)
			}
		})
	}
}

// TestRunTestsGoSuccessCondensesAVerboseRun runs a real (tiny) module whose passing test prints
// half a megabyte of output: the model must get the verdict and nothing else, under the cap. A
// summary that grows with the log would defeat the whole tool.
func TestRunTestsGoSuccessCondensesAVerboseRun(t *testing.T) {
	t.Parallel()
	requireGo(t)

	root := writeProject(t, map[string]string{
		"go.mod": "module example.test/verbose\n\ngo 1.21\n",
		"verbose_test.go": `package verbose

import (
	"fmt"
	"strings"
	"testing"
)

func TestNoisyButPassing(t *testing.T) {
	line := strings.Repeat("x", 100)
	for i := 0; i < 5000; i++ {
		fmt.Println(line)
	}
}
`,
	})

	res := runTestsCall(t, root, nil)
	if res.IsError {
		t.Fatalf("a passing suite must not be an error result: %q", res.Content)
	}
	if !strings.HasPrefix(res.Content, "PASS (go test)") {
		t.Errorf("the verdict must lead the result: %q", firstLineOf(res.Content))
	}
	if strings.Contains(res.Content, strings.Repeat("x", 50)) {
		t.Error("the runner's own output must not be quoted back on a passing run")
	}
	assertUnderCap(t, res.Content)
	if !strings.Contains(res.Content, "terminal") {
		t.Errorf("the closing note must point at terminal for the full log: %q", res.Content)
	}
}

// TestRunTestsGoFailureCondensesAndCapsANoisyRun runs a real module with twelve loud failing tests:
// the result must name the failing tests with their first error lines, count the ones it did not
// quote, and still fit the cap.
func TestRunTestsGoFailureCondensesAndCapsANoisyRun(t *testing.T) {
	t.Parallel()
	requireGo(t)

	var src strings.Builder
	src.WriteString("package noisy\n\nimport (\n\t\"fmt\"\n\t\"strings\"\n\t\"testing\"\n)\n")
	for i := 1; i <= 12; i++ {
		fmt.Fprintf(&src, `
func TestFail%02d(t *testing.T) {
	noise := strings.Repeat("n", 300)
	for j := 0; j < 40; j++ {
		fmt.Println(noise)
	}
	t.Errorf("assertion %02d failed: want 1, got 2")
	t.Logf("extra context %%s", noise)
}
`, i, i)
	}

	root := writeProject(t, map[string]string{
		"go.mod":        "module example.test/noisy\n\ngo 1.21\n",
		"noisy_test.go": src.String(),
	})

	res := runTestsCall(t, root, nil)
	if !res.IsError {
		t.Fatalf("a failing suite must be an error result: %q", res.Content)
	}
	if !strings.HasPrefix(res.Content, "FAIL (go test)") {
		t.Errorf("the verdict must lead the result: %q", firstLineOf(res.Content))
	}
	if !strings.Contains(res.Content, "12 failing tests") {
		t.Errorf("the counts line must state every failing test, quoted or not: %q", res.Content)
	}
	if !strings.Contains(res.Content, "TestFail01") {
		t.Errorf("the first failing test must be named: %q", res.Content)
	}
	if !strings.Contains(res.Content, "assertion 01 failed") {
		t.Errorf("a failing test's first error line is why it failed and must survive: %q", res.Content)
	}
	if !strings.Contains(res.Content, "2 more failing tests") {
		t.Errorf("only 10 failures are quoted; the rest must be counted: %q", res.Content)
	}
	if strings.Contains(res.Content, "TestFail12") {
		t.Errorf("the eleventh and twelfth failures must be counted, not quoted: %q", res.Content)
	}
	assertUnderCap(t, res.Content)
}

// TestRunTestsRefusesArgumentsItCannotSafelyPass covers the three model-facing refusals that never
// reach a runner: an option-shaped filter or path (the argv injection class the git tools close
// with the same guard), a path outside the workspace fence, and a path that is not there.
func TestRunTestsRefusesArgumentsItCannotSafelyPass(t *testing.T) {
	t.Parallel()

	root := writeProject(t, map[string]string{"go.mod": "module example.test/x\n\ngo 1.21\n"})

	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{name: "option-shaped filter", args: map[string]any{"filter": "-race"}, want: "filter must not begin"},
		{name: "option-shaped path", args: map[string]any{"path": "--help"}, want: "path must not begin"},
		{name: "path escape", args: map[string]any{"path": "../outside"}, want: "outside the workspace"},
		{name: "missing path", args: map[string]any{"path": "nope"}, want: "path not found"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := runTestsCall(t, root, tc.args)
			if !res.IsError {
				t.Fatalf("%s must be refused: %q", tc.name, res.Content)
			}
			if !strings.Contains(res.Content, tc.want) {
				t.Errorf("refusal should say %q: %q", tc.want, res.Content)
			}
		})
	}
}

// TestRunTestsMissingRunnerProgramDegradesGracefully pins §3a for this tool: the markers said which
// runner this project uses, so an absent executable is a clear result naming both, never a crash
// and never a hard dependency.
func TestRunTestsMissingRunnerProgramDegradesGracefully(t *testing.T) {
	t.Parallel()
	root := writeProject(t, map[string]string{"go.mod": "module example.test/x\n\ngo 1.21\n"})
	res := runTestsCallOn(t, root, fakeLookHost(false, ""), nil)
	if !res.IsError {
		t.Fatalf("a missing runner must be an error result: %q", res.Content)
	}
	for _, want := range []string{"go test", `"go"`, "PATH"} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("the unavailable message must contain %q: %q", want, res.Content)
		}
	}
}

// TestRunTestsDropsApogeeCredentialsFromTheRunnerEnvironment pins that a repo-authored test
// runner — untrusted bytes under this threat model — is not handed the key apogee talks to its
// inference server with, while the rest of the operator's environment (the toolchain variables a
// suite actually needs) still travels. This is the targeted removal terminal and python_exec make,
// not git's allowlist.
func TestRunTestsDropsApogeeCredentialsFromTheRunnerEnvironment(t *testing.T) {
	// Not parallel: t.Setenv.
	t.Setenv("APOGEE_API_KEY", "sk-secret-value")
	t.Setenv("APOGEE_ENDPOINT", "http://192.0.2.1:1111")
	// A resolver pointing outside the workspace, so neither the exec fence nor the host's own
	// toolchain decides whether this test runs.
	program := filepath.Join(t.TempDir(), "go")
	h, captured := capturedRunHost(t)
	h.look = fakeLook(true, program)

	root := writeProject(t, map[string]string{"go.mod": "module example.test/x\n\ngo 1.21\n"})
	runTestsCallOn(t, root, h, nil)

	if captured.Env == nil {
		t.Fatal("spec.Env is nil: the runner would inherit the parent environment whole, credentials included")
	}
	if value, ok := envValue(captured.Env, "APOGEE_API_KEY"); ok {
		t.Errorf("APOGEE_API_KEY = %q reached the runner environment, want it dropped", value)
	}
	for _, entry := range captured.Env {
		if strings.Contains(entry, "sk-secret-value") {
			t.Errorf("the api key survived under another name: %q", entry)
		}
	}
	if value, _ := envValue(captured.Env, "APOGEE_ENDPOINT"); value != "http://192.0.2.1:1111" {
		t.Errorf("APOGEE_ENDPOINT = %q, want it inherited (only the SECRETS are dropped)", value)
	}
	if _, ok := envValue(captured.Env, "PATH"); !ok {
		t.Error("PATH did not survive: a test suite runs in the operator's environment")
	}
}

// TestRunTestsLeavesConsoleDecodeOff pins that run_tests keeps the runner's output raw: the
// console codepage decode is the terminal's alone, and a runner's report is parsed as data.
func TestRunTestsLeavesConsoleDecodeOff(t *testing.T) {
	t.Parallel()
	program := filepath.Join(t.TempDir(), "go")
	h, captured := capturedRunHost(t)
	h.look = fakeLook(true, program)

	root := writeProject(t, map[string]string{"go.mod": "module example.test/x\n\ngo 1.21\n"})
	runTestsCallOn(t, root, h, nil)

	if len(captured.Argv) == 0 {
		t.Fatal("no spec reached the host's run: the runner never launched")
	}
	if captured.DecodeConsoleOutput {
		t.Error("spec.DecodeConsoleOutput = true, want the runner's output kept raw")
	}
}

// TestRunTestsDropsTheConfiguredSecretNamesFromTheRunnerEnvironment pins the caller-named half of
// the same subtraction: a variable the host named — the `api-key-env:` credential an operator
// exported into the shell apogee was started from (ADR 0047) — is dropped from the runner's
// environment too, while the toolchain variables a suite needs still travel.
func TestRunTestsDropsTheConfiguredSecretNamesFromTheRunnerEnvironment(t *testing.T) {
	// Not parallel: t.Setenv.
	t.Setenv("APOGEE_TEST_PROVIDER_KEY", "sk-configured-value")
	t.Setenv("APOGEE_TEST_ENDPOINT", "http://192.0.2.1:1111")
	// A resolver pointing outside the workspace, so neither the exec fence nor the host's own
	// toolchain decides whether this test runs.
	program := filepath.Join(t.TempDir(), "go")
	h, captured := capturedRunHost(t)
	h.look = fakeLook(true, program)

	root := writeProject(t, map[string]string{"go.mod": "module example.test/x\n\ngo 1.21\n"})
	res, err := newRunTests(root, domain.NewSecretEnv([]string{"apogee_test_provider_key"}), h).Execute(context.Background(), domain.ToolCall{
		ID: "c1", Tool: "run_tests", Arguments: jsonArgs(t, nil),
	})
	if err != nil {
		t.Fatalf("Execute returned a Go error (reserved for cancellation): %v (%q)", err, res.Content)
	}
	if value, ok := envValue(captured.Env, "APOGEE_TEST_PROVIDER_KEY"); ok {
		t.Errorf("APOGEE_TEST_PROVIDER_KEY = %q reached the runner environment, want the configured name dropped", value)
	}
	if value, _ := envValue(captured.Env, "APOGEE_TEST_ENDPOINT"); value != "http://192.0.2.1:1111" {
		t.Errorf("APOGEE_TEST_ENDPOINT = %q, want it inherited (only the NAMED variables are dropped)", value)
	}
}

// TestRunTestsSchemaAdvertisesTheTimeoutItApplies pins that the model is told about
// timeout_seconds AND told the real numbers: the default is rendered from runTestsTimeout and the
// ceiling from subprocess.MaxSubprocessTimeout, so a resized budget cannot leave a stale figure in
// the schema a model plans against.
func TestRunTestsSchemaAdvertisesTheTimeoutItApplies(t *testing.T) {
	t.Parallel()

	var schema struct {
		Properties map[string]map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(NewRunTests(t.TempDir(), nil).Schema(), &schema); err != nil {
		t.Fatalf("schema is not valid JSON: %v", err)
	}
	prop, ok := schema.Properties["timeout_seconds"]
	if !ok {
		t.Fatal("schema is missing the timeout_seconds property: a slow suite has no way to ask for more time")
	}
	if prop["type"] != "integer" {
		t.Errorf("timeout_seconds type = %v, want integer (terminal's shape)", prop["type"])
	}
	description, _ := prop["description"].(string)
	for _, want := range []string{
		fmt.Sprintf("default %d", int(runTestsTimeout.Seconds())),
		fmt.Sprintf("max %d", int(subprocess.MaxSubprocessTimeout.Seconds())),
	} {
		if !strings.Contains(description, want) {
			t.Errorf("the timeout_seconds description must state %q (rendered, not restated by hand): %q", want, description)
		}
	}
}

// TestRunTestsSpecSaysHowPathPicksTheRunner pins that the model is told where detection looks
// and where the runner runs — at path or the nearest directory above it, from the marker's own
// directory — in both the description and the path property, so a model testing a project in a
// subdirectory passes that directory as path rather than reaching for terminal.
func TestRunTestsSpecSaysHowPathPicksTheRunner(t *testing.T) {
	t.Parallel()

	tool := NewRunTests(t.TempDir(), nil)
	var schema struct {
		Properties map[string]map[string]any `json:"properties"`
	}
	if err := json.Unmarshal(tool.Schema(), &schema); err != nil {
		t.Fatalf("schema is not valid JSON: %v", err)
	}
	pathDescription, _ := schema.Properties["path"]["description"].(string)

	for name, text := range map[string]string{
		"description":      tool.Description(),
		"path description": pathDescription,
	} {
		for _, want := range []string{"nearest", "above", "runs from"} {
			if !strings.Contains(text, want) {
				t.Errorf("the %s must state %q (detection at or above path, run from the marker directory): %q", name, want, text)
			}
		}
	}
}

// TestRunTestsRequestedTimeoutReachesTheRunner pins the point of the parameter: a model that asks
// for more time gets it on the spec the runner is launched with, handed through untouched — the
// ceiling is internal/subprocess's to apply, not this tool's to duplicate.
func TestRunTestsRequestedTimeoutReachesTheRunner(t *testing.T) {
	t.Parallel()

	program := filepath.Join(t.TempDir(), "go")
	h, captured := capturedRunHost(t)
	h.look = fakeLook(true, program)

	root := writeProject(t, map[string]string{"go.mod": "module example.test/x\n\ngo 1.21\n"})
	runTestsCallOn(t, root, h, map[string]any{"timeout_seconds": 2400})

	if want := 2400 * time.Second; captured.Timeout != want {
		t.Errorf("spec.Timeout = %s, want %s — the requested budget must reach the run", captured.Timeout, want)
	}
}

// TestRunTestsAbsentTimeoutFallsBackToTheToolDefault pins the fallback half: a call naming no
// budget — or naming zero — runs under runTestsTimeout, this tool's own default. Handing the zero
// straight through would select subprocess.DefaultSubprocessTimeout instead, which is a sixth of
// it: a suite that passes today would start timing out.
func TestRunTestsAbsentTimeoutFallsBackToTheToolDefault(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		args map[string]any
	}{
		{name: "absent", args: nil},
		{name: "zero", args: map[string]any{"timeout_seconds": 0}},
		{name: "negative", args: map[string]any{"timeout_seconds": -5}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			program := filepath.Join(t.TempDir(), "go")
			h, captured := capturedRunHost(t)
			h.look = fakeLook(true, program)

			root := writeProject(t, map[string]string{"go.mod": "module example.test/x\n\ngo 1.21\n"})
			runTestsCallOn(t, root, h, tc.args)

			if captured.Timeout != runTestsTimeout {
				t.Errorf("spec.Timeout = %s, want the run_tests default %s", captured.Timeout, runTestsTimeout)
			}
			if captured.Timeout == subprocess.DefaultSubprocessTimeout {
				t.Errorf("spec.Timeout fell back to the subprocess default %s rather than the tool's own", subprocess.DefaultSubprocessTimeout)
			}
		})
	}
}

// TestRunTestsTimeoutLineQuotesTheAppliedBudget pins the sentence the model actually reads when a
// run expires: it names the budget the run was GIVEN, so a raised timeout is not reported as the
// package default — and a request above the ceiling is reported as the ceiling, which is what the
// run really had, rather than as the number the model asked for.
func TestRunTestsTimeoutLineQuotesTheAppliedBudget(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		budget time.Duration
		want   string
	}{
		{name: "the default when none was asked for", budget: runTestsTimeout, want: "timed out after " + runTestsTimeout.String()},
		{name: "the raised budget the model asked for", budget: 1800 * time.Second, want: "timed out after 30m0s"},
		{
			name:   "a request over the ceiling names the ceiling",
			budget: 2 * subprocess.MaxSubprocessTimeout,
			want:   "timed out after " + subprocess.MaxSubprocessTimeout.String(),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := condenseTestOutput(goTestRunner, "go test ./...", "", subprocess.SubprocessResult{
				CombinedOutput: "ok  \texample.test/x\n", TimedOut: true,
			}, tc.budget)
			if !strings.Contains(firstLineOf(got), tc.want) {
				t.Errorf("the timeout line = %q, want it to state %q", firstLineOf(got), tc.want)
			}
		})
	}
}

// TestRunTestsCondensesRunnerReportedCounts pins the two runners that print their OWN tally: their
// sentence is quoted rather than re-derived, and their failure blocks are recognised — asserted on
// captured output, so neither pytest nor npm has to be installed for the mapping to be pinned.
func TestRunTestsCondensesRunnerReportedCounts(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		runner testRunner
		output string
		want   []string
	}{
		{
			name:   "pytest quotes its summary rule and its FAILED lines",
			runner: pytestRunner,
			output: "collected 3 items\n\ntests/test_x.py .F\n\nFAILED tests/test_x.py::test_add - assert 1 == 2\n=========== 1 failed, 2 passed in 0.10s ===========\n",
			want:   []string{"1 failed, 2 passed in 0.10s", "FAILED tests/test_x.py::test_add"},
		},
		{
			name:   "npm quotes jest's Tests: line and its ● blocks",
			runner: npmTestRunner,
			output: "● adds numbers\n\n    expected 1 to equal 2\n\nTests:       1 failed, 2 passed, 3 total\n",
			want:   []string{"Tests:       1 failed, 2 passed, 3 total", "● adds numbers", "expected 1 to equal 2"},
		},
		{
			name:   "unittest quotes its summed Ran tally and the exception under each FAIL head",
			runner: unittestRunner,
			output: "F.\n======================================================================\nFAIL: test_add (test_x.T.test_add)\n" +
				"----------------------------------------------------------------------\nTraceback (most recent call last):\n" +
				"  File \"/w/test_x.py\", line 5, in test_add\n    self.assertEqual(1, 2)\nAssertionError: 1 != 2\n\n" +
				"----------------------------------------------------------------------\nRan 2 tests in 0.001s\n\nFAILED (failures=1)\n" +
				"E\n======================================================================\nERROR: test_y (y_test.T.test_y)\n" +
				"----------------------------------------------------------------------\nTraceback (most recent call last):\n" +
				"  File \"/w/y_test.py\", line 5, in test_y\n    boom()\nNameError: name 'boom' is not defined\n\n" +
				"----------------------------------------------------------------------\nRan 1 test in 0.001s\n\nFAILED (errors=1)\n",
			want: []string{
				"Ran 3 tests: FAILED (failures=1); FAILED (errors=1)",
				"FAIL: test_add (test_x.T.test_add)\nAssertionError: 1 != 2\n",
				"ERROR: test_y (y_test.T.test_y)\nNameError: name 'boom' is not defined\n",
			},
		},
		{
			name:   "node quotes its TAP tally and its not ok blocks",
			runner: nodeTestRunner.runners[0],
			output: "TAP version 13\n# Subtest: adds\nnot ok 1 - adds\n  ---\n  error: 'expected 1 to equal 2'\n  ...\n" +
				"# Subtest: subtracts\nok 2 - subtracts\n1..2\n# tests 2\n# suites 0\n# pass 1\n# fail 1\n",
			want: []string{"tests 2, pass 1, fail 1", "not ok 1 - adds", "error: 'expected 1 to equal 2'"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := condenseTestOutput(tc.runner, "cmd", "", subprocess.SubprocessResult{CombinedOutput: tc.output, ExitCode: 1}, runTestsTimeout)
			if !strings.HasPrefix(got, "FAIL ("+tc.runner.name+")") {
				t.Errorf("the verdict must lead: %q", firstLineOf(got))
			}
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("condensed result must contain %q:\n%s", want, got)
				}
			}
			assertUnderCap(t, got)
		})
	}
}

// TestRunTestsCondensesAFailureWithNoRecognisableTest pins the fallback: a run that died before any
// test ran (a compile error, a collection error) still tells the model WHAT stopped it, by quoting
// the head of the log where all three runners report exactly that.
func TestRunTestsCondensesAFailureWithNoRecognisableTest(t *testing.T) {
	t.Parallel()

	output := "# example.test/x [example.test/x.test]\n./x_test.go:6:2: undefined: helper\nFAIL\texample.test/x [build failed]\n"
	got := condenseTestOutput(goTestRunner, "go test ./...", "", subprocess.SubprocessResult{CombinedOutput: output, ExitCode: 2}, runTestsTimeout)

	if !strings.Contains(got, "undefined: helper") {
		t.Errorf("a build failure's own message must survive the condensing:\n%s", got)
	}
	if !strings.Contains(got, "exit code 2") {
		t.Errorf("the verdict should carry the exit code: %q", firstLineOf(got))
	}
	assertUnderCap(t, got)
}

// TestRunTestsCapKeepsTheClosingNote pins the cap's priority: the note is the line that tells the
// model it is NOT reading everything, so it is the last thing dropped — a body far over the cap is
// cut back around it, never the other way round.
func TestRunTestsCapKeepsTheClosingNote(t *testing.T) {
	t.Parallel()

	var out strings.Builder
	for i := 0; i < 200; i++ {
		fmt.Fprintf(&out, "--- FAIL: TestHuge%03d (0.00s)\n", i)
		out.WriteString("    " + strings.Repeat("d", 400) + "\n")
	}
	got := condenseTestOutput(goTestRunner, "go test ./...", "", subprocess.SubprocessResult{CombinedOutput: out.String(), ExitCode: 1}, runTestsTimeout)

	assertUnderCap(t, got)
	if !strings.HasSuffix(strings.TrimRight(got, "\n"), "full log]") {
		t.Errorf("the closing note must survive the cap:\n%s", got[max(0, len(got)-200):])
	}
	if !strings.Contains(got, "200 failing tests") {
		t.Errorf("the counts line must survive the cap:\n%s", got[:min(200, len(got))])
	}
}

// TestRunTestsCapHoldsAgainstAnOversizedFilter pins the cap against the one input the model itself
// controls: the filter is echoed back inside the closing note, so an enormous filter would carry the
// footer — the part capCondensed reserves room for and never cuts — past the advertised limit.
func TestRunTestsCapHoldsAgainstAnOversizedFilter(t *testing.T) {
	t.Parallel()

	filter := strings.Repeat("T", 20000)
	display := displayCommand(defaultExecHost().shell.Quote, "go", goTestRunner.args(testTarget{}, filter))
	got := condenseTestOutput(goTestRunner, display, "", subprocess.SubprocessResult{CombinedOutput: "ok\n", ExitCode: 0}, runTestsTimeout)

	assertUnderCap(t, got)
	if !strings.HasSuffix(strings.TrimRight(got, "\n"), "full log]") {
		t.Errorf("the closing note must survive an oversized filter:\n%s", got[max(0, len(got)-200):])
	}
}

// assertUnderCap fails when a condensed result exceeds the hard cap the tool advertises.
func assertUnderCap(t *testing.T, content string) {
	t.Helper()
	if len(content) > maxRunTestsResultBytes {
		t.Errorf("condensed result is %d bytes, over the %d-byte cap", len(content), maxRunTestsResultBytes)
	}
}

// firstLineOf returns s up to its first newline, for a readable failure message.
func firstLineOf(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// requireGo skips a test that shells out to the Go toolchain when the host has none — the same
// graceful posture the tool itself takes (§3a).
func requireGo(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go toolchain on PATH")
	}
}
