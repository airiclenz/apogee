package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/airiclenz/apogee/internal/domain"
)

// migrationClock is the fixed time the tests date backups with, so the file the migration writes has
// a name they can name back.
var migrationClock = time.Date(2026, 8, 5, 9, 30, 15, 0, time.UTC)

// migrationBackupSuffix is that time as the backup's name carries it.
const migrationBackupSuffix = ".bak-20260805-093015"

// writeMigrationConfig puts a config in a fresh apogee home and returns its path.
func writeMigrationConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

// A legacy config is rewritten in place, and the rewrite is a FOLD: the four retired lines go, the
// entry and the pointer that replace them arrive, and every other line — comments, blank lines,
// unrelated settings, the user's own key order — is exactly where it was. The whole file is
// compared, because "what else did the splice touch" is the question this write has to answer.
func TestMigrateLegacyConfigFoldsTheQuadruple(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		given string
		want  string
	}{
		{
			name: "the whole quadruple, with its comments and its neighbours",
			given: "# apogee configuration\n" +
				"\n" +
				"# The server this session talks to.\n" +
				"endpoint: http://box:1111\n" +
				"api-key: sk-secret\n" +
				"host-alias: the-box\n" +
				"model: qwen\n" +
				"\n" +
				"# How much autonomy.\n" +
				"mode: plan\n",
			want: "# apogee configuration\n" +
				"\n" +
				"# The server this session talks to.\n" +
				"\n" +
				"# How much autonomy.\n" +
				"mode: plan\n" +
				"\n" +
				"servers:\n" +
				"  - name: the-box\n" +
				"    endpoint: http://box:1111\n" +
				"    api-key: sk-secret\n" +
				"    model: qwen\n" +
				"\n" +
				"server: the-box\n",
		},
		{
			name:  "the endpoint alone names the entry after its host",
			given: "endpoint: http://box:1111\nmode: plan\n",
			want: "mode: plan\n" +
				"\n" +
				"servers:\n" +
				"  - name: box\n" +
				"    endpoint: http://box:1111\n" +
				"\n" +
				"server: box\n",
		},
		{
			name: "an existing list gains the entry at its own indentation",
			given: "endpoint: http://box:1111\n" +
				"host-alias: the-box\n" +
				"\n" +
				"servers:\n" +
				"  - name: rented\n" +
				"    endpoint: https://llm.example.com\n" +
				"    api-key: sk-rented\n" +
				"\n" +
				"mode: plan\n",
			want: "\n" +
				"servers:\n" +
				"  - name: rented\n" +
				"    endpoint: https://llm.example.com\n" +
				"    api-key: sk-rented\n" +
				"  - name: the-box\n" +
				"    endpoint: http://box:1111\n" +
				"\n" +
				"mode: plan\n" +
				"\n" +
				"server: the-box\n",
		},
		{
			name: "the entry lands below the commented example that documents the list",
			given: "endpoint: http://box:1111\n" +
				"\n" +
				"# The other servers you run models on.\n" +
				"# servers:\n" +
				"#   - name: workstation\n" +
				"#     endpoint: http://192.168.64.1:1111\n" +
				"\n" +
				"# server: my-box\n" +
				"\n" +
				"mode: plan\n",
			want: "\n" +
				"# The other servers you run models on.\n" +
				"# servers:\n" +
				"#   - name: workstation\n" +
				"#     endpoint: http://192.168.64.1:1111\n" +
				"servers:\n" +
				"  - name: box\n" +
				"    endpoint: http://box:1111\n" +
				"\n" +
				"# server: my-box\n" +
				"server: box\n" +
				"\n" +
				"mode: plan\n",
		},
		{
			name:  "a bare servers: key becomes the list",
			given: "endpoint: http://box:1111\nservers:\n",
			want: "servers:\n" +
				"  - name: box\n" +
				"    endpoint: http://box:1111\n" +
				"\n" +
				"server: box\n",
		},
		{
			name:  "a value that would not survive as a bare scalar is quoted back",
			given: "endpoint: http://box:1111\nhost-alias: \"true\"\napi-key: \"123\"\n",
			want: "servers:\n" +
				"  - name: \"true\"\n" +
				"    endpoint: http://box:1111\n" +
				"    api-key: \"123\"\n" +
				"\n" +
				"server: \"true\"\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := writeMigrationConfig(t, tt.given)
			updated, note, err := migrateLegacyConfig(path, []byte(tt.given), migrationClock, true)
			if err != nil {
				t.Fatalf("migrate: %v", err)
			}
			if string(updated) != tt.want {
				t.Errorf("migrated config:\n%s\nwant:\n%s", updated, tt.want)
			}
			onDisk, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read the migrated config: %v", err)
			}
			if string(onDisk) != tt.want {
				t.Errorf("the file on disk is not what the migration returned:\n%s", onDisk)
			}
			if note == "" {
				t.Error("a rewritten config was not announced")
			}
			backup, err := os.ReadFile(path + migrationBackupSuffix)
			if err != nil {
				t.Fatalf("read the backup: %v", err)
			}
			if string(backup) != tt.given {
				t.Errorf("the backup is not the file as it was:\n%s", backup)
			}
		})
	}
}

// Folding the legacy quadruple into a list whose entry carries `api-prefix:` still succeeds: the
// existing entry keeps the prefix exactly as written (the fold's verification compares the
// canonical lists, so the trimmed trailing slash is no difference), and the migrated entry, which
// the four legacy keys gave no prefix, renders no api-prefix line at all.
func TestMigrateLegacyConfig_FoldsBesideAnAPIPrefixEntry(t *testing.T) {
	t.Parallel()
	given := "endpoint: http://box:1111\n" +
		"\n" +
		"servers:\n" +
		"  - name: copilot\n" +
		"    endpoint: https://api.githubcopilot.com\n" +
		"    api-prefix: /api/v2/\n" +
		"\n" +
		"mode: plan\n"
	want := "\n" +
		"servers:\n" +
		"  - name: copilot\n" +
		"    endpoint: https://api.githubcopilot.com\n" +
		"    api-prefix: /api/v2/\n" +
		"  - name: box\n" +
		"    endpoint: http://box:1111\n" +
		"\n" +
		"mode: plan\n" +
		"\n" +
		"server: box\n"
	path := writeMigrationConfig(t, given)
	updated, _, err := migrateLegacyConfig(path, []byte(given), migrationClock, true)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if string(updated) != want {
		t.Errorf("migrated config:\n%s\nwant:\n%s", updated, want)
	}
	if strings.Count(string(updated), "api-prefix") != 1 {
		t.Errorf("the migrated entry gained an api-prefix line:\n%s", updated)
	}
}

