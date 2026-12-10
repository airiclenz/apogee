package main

// The start-up key migration from the composition root's side (keymigrate.go): which entries are
// candidates, what a machine with no store is told instead, and — the part that touches a real
// credential — that the move writes, reads back and only then rewrites.
//
// The store is faked through the consumer-side interface, so the sequence can be exercised on any
// machine; what its ReadCmd hands back is a real command line (the keysource_test.go fixture), so
// the read-back verification runs the resolver's actual exec path rather than a stub of it.

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/config"
	"github.com/airiclenz/apogee/internal/heartbeat"
	"github.com/airiclenz/apogee/internal/keystore"
	"github.com/airiclenz/apogee/internal/run"
)

// fakeStore is a secret store that records what it was asked to do AND what the config file looked
// like at that moment — which is how the write → verify → rewrite ORDER is proved rather than
// merely the fact that all three happened.
type fakeStore struct {
	t          *testing.T
	configPath string
	steps      []string
	stored     map[string]string
	writeErr   error
	// handBack overrides what the read-back command prints, for the case the store gives back
	// something other than what went in.
	handBack string
}

func (f *fakeStore) Name() string { return "Fake Store" }

func (f *fakeStore) Write(entry, key string) error {
	f.steps = append(f.steps, "write:"+f.configState())
	if f.writeErr != nil {
		return f.writeErr
	}
	if f.stored == nil {
		f.stored = map[string]string{}
	}
	f.stored[entry] = key
	return nil
}

func (f *fakeStore) ReadCmd(entry string) string {
	f.steps = append(f.steps, "read:"+f.configState())
	key := f.stored[entry]
	if f.handBack != "" {
		key = f.handBack
	}
	return keyCommandFor(f.t, key)
}

// configState says whether the entry in the config file still carries its literal key or has been
// pointed at a command — the one bit each step is stamped with.
func (f *fakeStore) configState() string {
	data, err := os.ReadFile(f.configPath)
	if err != nil {
		return "unreadable"
	}
	if strings.Contains(string(data), "api-key-cmd:") {
		return "command"
	}
	return "literal"
}

// plaintextConfig writes an apogee home whose one server carries its key in the file, and returns
// the home and the config path.
func plaintextConfig(t *testing.T, body string) (string, string) {
	t.Helper()
	home := t.TempDir()
	path := filepath.Join(home, "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config.yaml: %v", err)
	}
	return home, path
}

// onePlaintextServer is the file the migration is offered over: a commented entry with a literal
// key, so the rewrite has neighbouring lines to leave alone.
const onePlaintextServer = "# the box under the desk\nservers:\n" +
	"  - name: workstation\n    endpoint: http://127.0.0.1:1111\n" +
	"    api-key: sk-plain-as-day   # from the provider's console\n" +
	"    max-output-tokens: 4096\nserver: workstation\n"

// Only an entry whose key is IN the file is a candidate: a command or a variable source has nothing
// to move, and the marker is the human's own "never", which must not keep being reported.
func TestPlaintextKeyEntriesNamesOnlyTheKeysInTheFile(t *testing.T) {
	t.Parallel()

	servers := []config.ServerEntry{
		{Name: "workstation", APIKey: "sk-plain"},
		{Name: "by-command", APIKeyCmd: "pass show apogee/work"},
		{Name: "by-variable", APIKeyEnv: "APOGEE_WORK_KEY"},
		{Name: "acknowledged", APIKey: "sk-plain", PlaintextKeyOK: true},
		{Name: "keyless"},
		{Name: "  ", APIKey: "sk-plain"},
		{Name: "laptop", APIKey: "sk-also-plain"},
	}

	got := plaintextKeyEntries(servers)

	want := []string{"workstation", "laptop"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("candidates = %v; want %v — in the file's own order", got, want)
	}
}

// The notice a run with no offer to make gives names the entries and every alternative their owner
// can reach without apogee's help, it names the file this run actually read, and it carries the
// caller's own reason rather than a reason of its own — the two drivers do not share one.
func TestPlaintextKeyNoticeNamesTheEntriesAndTheAlternatives(t *testing.T) {
	t.Parallel()

	notice := plaintextKeyNotice("/somewhere/else/config.yaml", "this run cannot offer anything better",
		[]string{"workstation", "laptop"})

	for _, want := range []string{
		"workstation", "laptop", "/somewhere/else/config.yaml",
		"this run cannot offer anything better",
		"api-key-env", "api-key-cmd", "chmod 600", "plaintext-key-ok",
	} {
		if !strings.Contains(notice, want) {
			t.Errorf("notice does not mention %q:\n%s", want, notice)
		}
	}
}

// The flag half of the same bargain: the notice names every entry the file still flags, the file
// this run actually read, and the one edit that replaces the flag. It is pinned whole because the
// wording is ratified — and because what it must NOT say is as load-bearing as what it does: a stale
// flag and a set root `sub-agents-server:` key can stand in the same file, so a sentence claiming
// where delegations run today would be wrong for exactly the configs most likely to carry both.
func TestSubAgentsFlagNoticeNamesTheEntriesAndTheReplacement(t *testing.T) {
	t.Parallel()

	notice := subAgentsFlagNotice("/somewhere/else/config.yaml", []string{"cheaper", "spare"})

	want := "apogee: cheaper, spare still carries the retired sub-agents: true flag in " +
		"/somewhere/else/config.yaml, and headless runs never prompt, so apogee cannot offer to " +
		"migrate it. The flag no longer routes anything — set sub-agents-server: <entry> at the " +
		"root of the file and drop the flag."
	if notice != want {
		t.Errorf("notice =\n%s\nwant\n%s", notice, want)
	}
}

// The one producer both unattended Drivers print from: each notice appears exactly when its
// condition holds, plaintext first, and in the Driver's own words. The clauses are spelled out
// literally rather than read from the constants, so the headless bytes stay pinned to what
// TestSubAgentsFlagNoticeNamesTheEntriesAndTheReplacement pins and the daemon's cannot drift unseen.
// The last case is the one a shared producer could get wrong: a flag scan that cannot read the file
// must not take the plaintext notice down with it.
func TestConfigHygieneNoticesPerDriver(t *testing.T) {
	t.Parallel()

	const (
		plainYAML = "servers:\n  - name: testbox\n    endpoint: http://127.0.0.1:1111\nserver: testbox\n"
		plainKey  = "sk-plain-as-day"
	)
	drivers := []struct {
		name            string
		neverPrompts    string
		plaintextReason string
		flagClause      string
	}{
		{
			name:            "headless",
			neverPrompts:    neverPromptsHeadless,
			plaintextReason: "headless runs never prompt, so apogee cannot offer to move it into a secret store",
			flagClause:      "headless runs never prompt",
		},
		{
			name:            "daemon",
			neverPrompts:    neverPromptsDaemon,
			plaintextReason: "the daemon never prompts, so apogee cannot offer to move it into a secret store",
			flagClause:      "the daemon never prompts",
		},
	}
	cases := []struct {
		name          string
		servers       []config.ServerEntry
		fileYAML      string
		unreadable    bool
		wantPlaintext []string
		wantFlag      []string
		wantErr       bool
	}{
		{
			name:          "a plaintext key",
			servers:       []config.ServerEntry{{Name: "workstation", APIKey: plainKey}},
			fileYAML:      plainYAML,
			wantPlaintext: []string{"workstation"},
		},
		{
			name:     "a plaintext key the human acknowledged",
			servers:  []config.ServerEntry{{Name: "workstation", APIKey: plainKey, PlaintextKeyOK: true}},
			fileYAML: plainYAML,
		},
		{
			name:     "a retired sub-agents flag",
			servers:  []config.ServerEntry{{Name: "testbox"}, {Name: "cheaper"}},
			fileYAML: subAgentsFlagYAML,
			wantFlag: []string{"cheaper"},
		},
		{
			name:          "both",
			servers:       []config.ServerEntry{{Name: "testbox", APIKey: plainKey}, {Name: "cheaper"}},
			fileYAML:      subAgentsFlagYAML,
			wantPlaintext: []string{"testbox"},
			wantFlag:      []string{"cheaper"},
		},
		{
			name:     "neither",
			servers:  []config.ServerEntry{{Name: "testbox"}},
			fileYAML: plainYAML,
		},
		{
			name:          "a plaintext key over a file the flag scan cannot read",
			servers:       []config.ServerEntry{{Name: "workstation", APIKey: plainKey}},
			unreadable:    true,
			wantPlaintext: []string{"workstation"},
			wantErr:       true,
		},
	}

	for _, driver := range drivers {
		for _, tc := range cases {
			t.Run(driver.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				path := filepath.Join(t.TempDir(), "config.yaml")
				if tc.unreadable {
					// A directory where the file should be: present, so not the scan's "no file"
					// silence, and unreadable as a file on every OS.
					if err := os.Mkdir(path, 0o700); err != nil {
						t.Fatalf("make the unreadable config: %v", err)
					}
				} else if err := os.WriteFile(path, []byte(tc.fileYAML), 0o600); err != nil {
					t.Fatalf("write the config: %v", err)
				}
				var want []string
				if len(tc.wantPlaintext) > 0 {
					want = append(want, plaintextKeyNotice(path, driver.plaintextReason, tc.wantPlaintext))
				}
				if len(tc.wantFlag) > 0 {
					want = append(want, "apogee: "+strings.Join(tc.wantFlag, ", ")+" still carries the "+
						"retired sub-agents: true flag in "+path+", and "+driver.flagClause+", so apogee "+
						"cannot offer to migrate it. The flag no longer routes anything — set "+
						"sub-agents-server: <entry> at the root of the file and drop the flag.")
				}

				got, err := configHygieneNotices(tc.servers, path, driver.neverPrompts)

				if (err != nil) != tc.wantErr {
					t.Errorf("err = %v; want an error: %v", err, tc.wantErr)
				}
				if strings.Join(got, "\n") != strings.Join(want, "\n") || len(got) != len(want) {
					t.Errorf("notices =\n%q\nwant\n%q", got, want)
				}
			})
		}
	}
}