// The backup is the user's undo, so it carries the config's own permissions: a file that may hold an
// api key must not be copied into a more readable one.
func TestMigrateLegacyConfigBackupKeepsThePermissions(t *testing.T) {
	t.Parallel()
	given := "endpoint: http://box:1111\n"
	path := writeMigrationConfig(t, given)
	if _, _, err := migrateLegacyConfig(path, []byte(given), migrationClock, true); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if runtime.GOOS == "windows" {
		t.Skip("windows: NTFS has no POSIX mode bits")
	}
	info, err := os.Stat(path + migrationBackupSuffix)
	if err != nil {
		t.Fatalf("stat the backup: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("backup mode = %v; want the config's own 0600", got)
	}
}

// The one startup line is the user's only notice that a file they own was rewritten, so it names
// what moved, what the entry is called, and where the previous bytes are.
func TestMigrateLegacyConfigAnnouncesWhatMoved(t *testing.T) {
	t.Parallel()
	given := "endpoint: http://box:1111\napi-key: sk-secret\nhost-alias: the-box\n"
	path := writeMigrationConfig(t, given)
	_, note, err := migrateLegacyConfig(path, []byte(given), migrationClock, true)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	for _, want := range []string{path, "endpoint:", "api-key:", "host-alias:", `"the-box"`, path + migrationBackupSuffix} {
		if !strings.Contains(note, want) {
			t.Errorf("the announcement does not carry %q: %s", want, note)
		}
	}
	if strings.Contains(note, "model:") {
		t.Errorf("the announcement claims a model: moved, which the config never set: %s", note)
	}
	if strings.Contains(note, "\n") {
		t.Errorf("the announcement is more than one line: %s", note)
	}
	if strings.Contains(note, "sk-secret") {
		t.Errorf("the announcement prints the api key: %s", note)
	}
}

// A config the fold cannot make safely is left EXACTLY as it was — no rewrite, and no backup either,
// since a copy is a write too — and the refusal carries the block to paste in by hand.
func TestMigrateLegacyConfigRefusesRatherThanGuess(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		given   string
		wantWhy string
	}{
		{
			name:    "a name the list already uses",
			given:   "endpoint: http://box:1111\nhost-alias: rented\nservers:\n  - name: rented\n    endpoint: https://llm.example.com\n",
			wantWhy: "already has an entry called",
		},
		{
			name:    "a startup choice the file already made",
			given:   "endpoint: http://box:1111\nserver: rented\nservers:\n  - name: rented\n    endpoint: https://llm.example.com\n",
			wantWhy: "already starts on server:",
		},
		{
			name:    "keys with no endpoint among them",
			given:   "api-key: sk-secret\nmodel: qwen\n",
			wantWhy: "no endpoint:",
		},
		{
			name:    "a list written in flow style",
			given:   "endpoint: http://box:1111\nservers: [{name: rented, endpoint: https://llm.example.com}]\n",
			wantWhy: "flow style",
		},
		{
			name:    "a retired key written as a block scalar",
			given:   "endpoint: >-\n  http://box:1111\n",
			wantWhy: "multi-line block",
		},
		{
			name:    "a second document apogee would never read",
			given:   "endpoint: http://box:1111\n---\nmode: plan\n",
			wantWhy: "more than one YAML document",
		},
		{
			name:    "a servers: key holding something else",
			given:   "endpoint: http://box:1111\nservers: nonsense\n",
			wantWhy: "does not parse into settings",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := writeMigrationConfig(t, tt.given)
			updated, note, err := migrateLegacyConfig(path, []byte(tt.given), migrationClock, true)
			if err == nil {
				t.Fatalf("a config that cannot be folded was migrated to:\n%s", updated)
			}
			if note != "" {
				t.Errorf("a refused migration announced itself: %s", note)
			}
			for _, want := range []string{"retired top-level", tt.wantWhy, "servers:", "server: "} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal does not carry %q: %v", want, err)
				}
			}
			onDisk, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read the config: %v", err)
			}
			if string(onDisk) != tt.given {
				t.Errorf("a refused migration rewrote the config:\n%s", onDisk)
			}
			if entries, err := filepath.Glob(path + ".bak-*"); err != nil || len(entries) != 0 {
				t.Errorf("a refused migration left a backup: %v (%v)", entries, err)
			}
		})
	}
}

// A config already in the new schema is never opened for writing: the sniff is the only trigger, so
// every launch after the one that migrated leaves the file completely alone.
func TestMigrateLegacyConfigLeavesANewSchemaConfigAlone(t *testing.T) {
	t.Parallel()
	given := "servers:\n  - name: box\n    endpoint: http://box:1111\n\nserver: box\nmode: plan\n"
	path := writeMigrationConfig(t, given)
	updated, note, err := migrateLegacyConfig(path, []byte(given), migrationClock, true)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if string(updated) != given {
		t.Errorf("a new-schema config was changed:\n%s", updated)
	}
	if note != "" {
		t.Errorf("a new-schema config was announced as migrated: %s", note)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatalf("read the apogee home: %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("the apogee home holds %d files; the migration must not have written one", len(entries))
	}
}

// The retired top-level llama-launcher: key is refused, never folded — only the user knows which
// entry the launcher fronts. The refusal is the last time the key is ever mentioned, so it has to
// be the whole answer: the line to delete, and the per-entry key to paste in its place carrying the
// value the old one had.
func TestMigrateLegacyConfigRefusesTheRetiredLauncherKey(t *testing.T) {
	t.Parallel()
	// Five lines of new-schema config, so the retired key always lands on line 6.
	const entries = "servers:\n  - name: box\n    endpoint: http://box:1111\n\nserver: box\n"
	tests := []struct {
		name     string
		given    string
		want     []string
		unwanted []string
	}{
		{
			name:  "a path comes back as the entry's own key",
			given: entries + "llama-launcher: ~/elsewhere/launcher.yaml\n",
			want:  []string{"line 6", "servers:", "llama-launcher: ~/elsewhere/launcher.yaml"},
		},
		{
			name:  "auto stays auto",
			given: entries + "llama-launcher: auto\n",
			want:  []string{"line 6", "llama-launcher: auto"},
		},
		{
			name:  "the bare key is the old auto-detect, so the fix is auto",
			given: entries + "llama-launcher:\n",
			want:  []string{"line 6", "llama-launcher: auto"},
		},
		{
			name:     "off is a deletion, not a value to paste",
			given:    entries + "llama-launcher: OFF\n",
			want:     []string{"line 6", "Delete that line"},
			unwanted: []string{"llama-launcher: OFF", "llama-launcher: off", "llama-launcher: auto"},
		},
		{
			name:     "the refusal beats the quadruple fold",
			given:    "endpoint: http://box:1111\nllama-launcher: auto\n",
			want:     []string{"line 2", "llama-launcher: auto"},
			unwanted: []string{"host-alias:"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := writeMigrationConfig(t, tt.given)
			updated, note, err := migrateLegacyConfig(path, []byte(tt.given), migrationClock, true)
			if err == nil {
				t.Fatalf("a config still setting the retired launcher key was migrated to:\n%s", updated)
			}
			if note != "" {
				t.Errorf("a refused config announced itself: %s", note)
			}
			for _, want := range append([]string{path, "retired top-level llama-launcher:"}, tt.want...) {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal does not carry %q: %v", want, err)
				}
			}
			for _, unwanted := range tt.unwanted {
				if strings.Contains(err.Error(), unwanted) {
					t.Errorf("the refusal carries %q, which it must not: %v", unwanted, err)
				}
			}
			onDisk, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read the config: %v", err)
			}
			if string(onDisk) != tt.given {
				t.Errorf("a refused config was rewritten:\n%s", onDisk)
			}
			if entries, err := filepath.Glob(path + ".bak-*"); err != nil || len(entries) != 0 {
				t.Errorf("a refused config was backed up: %v (%v)", entries, err)
			}
		})
	}
}

// The refusal must not depend on the shape of the rest of the file. A config the node tree cannot be
// read from — more than one document, a flow-style top level — is read by the struct instead, and a
// bare `llama-launcher:` there is as set as one carrying a path: an empty value is the old key's
// auto-detect shape, not an absent key. Only the line number is lost with the tree, so the refusal
// names no line and still says what to paste.
func TestMigrateLegacyConfigRefusesTheValuelessLauncherKeyWithoutTheNodeTree(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		given string
	}{
		{
			name:  "more than one document",
			given: "servers:\n  - name: box\n    endpoint: http://box:1111\nllama-launcher:\n---\nmode: plan\n",
		},
		{
			name:  "a flow-style top level",
			given: "{server: box, llama-launcher: }\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := writeMigrationConfig(t, tt.given)
			updated, note, err := migrateLegacyConfig(path, []byte(tt.given), migrationClock, true)
			if err == nil {
				t.Fatalf("a valueless retired launcher key went unrefused; the config resolved to:\n%s", updated)
			}
			if note != "" {
				t.Errorf("a refused config announced itself: %s", note)
			}
			for _, want := range []string{path, "retired top-level llama-launcher:", "llama-launcher: auto"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal does not carry %q: %v", want, err)
				}
			}
			if strings.Contains(err.Error(), "on line") {
				t.Errorf("the refusal names a line the tree could not give it: %v", err)
			}
			onDisk, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read the config: %v", err)
			}
			if string(onDisk) != tt.given {
				t.Errorf("a refused config was rewritten:\n%s", onDisk)
			}
			if backups, err := filepath.Glob(path + ".bak-*"); err != nil || len(backups) != 0 {
				t.Errorf("a refused config was backed up: %v (%v)", backups, err)
			}
		})
	}
}

// End to end: a config that still sets the retired key stops the run rather than starting a session
// whose launcher commands would all answer "not configured".
func TestApplyConfigRefusesTheRetiredLauncherKey(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	given := "servers:\n  - name: box\n    endpoint: http://box:1111\n\nserver: box\nllama-launcher: auto\n"
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(given), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	opts := Options{ConfigDir: home}
	err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
		os.ReadFile, func(msg string) { t.Errorf("a refused config announced %q", msg) })
	if err == nil {
		t.Fatal("a config still setting the retired top-level llama-launcher: key started a session")
	}
	for _, want := range []string{"retired top-level llama-launcher:", "line 6", "llama-launcher: auto"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not carry %q: %v", want, err)
		}
	}
}

// End to end: a legacy config resolves, on the launch that migrates it, to the server it always
// described — the point of folding rather than refusing — and the run says so once.
func TestApplyConfigMigratesTheRetiredKeys(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	given := "endpoint: http://box:1111\napi-key: sk-secret\nhost-alias: the-box\nmodel: qwen\nmode: plan\n"
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(given), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	var notes []string
	opts := Options{ConfigDir: home}
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
		os.ReadFile, func(msg string) { notes = append(notes, msg) }); err != nil {
		t.Fatalf("a legacy config was refused instead of migrated: %v", err)
	}
	if opts.Endpoint != "http://box:1111" || opts.APIKey != "sk-secret" || opts.Model != "qwen" {
		t.Errorf("upstream = %q/%q/%q; want the migrated entry's values", opts.Endpoint, opts.APIKey, opts.Model)
	}
	if opts.HostAlias != "the-box" || opts.StartupServer != "the-box" {
		t.Errorf("alias/startup server = %q/%q; want %q for both", opts.HostAlias, opts.StartupServer, "the-box")
	}
	if opts.StartupEphemeral {
		t.Error("the migrated entry was taken for an ephemeral override; it is a configured entry")
	}
	if len(notes) != 1 || !strings.Contains(notes[0], "migrated") {
		t.Errorf("startup notices = %q; want exactly the one migration line", notes)
	}
	// And the second launch reads the migrated file back without migrating anything again.
	second := Options{ConfigDir: home}
	if err := ApplyConfig(&second, func(string) bool { return false }, func(string) string { return "" },
		os.ReadFile, func(msg string) { t.Errorf("the second launch announced %q", msg) }); err != nil {
		t.Fatalf("the migrated config was refused on the next launch: %v", err)
	}
	if second.Endpoint != opts.Endpoint || second.StartupServer != opts.StartupServer {
		t.Errorf("the second launch resolved %q/%q; want the first launch's %q/%q",
			second.Endpoint, second.StartupServer, opts.Endpoint, opts.StartupServer)
	}
}