// The move in full, in order: the secret reaches the store while the file still holds the literal,
// the read-back command is built while it still does, and only afterwards is the entry rewritten —
// into an ordinary `api-key-cmd:` line the config package validates like any other.
func TestMigrateKeyWritesVerifiesThenRewrites(t *testing.T) {
	_, path := plaintextConfig(t, onePlaintextServer)
	store := &fakeStore{t: t, configPath: path}

	if err := migrateKey(store, path, "workstation", "sk-plain-as-day", ""); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	if len(store.steps) != 2 || store.steps[0] != "write:literal" || store.steps[1] != "read:literal" {
		t.Errorf("steps = %v; want the store written and read back before the file is touched", store.steps)
	}
	if got := store.stored["workstation"]; got != "sk-plain-as-day" {
		t.Errorf("the store holds %q; want the key that was in the file", got)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the rewritten config: %v", err)
	}
	body := string(data)
	// The literal LINE is what has to be gone. The fixture's read-back command happens to carry the
	// key as an argument (a real store's does not), so the key's text alone is not the assertion.
	if strings.Contains(body, "api-key: sk-plain-as-day") {
		t.Errorf("the literal key line is still in the file:\n%s", body)
	}
	if !strings.Contains(body, "api-key-cmd:") {
		t.Errorf("the entry was not pointed at the store:\n%s", body)
	}
	for _, keep := range []string{"# the box under the desk", "max-output-tokens: 4096",
		"# from the provider's console"} {
		if !strings.Contains(body, keep) {
			t.Errorf("the rewrite lost %q:\n%s", keep, body)
		}
	}

	layer, err := config.LoadFileConfig(path, os.ReadFile, func(string) {})
	if err != nil {
		t.Fatalf("the rewritten config does not load: %v", err)
	}
	if err := config.ValidateServers(layer.Servers); err != nil {
		t.Errorf("the rewritten config does not validate: %v", err)
	}
	if got := layer.Servers[0]; got.APIKey != "" || got.APIKeyCmd == "" {
		t.Errorf("the entry reads back as %+v; want exactly one source, the command", got)
	}
}

// A store that hands back something other than what went in aborts the migration BEFORE the file is
// touched: the entry keeps the literal key that still works, and the message says so.
func TestMigrateKeyAbortsBeforeRewriteOnAVerifyMismatch(t *testing.T) {
	_, path := plaintextConfig(t, onePlaintextServer)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the config: %v", err)
	}
	store := &fakeStore{t: t, configPath: path, handBack: "sk-something-else"}

	err = migrateKey(store, path, "workstation", "sk-plain-as-day", "")
	if err == nil {
		t.Fatal("a read-back mismatch was accepted; the config would point at a key nobody stored")
	}
	if !strings.Contains(err.Error(), "workstation") || !strings.Contains(err.Error(), "left alone") {
		t.Errorf("error = %v; want the entry named and the file said to be untouched", err)
	}

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the config again: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("the config was rewritten despite the mismatch:\n%s", after)
	}
}