// The fold the OTHER startup retirement makes, driven where a session actually makes it: the
// migration is pinned at migrateLegacyConfig above and LoadFileConfig refuses a `hooks:` file
// outright, so ApplyConfig — the one caller that resolves with migration allowed — is the only
// place the whole journey happens, and the only place that proves the folded entries reach the
// Options a run is built from.
func TestApplyConfigFoldsTheHooksBlock(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	// The `servers:`/`server:` pair rides along because a startup with no server to select is
	// refused (StartupUndetermined) whatever the fold did, which would hide the fold behind an
	// unrelated error.
	given := "servers:\n" +
		"  - name: box\n" +
		"    endpoint: http://box:1111\n" +
		"\n" +
		"server: box\n" +
		"\n" +
		"hooks:\n" +
		"  - name: notify\n" +
		"    events: [approval-waiting, turn-finished]\n" +
		"    command: [\"notify-send\", \"waiting\"]\n" +
		"    timeout: 10s\n"
	path := filepath.Join(home, "config.yaml")
	if err := os.WriteFile(path, []byte(given), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	var notes []string
	opts := Options{ConfigDir: home}
	if err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
		os.ReadFile, func(msg string) { notes = append(notes, msg) }); err != nil {
		t.Fatalf("a config carrying the retired hooks: block was refused instead of folded: %v", err)
	}

	// (a) The entries the run fires from are the ones the old block described.
	if len(opts.Reactions) != 1 {
		t.Fatalf("resolved %d reactions; want the one the hooks: block described: %+v",
			len(opts.Reactions), opts.Reactions)
	}
	got := opts.Reactions[0]
	if got.ID != "notify" {
		t.Errorf("id = %q; want the old name:", got.ID)
	}
	if len(got.On) != 2 || got.On[0] != domain.MomentApprovalRequested ||
		got.On[1] != domain.MomentTurnFinished {
		t.Errorf("on = %v; want the retired approval spelling rewritten and the order kept", got.On)
	}
	if got.Timeout != 10*time.Second {
		t.Errorf("timeout = %v; want the 10s the entry spelled", got.Timeout)
	}
	if got.Handler == nil {
		t.Error("the folded entry carries no handler; the command: argv did not become a run:")
	}

	// (b) And the file the user owns is the live schema now, not the retired one: byte for byte
	// what migrateLegacyConfig makes of the same input, since both paths share reactionsFold and
	// the golden is pinned at that function's own test. The fold runs on a SECOND on-disk copy —
	// migrateLegacyConfig backs up and rewrites the path it is given, so folding this launch's
	// file again would leave a second backup beside the one asserted below.
	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the migrated config: %v", err)
	}
	twin := writeMigrationConfig(t, given)
	want, _, err := migrateLegacyConfig(twin, []byte(given), migrationClock, true)
	if err != nil {
		t.Fatalf("migrateLegacyConfig refused the same fixture: %v", err)
	}
	if string(onDisk) != string(want) {
		t.Errorf("the rewritten file differs from migrateLegacyConfig's fold of the same input:\n"+
			"--- ApplyConfig wrote ---\n%s--- migrateLegacyConfig produced ---\n%s", onDisk, want)
	}

	// (c) The one line that tells the user their file was rewritten, and what their own scripts
	// have to change — the same sentence migrateLegacyConfig's announcement test reads.
	if len(notes) != 1 {
		t.Fatalf("startup notices = %q; want exactly the one fold line", notes)
	}
	for _, want := range []string{
		"hooks: became reactions: (1 entries)",
		"approval-waiting is now approval-requested",
		`Scripts must read APOGEE_REACTION_* (was APOGEE_HOOK_*) and the payload's "reaction" ` +
			`field (was "hook").`,
		path,
	} {
		if !strings.Contains(notes[0], want) {
			t.Errorf("the fold announcement does not carry %q: %s", want, notes[0])
		}
	}
	// The backup the notice names is the path the user needs if they disagree with the fold, so it
	// is read back from the sentence itself: it sits beside the file, stamped to the second, and
	// holds the file exactly as it was.
	foldNotice := regexp.MustCompile(`^apogee: rewrote ` + regexp.QuoteMeta(path) + ` — .*; backup at (` +
		regexp.QuoteMeta(path) + `\.bak-\d{8}-\d{6})\.`)
	m := foldNotice.FindStringSubmatch(notes[0])
	if m == nil {
		t.Fatalf("the fold announcement does not name a backup beside %s: %s", path, notes[0])
	}
	backup, err := os.ReadFile(m[1])
	if err != nil {
		t.Fatalf("the backup the announcement names cannot be read: %v", err)
	}
	if string(backup) != given {
		t.Errorf("the backup does not hold the original file:\n--- backup ---\n%s--- original ---\n%s",
			backup, given)
	}

	// And the launch after it neither migrates nor announces anything again.
	second := Options{ConfigDir: home}
	if err := ApplyConfig(&second, func(string) bool { return false }, func(string) string { return "" },
		os.ReadFile, func(msg string) { t.Errorf("the second launch announced %q", msg) }); err != nil {
		t.Fatalf("the folded config was refused on the next launch: %v", err)
	}
	if len(second.Reactions) != 1 || second.Reactions[0].ID != got.ID {
		t.Errorf("the second launch resolved %+v; want the first launch's one %q entry",
			second.Reactions, got.ID)
	}
}

// The other retirement that is a refusal rather than a fold: the global `model-profile:` block of
// ADR 0044. The user's own block comes back nested under a pattern placeholder, so the fix is a
// paste plus the one thing only they know — which models it was written for — and a bare key, which
// configured nothing, is told to delete and nothing more.
func TestMigrateLegacyConfigRefusesTheRetiredProfileKey(t *testing.T) {
	t.Parallel()
	// Five lines of new-schema config, so the retired key always lands on line 6.
	const entries = "servers:\n  - name: box\n    endpoint: http://box:1111\n\nserver: box\n"
	const block = "model-profile:\n  tool-call-format: markdown-fenced\n  thinking:\n    style: delimited\n" +
		"    start: \"<mm:think>\"\n    end: \"</mm:think>\"\n"
	tests := []struct {
		name     string
		given    string
		want     []string
		unwanted []string
	}{
		{
			name:  "the user's own block comes back under a pattern",
			given: entries + block,
			want: []string{"line 6", "model-profiles:", "\"<pattern>\":", "tool-call-format: markdown-fenced",
				"start: \"<mm:think>\""},
		},
		{
			name:     "a bare key configured nothing, so the fix is the deletion alone",
			given:    entries + "model-profile:\n",
			want:     []string{"line 6", "model-profiles:", "Delete that line"},
			unwanted: []string{"Delete that block"},
		},
		{
			name:     "the refusal beats the quadruple fold",
			given:    "endpoint: http://box:1111\n" + block,
			want:     []string{"line 2", "model-profiles:"},
			unwanted: []string{"host-alias:"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := writeMigrationConfig(t, tt.given)
			updated, note, err := migrateLegacyConfig(path, []byte(tt.given), migrationClock, true)
			if err == nil {
				t.Fatalf("a config still setting the retired profile key was migrated to:\n%s", updated)
			}
			if note != "" {
				t.Errorf("a refused config announced itself: %s", note)
			}
			for _, want := range append([]string{path, "retired global model-profile:"}, tt.want...) {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal does not carry %q: %v", want, err)
				}
			}
			for _, unwanted := range tt.unwanted {
				if strings.Contains(err.Error(), unwanted) {
					t.Errorf("the refusal carries %q, which it must not: %v", unwanted, err)
				}
			}
			onDisk, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read the config: %v", err)
			}
			if string(onDisk) != tt.given {
				t.Errorf("a refused config was rewritten:\n%s", onDisk)
			}
		})
	}
}

// The profile refusal must not depend on the shape of the rest of the file either: a config the node
// tree cannot be read from is read by the struct instead, which still tells a set key from an absent
// one. Only the line number is lost, so the refusal names no line and still says what to paste.
func TestMigrateLegacyConfigRefusesTheProfileKeyWithoutTheNodeTree(t *testing.T) {
	t.Parallel()
	given := "{model-profile: {tool-call-format: markdown-fenced}}\n"
	path := writeMigrationConfig(t, given)
	_, _, err := migrateLegacyConfig(path, []byte(given), migrationClock, true)
	if err == nil {
		t.Fatal("a flow-style config still setting the retired profile key was not refused")
	}
	for _, want := range []string{"retired global model-profile:", "model-profiles:", "tool-call-format: markdown-fenced"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not carry %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "line ") {
		t.Errorf("the refusal names a line the struct fallback cannot know: %v", err)
	}
}

// End to end: the retired global block stops STARTUP, with the map spelling in the message — the
// loud error ADR 0044 chose over a back-compat layer.
func TestApplyConfigRefusesTheRetiredProfileKey(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	given := "servers:\n  - name: box\n    endpoint: http://box:1111\n\nserver: box\n" +
		"model-profile:\n  thinking:\n    style: harmony\n"
	if err := os.WriteFile(filepath.Join(home, "config.yaml"), []byte(given), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	opts := Options{ConfigDir: home}
	err := ApplyConfig(&opts, func(string) bool { return false }, func(string) string { return "" },
		os.ReadFile, func(msg string) { t.Errorf("a refused config announced %q", msg) })
	if err == nil {
		t.Fatal("a config still setting the retired global model-profile: key started a session")
	}
	for _, want := range []string{"retired global model-profile:", "line 6", "model-profiles:", "style: harmony"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not carry %q: %v", want, err)
		}
	}
}

// The consented `sub-agents:` flag migration (ADR 0045): the detection, and the one edit the offer's
// "move it" row makes.

// A config carrying the retired flag names the entries that carry it, in the file's own order — and
// a config carrying none, or no file at all, offers nothing.
func TestRetiredSubAgentsEntriesNamesTheFlaggedEntries(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		body string
		want []string
	}{
		{
			name: "one flagged entry",
			body: "servers:\n  - name: box\n    endpoint: http://a\n    sub-agents: true\nserver: box\n",
			want: []string{"box"},
		},
		{
			name: "two flagged entries keep the file's order",
			body: "servers:\n  - name: first\n    endpoint: http://a\n    sub-agents: true\n" +
				"  - name: second\n    endpoint: http://b\n    sub-agents: true\nserver: first\n",
			want: []string{"first", "second"},
		},
		{
			name: "an explicit false is not the flag",
			body: "servers:\n  - name: box\n    endpoint: http://a\n    sub-agents: false\nserver: box\n",
		},
		{
			name: "no flag at all",
			body: startupServerYAML,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			names, err := RetiredSubAgentsEntries(writeMigrationConfig(t, tc.body))
			if err != nil {
				t.Fatalf("RetiredSubAgentsEntries: %v", err)
			}
			if strings.Join(names, ",") != strings.Join(tc.want, ",") {
				t.Errorf("named %v, want %v", names, tc.want)
			}
		})
	}
}

// A config that is not there yet carries nothing retired: no names, and no error — a start-up
// question is never a reason a start fails.
func TestRetiredSubAgentsEntriesIsSilentWithoutAConfig(t *testing.T) {
	t.Parallel()
	names, err := RetiredSubAgentsEntries(filepath.Join(t.TempDir(), "config.yaml"))
	if err != nil || len(names) != 0 {
		t.Fatalf("RetiredSubAgentsEntries on an absent config = %v, %v; want nothing at all", names, err)
	}
}

// The edit itself: every flag line goes, the root key arrives naming the entry that was answered
// with, and every other line of the user's file is exactly where it was.
func TestMigrateSubAgentsServerDropsTheFlagsAndWritesTheKey(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		entry string
		given string
		want  string
	}{
		{
			name:  "one flagged entry, with its comments and its neighbours",
			entry: "cheap",
			given: "# my apogee\nservers:\n  - name: box\n    endpoint: http://a\n" +
				"  - name: cheap\n    endpoint: http://b\n    sub-agents: true  # the delegation box\n" +
				"server: box\nauto-title: false\n",
			want: "# my apogee\nservers:\n  - name: box\n    endpoint: http://a\n" +
				"  - name: cheap\n    endpoint: http://b\n" +
				"server: box\nauto-title: false\n\nsub-agents-server: cheap\n",
		},
		{
			name:  "two flagged entries lose both lines; the answered one is the key",
			entry: "first",
			given: "servers:\n  - name: first\n    endpoint: http://a\n    sub-agents: true\n" +
				"  - name: second\n    endpoint: http://b\n    sub-agents: true\nserver: first\n",
			want: "servers:\n  - name: first\n    endpoint: http://a\n" +
				"  - name: second\n    endpoint: http://b\nserver: first\n\nsub-agents-server: first\n",
		},
		{
			name:  "the key is already there: only the flag line goes",
			entry: "cheap",
			given: "servers:\n  - name: cheap\n    endpoint: http://b\n    sub-agents: true\n" +
				"server: cheap\nsub-agents-server: cheap\n",
			want: "servers:\n  - name: cheap\n    endpoint: http://b\n" +
				"server: cheap\nsub-agents-server: cheap\n",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := writeMigrationConfig(t, tc.given)
			if err := MigrateSubAgentsServer(path, tc.entry); err != nil {
				t.Fatalf("MigrateSubAgentsServer: %v", err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read back: %v", err)
			}
			if string(data) != tc.want {
				t.Errorf("the migrated file reads\n%s\nwant\n%s", data, tc.want)
			}
		})
	}
}

// The rewrite has to survive the read-back the seam performs: the whole-file gate zeroes BOTH paths
// the edit changes, so a config whose OTHER settings the splice left alone passes, and the resolved
// key is the entry that was answered with.
func TestMigrateSubAgentsServerResolvesToTheAnsweredEntry(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeConfigHome(t, dir, "servers:\n  - name: testbox\n    endpoint: http://127.0.0.1:1111\n"+
		"  - name: cheap\n    endpoint: http://127.0.0.1:2222\n    sub-agents: true\nserver: testbox\n")
	path := filepath.Join(dir, "config.yaml")
	if err := MigrateSubAgentsServer(path, "cheap"); err != nil {
		t.Fatalf("MigrateSubAgentsServer: %v", err)
	}
	opts := Options{ConfigDir: dir}
	if err := ApplyConfig(&opts, func(string) bool { return false },
		func(string) string { return "" }, os.ReadFile, noNotify); err != nil {
		t.Fatalf("the migrated config would not load: %v", err)
	}
	if opts.SubAgentsServer != "cheap" {
		t.Errorf("sub-agents-server resolved to %q, want cheap", opts.SubAgentsServer)
	}
}