// A store that refuses the write never gets as far as reading anything back, and never touches the
// file either.
func TestMigrateKeyStopsAtAFailedStoreWrite(t *testing.T) {
	_, path := plaintextConfig(t, onePlaintextServer)
	store := &fakeStore{t: t, configPath: path, writeErr: errors.New("the keychain is locked")}

	err := migrateKey(store, path, "workstation", "sk-plain-as-day", "")
	if err == nil || !strings.Contains(err.Error(), "the keychain is locked") {
		t.Fatalf("error = %v; want the store's own refusal", err)
	}
	if len(store.steps) != 1 {
		t.Errorf("steps = %v; want nothing after the failed write", store.steps)
	}
	if data, _ := os.ReadFile(path); !strings.Contains(string(data), "api-key: sk-plain-as-day") {
		t.Errorf("the file changed after a failed write:\n%s", data)
	}
}

// wiringFor is a rootWiring with just the two things the key-migration decision reads: the resolved
// options and the config root.
func wiringFor(home string, servers []config.ServerEntry) *rootWiring {
	return &rootWiring{opts: config.Options{Servers: servers}, roots: stateRoots{config: home}}
}

// With a store that can complete the move, the offer is recorded for the renderer and nothing is
// said on stderr — the question is the pane, not a sentence nobody can answer.
func TestPrepareKeyMigrationRaisesTheOfferWithAStore(t *testing.T) {
	t.Parallel()

	w := wiringFor(t.TempDir(), []config.ServerEntry{
		{Name: "workstation", APIKey: "sk-plain"},
		{Name: "by-command", APIKeyCmd: "pass show apogee/work"},
	})
	store := &fakeStore{t: t}
	var notices bytes.Buffer

	w.prepareKeyMigration(func(string) (secretStore, error) { return store, nil }, &notices)

	if w.keyOffer.StoreName != store.Name() {
		t.Errorf("offer store = %q; want the store's own name", w.keyOffer.StoreName)
	}
	if got := w.keyOffer.Entries; len(got) != 1 || got[0] != "workstation" {
		t.Errorf("offer entries = %v; want the one entry with a key in the file", got)
	}
	if w.secrets == nil {
		t.Error("the store was not kept; the answer seams would be unwired")
	}
	if notices.Len() != 0 {
		t.Errorf("a machine that CAN be offered the move was told to do it by hand: %q", notices.String())
	}
	if w.keyMigrator() == nil || w.plaintextKeyKeeper() == nil {
		t.Error("the answer seams are nil on a run that raised the offer")
	}
}

// Without one, nothing is asked and the notice is the whole answer — an offer apogee cannot
// complete is worse than no offer.
func TestPrepareKeyMigrationNoticesWithoutAStore(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	w := wiringFor(home, []config.ServerEntry{{Name: "workstation", APIKey: "sk-plain"}})
	var notices bytes.Buffer

	w.prepareKeyMigration(func(string) (secretStore, error) { return nil, keystore.ErrNoStore }, &notices)

	if w.keyOffer.StoreName != "" || len(w.keyOffer.Entries) != 0 {
		t.Errorf("offer = %+v; want none where the move cannot be completed", w.keyOffer)
	}
	if w.keyMigrator() != nil || w.plaintextKeyKeeper() != nil {
		t.Error("the answer seams are wired on a run with no store to answer into")
	}
	if got := notices.String(); !strings.Contains(got, "workstation") ||
		!strings.Contains(got, filepath.Join(home, "config.yaml")) {
		t.Errorf("notice = %q; want the entry and the file named", got)
	}
	// This path — and only this path — has actually asked the machine, so it is the only one allowed
	// to say the machine has nothing to offer.
	if got := notices.String(); !strings.Contains(got, "has no secret store apogee can move it into") {
		t.Errorf("notice = %q; want the probe-failed reason", got)
	}
}