// A name no entry carries is refused with the writer's "by hand" idiom, and the file is left exactly
// as it was: the offer answers with an entry name, and a name the list does not hold is a name
// nothing can be written for.
func TestMigrateSubAgentsServerRefusesANameNoEntryCarries(t *testing.T) {
	t.Parallel()
	given := "servers:\n  - name: box\n    endpoint: http://a\n    sub-agents: true\nserver: box\n"
	path := writeMigrationConfig(t, given)
	err := MigrateSubAgentsServer(path, "nope")
	if err == nil {
		t.Fatal("a name no entry carries was accepted")
	}
	if !strings.Contains(err.Error(), "edit the file by hand") {
		t.Errorf("refusal reads %q, want the writer's by-hand idiom", err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != given {
		t.Errorf("the refused edit rewrote the file:\n%s", data)
	}
}

// ----------------------------------------------------------------------------
// The `hooks:` fold and the `mechanisms:` / `validated-sets:` strips (ADR 0076 A6, A9)
// ----------------------------------------------------------------------------

// A `hooks:` block is FOLDED, not refused: the entries come back under `reactions:` in the place the
// old block stood, spelled the way the schema spells them now, and every other line — comments
// outside the block, blank lines, unrelated settings, the user's own key order — is exactly where it
// was. The whole file is compared, because "what else did the splice touch" is the question this
// write has to answer.
func TestMigrateLegacyConfigFoldsTheHooksBlock(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		given string
		want  string
	}{
		{
			name: "an argv entry and a webhook entry, with the retired approval spelling",
			given: "# apogee configuration\n" +
				"\n" +
				"mode: plan\n" +
				"\n" +
				"# my own reactions\n" +
				"hooks:\n" +
				"  - name: notify\n" +
				"    events: [approval-waiting]\n" +
				"    command: [\"notify-send\", \"waiting\"]\n" +
				"    timeout: 10s\n" +
				"  - name: ci-bell\n" +
				"    events: [file-changed]\n" +
				"    webhook: https://example.com/apogee\n" +
				"    headers:\n" +
				"      X-Source: apogee\n" +
				"    headers-env:\n" +
				"      Authorization: TOKEN\n" +
				"    workspace: /tmp\n" +
				"\n" +
				"context-window: 8000\n",
			want: "# apogee configuration\n" +
				"\n" +
				"mode: plan\n" +
				"\n" +
				"# my own reactions\n" +
				"reactions:\n" +
				"  - id: notify\n" +
				"    on: [approval-requested]\n" +
				"    run: [notify-send, waiting]\n" +
				"    timeout: 10s\n" +
				"  - id: ci-bell\n" +
				"    on: [file-changed]\n" +
				"    run:\n" +
				"      url: https://example.com/apogee\n" +
				"      headers:\n" +
				"          X-Source: apogee\n" +
				"      headers-env:\n" +
				"          Authorization: TOKEN\n" +
				"    workspace: /tmp\n" +
				"\n" +
				"context-window: 8000\n",
		},
		{
			name: "the retired mechanisms: key, top-level and per-server, goes with it",
			given: "mechanisms:\n" +
				"  tool_use_enforcer: false\n" +
				"  decompose: true\n" +
				"servers:\n" +
				"  - name: box\n" +
				"    endpoint: http://box:1111\n" +
				"    mechanisms:\n" +
				"      validate: true\n" +
				"  - name: other\n" +
				"    endpoint: http://other:1111\n" +
				"server: box\n",
			want: "servers:\n" +
				"  - name: box\n" +
				"    endpoint: http://box:1111\n" +
				"  - name: other\n" +
				"    endpoint: http://other:1111\n" +
				"server: box\n",
		},
		{
			name: "the inert validated-sets: block goes with them",
			given: "mode: plan\n" +
				"validated-sets:\n" +
				"  enable: false\n" +
				"  alias:\n" +
				"    my-gemma: gemma-4\n" +
				"context-window: 8000\n",
			want: "mode: plan\n" +
				"context-window: 8000\n",
		},
		{
			name: "a hand-written reactions: list stays when a leftover mechanisms: key goes",
			given: "reactions:\n" +
				"  - id: bell\n" +
				"    on: [error]\n" +
				"    run: [\"true\"]\n" +
				"mechanisms:\n" +
				"  decompose: true\n" +
				"mode: plan\n",
			want: "reactions:\n" +
				"  - id: bell\n" +
				"    on: [error]\n" +
				"    run: [\"true\"]\n" +
				"mode: plan\n",
		},
		{
			name: "a hand-written reactions: list stays when the validated-sets: block goes",
			given: "validated-sets:\n" +
				"  enable: false\n" +
				"reactions:\n" +
				"  - id: bell\n" +
				"    on: [turn-finished]\n" +
				"    run: [notify-send, done]\n" +
				"    timeout: 5s\n",
			want: "reactions:\n" +
				"  - id: bell\n" +
				"    on: [turn-finished]\n" +
				"    run: [notify-send, done]\n" +
				"    timeout: 5s\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := writeMigrationConfig(t, tt.given)
			updated, note, err := migrateLegacyConfig(path, []byte(tt.given), migrationClock, true)
			if err != nil {
				t.Fatalf("migrate: %v", err)
			}
			if string(updated) != tt.want {
				t.Errorf("migrated config:\n%s\nwant:\n%s", updated, tt.want)
			}
			onDisk, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read the migrated config: %v", err)
			}
			if string(onDisk) != tt.want {
				t.Errorf("the file on disk is not what the migration returned:\n%s", onDisk)
			}
			if note == "" {
				t.Error("a rewritten config was not announced")
			}
			backup, err := os.ReadFile(path + migrationBackupSuffix)
			if err != nil {
				t.Fatalf("read the backup: %v", err)
			}
			if string(backup) != tt.given {
				t.Errorf("the backup is not the file as it was:\n%s", backup)
			}
		})
	}
}

// The folded block resolves to the SAME Reactions the old one did, read back through the loader a
// session actually starts from — which is the whole claim the fold makes, and the one a byte golden
// alone cannot prove.
func TestMigrateLegacyConfigFoldResolvesTheSameReactions(t *testing.T) {
	t.Parallel()
	given := "hooks:\n" +
		"  - name: notify\n" +
		"    events: [approval-waiting, turn-finished]\n" +
		"    command: [\"true\"]\n" +
		"    timeout: 10s\n"
	path := writeMigrationConfig(t, given)
	if _, _, err := migrateLegacyConfig(path, []byte(given), migrationClock, true); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	opts, err := LoadFileConfig(path, os.ReadFile, noNotify)
	if err != nil {
		t.Fatalf("LoadFileConfig on the migrated file: %v", err)
	}
	if len(opts.Reactions) != 1 {
		t.Fatalf("resolved %d reactions; want the one the hooks: block described: %+v",
			len(opts.Reactions), opts.Reactions)
	}
	got := opts.Reactions[0]
	if got.ID != "notify" {
		t.Errorf("id = %q; want the old name:", got.ID)
	}
	if len(got.On) != 2 || got.On[0] != domain.MomentApprovalRequested ||
		got.On[1] != domain.MomentTurnFinished {
		t.Errorf("on = %v; want the retired approval spelling rewritten and the order kept", got.On)
	}
	if got.Timeout != 10*time.Second {
		t.Errorf("timeout = %v; want the 10s the entry spelled", got.Timeout)
	}
}

// The one startup line is the user's only notice that a file they own was rewritten, so it names
// what was folded, what was stripped and where the previous bytes are — and it warns about the one
// thing a user's own SCRIPTS cannot discover for themselves, the renamed environment and payload.
func TestMigrateLegacyConfigAnnouncesTheFold(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		given   string
		want    []string
		absent  []string
		scripts bool
	}{
		{
			name: "a fold, an approval rename and a promoted mechanism",
			given: "hooks:\n  - name: notify\n    events: [approval-waiting]\n    command: [\"true\"]\n" +
				"mechanisms:\n  tool_use_enforcer: false\n",
			want: []string{
				"hooks: became reactions: (1 entries)",
				"approval-waiting is now approval-requested",
				"the retired mechanisms: key was dropped (tool_use_enforcer → tool-use-enforcer:)",
				"comments inside the old block did not survive",
			},
			scripts: true,
		},
		{
			name:  "a strip whose ids all retired outright",
			given: "mechanisms:\n  decompose: true\n  filehint: true\n",
			want: []string{
				"the retired mechanisms: key was dropped (the catalogue is empty; the seven Floor " +
					"keys are the only switches)",
			},
			absent: []string{"hooks: became reactions:", "approval-waiting", "Scripts must read",
				"validated-sets:"},
		},
		{
			name:  "the inert validated-sets: block alone",
			given: "validated-sets:\n  enable: false\n",
			want:  []string{"the inert validated-sets: key was dropped"},
			absent: []string{"hooks: became reactions:", "approval-waiting", "mechanisms:",
				"Scripts must read"},
		},
		{
			name:    "a fold with nothing retired beside it",
			given:   "hooks:\n  - name: bell\n    events: [error]\n    command: [\"true\"]\n",
			want:    []string{"hooks: became reactions: (1 entries)"},
			absent:  []string{"approval-waiting", "mechanisms:", "validated-sets:"},
			scripts: true,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := writeMigrationConfig(t, tt.given)
			_, note, err := migrateLegacyConfig(path, []byte(tt.given), migrationClock, true)
			if err != nil {
				t.Fatalf("migrate: %v", err)
			}
			for _, want := range append(tt.want, path, path+migrationBackupSuffix) {
				if !strings.Contains(note, want) {
					t.Errorf("the announcement does not carry %q: %s", want, note)
				}
			}
			for _, absent := range tt.absent {
				if strings.Contains(note, absent) {
					t.Errorf("the announcement claims %q, which this file never said: %s", absent, note)
				}
			}
			const scripts = `Scripts must read APOGEE_REACTION_* (was APOGEE_HOOK_*) and the ` +
				`payload's "reaction" field (was "hook").`
			if got := strings.Contains(note, scripts); got != tt.scripts {
				t.Errorf("the script warning is present = %v; want %v: %s", got, tt.scripts, note)
			}
			if strings.Contains(note, "\n") {
				t.Errorf("the announcement is more than one line: %s", note)
			}
		})
	}
}

// A file carrying BOTH lists is a hand migration in progress, and finishing it would either
// duplicate an id or reorder a lane the user was arranging deliberately. So it refuses, in the words
// that tell them how to finish it, and writes NOTHING — not the rewrite, not even the backup.
func TestMigrateLegacyConfigRefusesBothLists(t *testing.T) {
	t.Parallel()
	given := "hooks:\n  - name: old\n    events: [error]\n    command: [\"true\"]\n" +
		"reactions:\n  - id: new\n    on: [error]\n    run: [\"true\"]\n"
	path := writeMigrationConfig(t, given)

	_, _, err := migrateLegacyConfig(path, []byte(given), migrationClock, true)

	if err == nil {
		t.Fatal("a config carrying both lists was folded; want a refusal")
	}
	for _, want := range []string{
		"has both hooks: and reactions: — reactions: is the single list (hooks: was its earlier name)",
		"apogee did not fold hooks: in for you because reactions: already exists",
		"Move the hooks: entries into reactions: (name: → id:, events: → on:, command: or webhook: → run:) and delete hooks:.",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not carry %q: %v", want, err)
		}
	}
	assertMigrationWroteNothing(t, path, given)
}

// A file whose top level the splice cannot read — here one flow mapping, where the `hooks:` key
// shares its line with `mode:` — is REFUSED rather than left alone. Silence is the one answer it
// must not get: the schema has no `hooks:` field any more, so an unfolded block would simply stop
// being read and the entries would go quiet without ever failing.
func TestMigrateLegacyConfigRefusesAFileItCannotSplice(t *testing.T) {
	t.Parallel()
	given := "{mode: plan, hooks: [{name: notify, events: [error], command: [\"true\"]}]}\n"
	path := writeMigrationConfig(t, given)

	_, _, err := migrateLegacyConfig(path, []byte(given), migrationClock, true)

	if err == nil {
		t.Fatal("a hooks: block in a file the splice cannot read passed unnoticed; want a refusal")
	}
	if !strings.Contains(err.Error(), path) {
		t.Errorf("the refusal does not name the file it is about: %v", err)
	}
	assertMigrationWroteNothing(t, path, given)
}

// A file the migration cannot copy is not rewritten either: the backup is the user's undo, and a
// rewrite they cannot undo is worse than a refusal that names the file and says what it wanted to do.
func TestMigrateLegacyConfigRefusesWhenItCannotBackUp(t *testing.T) {
	t.Parallel()
	given := "hooks:\n  - name: notify\n    events: [error]\n    command: [\"true\"]\n"
	path := writeMigrationConfig(t, given)
	// The backup name is taken already, and backUpConfig will not overwrite somebody else's copy.
	if err := os.WriteFile(path+migrationBackupSuffix, []byte("someone else's copy\n"), 0o600); err != nil {
		t.Fatalf("seed the backup: %v", err)
	}

	_, _, err := migrateLegacyConfig(path, []byte(given), migrationClock, true)

	if err == nil {
		t.Fatal("the config was rewritten with no backup behind it; want a refusal")
	}
	if !strings.Contains(err.Error(), path) {
		t.Errorf("the refusal does not name the file it is about: %v", err)
	}
	if onDisk, readErr := os.ReadFile(path); readErr != nil || string(onDisk) != given {
		t.Errorf("the config was rewritten anyway:\n%s", onDisk)
	}
}

// The migration is idempotent by construction — the keys it folds are gone once it has run — so a
// second read of the migrated file writes nothing, announces nothing and hands the bytes straight
// back. So does a file that never carried either key.
func TestMigrateLegacyConfigLeavesAMigratedFileAlone(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name  string
		given string
	}{
		{
			name:  "a file already written in the reactions: schema",
			given: "reactions:\n  - id: notify\n    on: [error]\n    run: [\"true\"]\n",
		},
		{name: "a file carrying none of the retired keys", given: "mode: plan\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			path := writeMigrationConfig(t, tt.given)

			updated, note, err := migrateLegacyConfig(path, []byte(tt.given), migrationClock, true)

			if err != nil {
				t.Fatalf("migrate: %v", err)
			}
			if string(updated) != tt.given {
				t.Errorf("the bytes came back changed:\n%s", updated)
			}
			if note != "" {
				t.Errorf("a file nothing was done to was announced: %s", note)
			}
			assertMigrationWroteNothing(t, path, tt.given)
		})
	}
}