// A probe that FAILED rather than finding nothing puts its own sentence in the notice — the case
// that produces one is a store tool the exec fence refused, and telling that operator "this machine
// has no secret store" would report a PATH entry pointing into their workspace as a fact about their
// platform. The probe is measured against the run's RESOLVED workspace root — the fence root a
// startup launch has, there being no confinement box yet — and not the `--workspace` option, which
// may be empty or relative and is no root to compare an absolute program path against.
func TestPrepareKeyMigrationCarriesAProbeRefusalIntoTheNotice(t *testing.T) {
	t.Parallel()

	home := t.TempDir()
	w := wiringFor(home, []config.ServerEntry{{Name: "workstation", APIKey: "sk-plain"}})
	w.roots.workspace = t.TempDir()
	w.opts.Workspace = "." // the raw option, deliberately not what the fence is measured against
	refusal := errors.New("keystore: refusing to run the secret store tool /ws/bin/secret-tool")
	var fenced string
	var notices bytes.Buffer

	w.prepareKeyMigration(func(root string) (secretStore, error) { fenced = root; return nil, refusal }, &notices)

	if got := notices.String(); !strings.Contains(got, refusal.Error()) {
		t.Errorf("notice = %q; want the probe's own sentence, not the absent-store one", got)
	}
	if got := notices.String(); strings.Contains(got, reasonNoStore) {
		t.Errorf("notice = %q; a refused store tool was reported as a machine with no store", got)
	}
	if fenced != w.roots.workspace {
		t.Errorf("probe fenced against %q; want the run's resolved workspace root %q", fenced, w.roots.workspace)
	}
}

// A config with no plaintext key asks nothing, says nothing, and does not even probe: the Linux
// probe is a subprocess on the start-up path, and a run with nothing to offer has no use for it.
func TestPrepareKeyMigrationSkipsTheProbeWithNothingToOffer(t *testing.T) {
	t.Parallel()

	w := wiringFor(t.TempDir(), []config.ServerEntry{
		{Name: "by-command", APIKeyCmd: "pass show apogee/work"},
		{Name: "acknowledged", APIKey: "sk-plain", PlaintextKeyOK: true},
	})
	var notices bytes.Buffer
	probed := false

	w.prepareKeyMigration(func(string) (secretStore, error) { probed = true; return nil, keystore.ErrNoStore }, &notices)

	if probed {
		t.Error("the secret store was probed for a config with nothing to migrate")
	}
	if notices.Len() != 0 {
		t.Errorf("a config with nothing to migrate was told about it: %q", notices.String())
	}
}

// The migrator seam resolves the key off the entry it was asked about, and refuses a name that no
// longer carries one rather than storing an empty secret.
func TestKeyMigratorRefusesAnEntryWithNoPlaintextKey(t *testing.T) {
	t.Parallel()

	w := wiringFor(t.TempDir(), []config.ServerEntry{{Name: "by-command", APIKeyCmd: "pass show x"}})
	w.secrets = &fakeStore{t: t}

	_, err := w.keyMigrator()("by-command")
	if err == nil || !strings.Contains(err.Error(), "by-command") {
		t.Fatalf("error = %v; want a refusal naming the entry", err)
	}
}

// Both answers to the key offer rewrite a `servers:` entry, and that rewrite is apogee's own: the
// watcher's next re-read must report nothing for it (ADR 0041 decision 8), which is what the
// baseline re-take inside each seam is for. Without it the answer came back as "config changed on
// disk — applied: servers", and the servers reload ran for an edit nobody made.
func TestKeyOfferAnswersAreNotExternalEdits(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		seam    func(w *rootWiring) func(string) (string, error)
		written string
	}{
		{"the move into the store", (*rootWiring).keyMigrator, "api-key-cmd:"},
		{"the never-for-this-entry marker", (*rootWiring).plaintextKeyKeeper, "plaintext-key-ok: true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home, path := plaintextConfig(t, onePlaintextServer)
			w := wiringFor(home, []config.ServerEntry{
				{Name: "workstation", Endpoint: "http://127.0.0.1:1111", APIKey: "sk-plain-as-day"},
			})
			w.opts.ConfigDir = home
			w.externalEdits = newExternalEdit(w.opts, config.ProjectOffer{}, home, func(string) string { return "" })
			w.secrets = &fakeStore{t: t, configPath: path}

			if _, err := tc.seam(w)("workstation"); err != nil {
				t.Fatalf("the answer seam: %v", err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read the rewritten config: %v", err)
			}
			if !strings.Contains(string(data), tc.written) {
				t.Fatalf("the answer did not land %q:\n%s", tc.written, data)
			}
			reload, err := w.externalEdits.changed()
			if err != nil {
				t.Fatalf("the external-edit watcher: %v", err)
			}
			if len(reload.Applied) != 0 {
				t.Errorf("the watcher reported %+v for apogee's own rewrite", reload.Applied)
			}
		})
	}
}

// A headless run is TOLD about a plaintext key and never asked about one: the notice reaches
// stderr, where it cannot contaminate the answer, and the run proceeds exactly as it would have.
func TestHeadlessNoticesPlaintextKeysAndNeverPrompts(t *testing.T) {
	stub := &stubRunner{res: run.Result{FinalText: "ok", Turns: 1}}
	t.Setenv(config.EnvMode, "")
	// The run beats its server for real, so the file names a stubllm upstream in place of the pinned
	// port; the rest of the file — the commented plaintext key above all — is onePlaintextServer's.
	srv := headlessBeatServer(t)
	home, path := plaintextConfig(t, strings.Replace(onePlaintextServer, testServerEndpoint, srv.URL, 1))

	cmd := newHeadlessCommandWith(headlessDeps{runner: stub.once})
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"--config", home, "--workspace", t.TempDir(), "--no-save", "hi"})

	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("headless: %v\n%s", err, errOut.String())
	}

	if got := errOut.String(); !strings.Contains(got, "workstation") ||
		!strings.Contains(got, "api-key-env") {
		t.Errorf("stderr = %q; want the plaintext-key notice", got)
	}
	// The reason has to be the true one for THIS driver: a headless run never probes, so it cannot
	// claim the machine has no store — it may well have one, and the human would go looking for a
	// missing keyring instead of reading on.
	if got := errOut.String(); !strings.Contains(got, "headless runs never prompt") {
		t.Errorf("stderr = %q; want the headless reason for the notice", got)
	}
	if got := errOut.String(); strings.Contains(got, "has no secret store") {
		t.Errorf("stderr = %q; the headless notice claims a machine it never probed has no store", got)
	}
	if strings.Contains(out.String(), "workstation") {
		t.Errorf("the notice contaminated the answer: %q", out.String())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the config: %v", err)
	}
	if !strings.Contains(string(data), "api-key: sk-plain-as-day") {
		t.Errorf("an unattended run edited the config it was only meant to report on:\n%s", data)
	}
}

// A headless run is TOLD about a retired sub-agents flag and never asked about one. The offer is a
// rootWiring's (prepareSubAgentsMigration), and this driver builds none — so without the notice the
// flag would go on routing nothing, in silence, for as long as the config is only driven this way.
// The wording itself is pinned by TestSubAgentsFlagNoticeNamesTheEntriesAndTheReplacement; what is
// asserted here is that the sentence reaches stderr naming the entry and the file this run read,
// leaves the answer alone, and edits nothing.
func TestHeadlessNoticesTheRetiredSubAgentsFlagAndNeverPrompts(t *testing.T) {
	stub := &stubRunner{res: run.Result{FinalText: "ok", Turns: 1}}
	t.Setenv(config.EnvMode, "")
	// The run beats its server for real, so the bound entry names a stubllm upstream in place of the
	// pinned port; the retired flag rides on the other entry exactly as subAgentsFlagYAML writes it.
	srv := headlessBeatServer(t)
	configYAML := strings.Replace(subAgentsFlagYAML, testServerEndpoint, srv.URL, 1)
	home := testConfigHomeOn(t, srv, configYAML)
	path := filepath.Join(home, "config.yaml")

	cmd := newHeadlessCommandWith(headlessDeps{runner: stub.once})
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetArgs([]string{"--config", home, "--workspace", t.TempDir(), "--no-save", "hi"})

	if err := cmd.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("headless: %v\n%s", err, errOut.String())
	}

	if got := errOut.String(); !strings.Contains(got, subAgentsFlagNotice(path, []string{"cheaper"})) {
		t.Errorf("stderr = %q; want the retired-flag notice for %q", got, path)
	}
	if strings.Contains(out.String(), "cheaper") {
		t.Errorf("the notice contaminated the answer: %q", out.String())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the config: %v", err)
	}
	if string(data) != configYAML {
		t.Errorf("an unattended run edited the config it was only meant to report on:\n%s", data)
	}
}