// The fold is a STARTUP act and only a startup act: apogee does not rewrite a config file out from
// under a running session, so a live re-read of a file that still carries `hooks:` refuses, writes
// nothing, and says what a restart would do. The sentence is pinned whole because it is the one the
// user meets on a `/settings` apply.
func TestLoadFileConfigRefusesTheHooksBlockWithoutRewritingIt(t *testing.T) {
	t.Parallel()
	given := "hooks:\n  - name: notify\n    events: [error]\n    command: [\"true\"]\n"
	path := writeMigrationConfig(t, given)

	_, err := LoadFileConfig(path, os.ReadFile, noNotify)

	if err == nil {
		t.Fatal("a live re-read folded a hooks: block; want a refusal that writes nothing")
	}
	want := "apogee: " + path + " still has a hooks: block, and apogee does not rewrite a config " +
		"file while a session is running — hooks: becomes reactions: at startup. Restart apogee to " +
		"let it fold the block in, or move the entries into reactions: yourself (name: → id:, " +
		"events: → on:, command: or webhook: → run:)."
	if err.Error() != want {
		t.Errorf("refusal =\n%q\nwant\n%q", err, want)
	}
	assertMigrationWroteNothing(t, path, given)
}

// A live re-read never writes, whichever retired shape the file carries. A `mechanisms:` or
// `validated-sets:` key is left exactly where it is rather than refused over: neither key is read by
// anything either way, and the strip is a write a running session may not make. The retired
// top-level quadruple is REFUSED — with the startup refusal and its paste-able replacement, plus
// "a session is running" as the reason — because a working `endpoint:` that silently stopped being
// read is the one outcome the sniff exists to prevent; and the refusal, like the `hooks:` one,
// leaves the file and the apogee home exactly as it found them. The sentence is pinned whole
// because it is the one the user meets on a `/settings` apply.
func TestLoadFileConfigLeavesTheRetiredKeysToStartup(t *testing.T) {
	t.Parallel()
	tests := []struct {
		given       string
		wantRefusal string
	}{
		{given: "mechanisms:\n  grammar: true\n"},
		{given: "validated-sets:\n  enable: false\n"},
		{
			given: "endpoint: http://x\n",
			wantRefusal: "apogee: %s still uses the retired top-level endpoint:/api-key:/host-alias:/model: " +
				"keys — the servers: list is now the single definition of the servers you run models on.\n\n" +
				"apogee did not fold them in for you because apogee does not rewrite a config file while a " +
				"session is running — the fold happens at startup, so restarting apogee makes it for you.\n\n" +
				"Delete those keys and put this in their place:\n\n" +
				"servers:\n  - name: x\n    endpoint: http://x\n\nserver: x\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.given, func(t *testing.T) {
			t.Parallel()
			path := writeMigrationConfig(t, tt.given)

			_, err := LoadFileConfig(path, os.ReadFile, noNotify)

			switch {
			case tt.wantRefusal == "" && err != nil:
				t.Fatalf("LoadFileConfig: %v — a live re-read must not refuse over a key "+
					"it may not strip", err)
			case tt.wantRefusal != "" && err == nil:
				t.Fatal("a live re-read folded the retired quadruple; want a refusal that writes nothing")
			case tt.wantRefusal != "" && err.Error() != fmt.Sprintf(tt.wantRefusal, path):
				t.Errorf("refusal =\n%q\nwant\n%q", err, fmt.Sprintf(tt.wantRefusal, path))
			}
			assertMigrationWroteNothing(t, path, tt.given)
		})
	}
}

// A file carrying none of the retired keys is not rewritten at all: the migration is a write, and a
// configuration that has nothing to migrate must come back byte-identical with no backup beside it.
func TestMigrateLegacyConfigLeavesAModernFileAlone(t *testing.T) {
	t.Parallel()
	given := "mode: plan\nreactions:\n  - id: bell\n    on: [error]\n    run: [\"true\"]\n"
	path := writeMigrationConfig(t, given)

	updated, note, err := migrateLegacyConfig(path, []byte(given), migrationClock, true)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if string(updated) != given {
		t.Errorf("a file with nothing to migrate was rewritten:\n%s", updated)
	}
	if note != "" {
		t.Errorf("a file with nothing to migrate was announced: %q", note)
	}
	assertMigrationWroteNothing(t, path, given)
}

// assertMigrationWroteNothing holds the "no write at all" half of a refusal: the config is the file
// it was, and no backup was left beside it.
func assertMigrationWroteNothing(t *testing.T, path, given string) {
	t.Helper()
	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the config: %v", err)
	}
	if string(onDisk) != given {
		t.Errorf("the config was rewritten:\n%s", onDisk)
	}
	if _, err := os.Stat(path + migrationBackupSuffix); err == nil {
		t.Error("a backup was written for a rewrite that never happened")
	}
}

// Every way the edit could be wrong is caught before a byte reaches the disk. The transaction makes
// each of these unreachable in practice, which is the point: the verify is asked its question
// directly so the three answers stay pinned even when nothing can produce them.
func TestVerifyReactionsFoldRefusesEachWayTheEditCouldBeWrong(t *testing.T) {
	t.Parallel()

	entry := reactionConfig{ID: "notify", On: []string{"error"}, Run: []any{"true"}}
	folded := fileConfig{Reactions: []reactionConfig{entry}}
	want, err := toReactions(folded.Reactions)
	if err != nil {
		t.Fatalf("resolve the wanted list: %v", err)
	}

	for _, tt := range []struct {
		name    string
		before  fileConfig
		after   fileConfig
		updated string
		want    string
	}{
		{
			name:    "a retired block survived the edit",
			after:   folded,
			updated: "hooks:\n  - name: notify\n    events: [error]\n    command: [\"true\"]\n",
			want:    "would have left one of the retired blocks behind",
		},
		{
			name:    "the folded block fires something else",
			after:   fileConfig{Reactions: []reactionConfig{{ID: "other", On: []string{"error"}, Run: []any{"true"}}}},
			updated: "reactions:\n  - id: other\n    on: [error]\n    run: [\"true\"]\n",
			want:    "does not fire what the hooks: block fired",
		},
		{
			name:    "another setting moved with it",
			before:  fileConfig{Mode: "plan"},
			after:   fileConfig{Reactions: folded.Reactions, Mode: "auto"},
			updated: "mode: auto\nreactions:\n  - id: notify\n    on: [error]\n    run: [\"true\"]\n",
			want:    "changed more than hooks:, reactions:, mechanisms: and validated-sets:",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := verifyReactionsFold(tt.before, tt.after, []byte(tt.updated), want)

			if err == nil {
				t.Fatalf("the verify passed %s; want a refusal carrying %q", tt.name, tt.want)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("refusal = %q; want it to carry %q", err, tt.want)
			}
		})
	}
}