// ----------------------------------------------------------------------------
// The start-up sub-agents-flag migration (ADR 0045)
// ----------------------------------------------------------------------------

// subAgentsFlagYAML is a config still written the retired way: two entries, the second flagged as the
// Sub-agent server with a key nothing decodes any more.
const subAgentsFlagYAML = "servers:\n  - name: testbox\n    endpoint: http://127.0.0.1:1111\n" +
	"  - name: cheaper\n    endpoint: http://127.0.0.1:3333\n    sub-agents: true\nserver: testbox\n"

// The detection reads the FILE, because the struct has no field to find the retired key in — and it
// wires the answer seam exactly when it found something to ask about.
func TestPrepareSubAgentsMigrationNamesTheFlaggedEntries(t *testing.T) {
	t.Parallel()

	t.Run("a config still carrying the flag", func(t *testing.T) {
		t.Parallel()
		home := testConfigHome(t, subAgentsFlagYAML)
		w := wiringFor(home, nil)

		w.prepareSubAgentsMigration()

		if got := w.subAgentsFlagged; len(got) != 1 || got[0] != "cheaper" {
			t.Errorf("flagged entries = %v; want the one entry the file flags", got)
		}
		if w.subAgentsMigrator() == nil {
			t.Error("the answer seam is nil on a run that found the retired flag")
		}
	})

	t.Run("a config written since the key was retired", func(t *testing.T) {
		t.Parallel()
		w := wiringFor(testConfigHome(t, ""), nil)

		w.prepareSubAgentsMigration()

		if len(w.subAgentsFlagged) != 0 {
			t.Errorf("flagged entries = %v; want none", w.subAgentsFlagged)
		}
		if w.subAgentsMigrator() != nil {
			t.Error("the answer seam is wired on a run with nothing to migrate")
		}
	})
}

// The answer is one edit and one apply (ADR 0037): the file loses the retired flag and gains the root
// key, and THIS session's delegations move onto the named entry rather than waiting for the next
// start-up. The path it reports is the file it rewrote, so the confirmation can name it.
func TestSubAgentsMigratorRewritesThenRetargets(t *testing.T) {
	t.Parallel()

	home := testConfigHome(t, subAgentsFlagYAML)
	entries := []config.ServerEntry{
		{Name: "testbox", Endpoint: "http://127.0.0.1:1111"},
		{Name: "cheaper", Endpoint: "http://127.0.0.1:3333"},
	}
	w := wiringFor(home, entries)
	w.opts.ConfigDir = home
	w.externalEdits = newExternalEdit(w.opts, config.ProjectOffer{}, home, func(string) string { return "" })
	w.delegation = retargetableWiring(t, entries[0], entries,
		heartbeat.Beat{State: heartbeat.Up, ActiveModel: "cheap-7b"}, &delegationSpy{}, &noticeSpy{})
	w.prepareSubAgentsMigration()

	path, err := w.subAgentsMigrator()("cheaper")
	if err != nil {
		t.Fatalf("the migration seam: %v", err)
	}
	if want := filepath.Join(home, "config.yaml"); path != want {
		t.Errorf("reported path = %q; want the config it rewrote (%q)", path, want)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the migrated config: %v", err)
	}
	if strings.Contains(string(data), "sub-agents: true") {
		t.Errorf("the retired flag survived the migration:\n%s", data)
	}
	if !strings.Contains(string(data), "sub-agents-server: cheaper") {
		t.Errorf("the root key did not land:\n%s", data)
	}
	if w.delegation.target != "cheaper" {
		t.Errorf("the session still delegates to %q; the answer has to be in force now", w.delegation.target)
	}
	// The watcher must see nothing for a write apogee itself just made (ADR 0041 decision 8), which
	// is what the baseline refresh inside the seam is for.
	reload, err := w.externalEdits.changed()
	if err != nil {
		t.Fatalf("the external-edit watcher: %v", err)
	}
	if len(reload.Applied) != 0 {
		t.Errorf("the watcher reported %+v for apogee's own migration write", reload.Applied)
	}
}

// A name no entry carries is refused with nothing written and nothing retargeted: the writer
// validates before it persists, so a failed answer leaves both the file and the session as they were.
func TestSubAgentsMigratorRefusesAnUnknownEntry(t *testing.T) {
	t.Parallel()

	home := testConfigHome(t, subAgentsFlagYAML)
	entries := []config.ServerEntry{{Name: "testbox", Endpoint: "http://127.0.0.1:1111"}}
	w := wiringFor(home, entries)
	w.opts.ConfigDir = home
	w.externalEdits = newExternalEdit(w.opts, config.ProjectOffer{}, home, func(string) string { return "" })
	w.delegation = retargetableWiring(t, entries[0], entries,
		heartbeat.Beat{State: heartbeat.Up}, &delegationSpy{}, &noticeSpy{})
	w.subAgentsFlagged = []string{"gone"}

	if _, err := w.subAgentsMigrator()("gone"); err == nil {
		t.Fatal("a name no entry carries was migrated")
	}
	data, err := os.ReadFile(filepath.Join(home, "config.yaml"))
	if err != nil {
		t.Fatalf("read the config back: %v", err)
	}
	if string(data) != subAgentsFlagYAML {
		t.Errorf("the refused migration rewrote the file:\n%s", data)
	}
}

// ----------------------------------------------------------------------------
// Both offers, through the composition root
// ----------------------------------------------------------------------------

// bothMigrationOffersYAML is one config file carrying BOTH start-up questions about itself: the
// first `servers:` entry's key sits in the file as plain text, and the second still spells ADR
// 0045's retired `sub-agents: true` flag.
const bothMigrationOffersYAML = "# the box under the desk\nservers:\n" +
	"  - name: workstation\n    endpoint: http://127.0.0.1:1111\n" +
	"    api-key: sk-plain-as-day   # from the provider's console\n" +
	"  - name: cheaper\n    endpoint: http://127.0.0.1:3333\n    sub-agents: true\n" +
	"server: workstation\n"

// One real config file, one runRoot, both offers on the renderer's Options. The two preparers are
// separate calls on the start-up path (wire.go) and the renderer's own test hands them hand-built
// Options, so nothing else proves that a file carrying both facts reaches the UI with both — unwire
// either preparer and this is the test that goes red.
//
// It pins the FILE-shaped pairing only. Which offer the renderer raises first, and how the second
// gives way to it, stays TestSubAgentsMigrationGivesWayToTheKeyMigration's.
//
// The plaintext entry has to ride opts.Servers as well as the fixture: runRoot is handed its
// config.Options and never re-reads the file, so the key half of the pairing is what resolution
// already produced (prepareKeyMigration) while the flag half is a raw scan of the file itself
// (prepareSubAgentsMigration) — the fixture is the only place those two can be stated together.
//
// Not parallel: it swaps the package-level probeKeyStore, which every other runRoot test reads.
func TestRunRootCarriesBothMigrationOffers(t *testing.T) {
	home := testConfigHome(t, bothMigrationOffersYAML)
	store := &fakeStore{t: t, configPath: filepath.Join(home, "config.yaml")}
	prev := probeKeyStore
	probeKeyStore = func(string) (secretStore, error) { return store, nil }
	t.Cleanup(func() { probeKeyStore = prev })

	rec := &recordingLauncher{}
	opts := config.Options{
		Endpoint:     "http://127.0.0.1:1111",
		Model:        "fake",
		StartupEntry: config.ServerEntry{Endpoint: "http://127.0.0.1:1111", Model: "fake"},
		Mode:         "ask-before",
		Workspace:    t.TempDir(),
		ConfigDir:    home,
		Servers: []config.ServerEntry{
			{Name: "workstation", Endpoint: "http://127.0.0.1:1111", APIKey: "sk-plain-as-day"},
			{Name: "cheaper", Endpoint: "http://127.0.0.1:3333"},
		},
	}

	if err := runRoot(context.Background(), opts, rec.launch); err != nil {
		t.Fatalf("runRoot: %v", err)
	}

	if got := rec.opts.KeyMigration; got.StoreName != store.Name() ||
		len(got.Entries) != 1 || got.Entries[0] != "workstation" {
		t.Errorf("KeyMigration = %+v; want the plaintext entry offered a move into %q",
			got, store.Name())
	}
	if rec.opts.Config == nil {
		t.Error("the offers arrived with no host to answer them")
	}
	if got := rec.opts.SubAgentsMigration; len(got) != 1 || got[0] != "cheaper" {
		t.Errorf("SubAgentsMigration = %v; want the one entry the same file still flags", got)
	}
}
