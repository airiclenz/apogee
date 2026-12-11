package agent

import (
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
)

// secretsAgent is a top-level Agent bound with apiKey, whose credential scrub is the live holder
// returned beside it, seeded with names, and whose operator reports land in reported.
func secretsAgent(t *testing.T, sink *recordingSink, apiKey string, names []string, reported *[]string) (*Agent, *domain.SecretEnv) {
	t.Helper()

	var mu sync.Mutex
	holder := domain.NewSecretEnv(names)
	cfg := configWithTools(sink, fakeTool{name: "w"})
	cfg.APIKey = apiKey
	cfg.SecretEnv = holder
	cfg.Report = func(msg string) {
		mu.Lock()
		defer mu.Unlock()
		*reported = append(*reported, msg)
	}
	a, err := newAgent(cfg, scriptedResponder(t))
	if err != nil {
		t.Fatalf("newAgent: %v", err)
	}
	return a, holder
}

// TestSecretValuesHoldsEnvBoundAndDelegationKeys pins what the one secret value set is made of:
// the value of every name the scrub holds, the bound API key and the Delegation target's key —
// deduplicated and longest first — and that the tools' feed on the Config answers the same set.
// The rows the old name-taking RedactSecrets carried live here now: a name nothing exported, a
// name exported empty and a blank entry each contribute nothing, because an empty value would
// match at every position and redact the whole text.
func TestSecretValuesHoldsEnvBoundAndDelegationKeys(t *testing.T) {
	// No t.Parallel: t.Setenv.
	t.Setenv("APOGEE_TEST_SECRETS_TOKEN", "sk-env-token-0001")
	t.Setenv("APOGEE_TEST_SECRETS_SAME", "sk-bound-key-00002") // the bound key again: one entry
	t.Setenv("APOGEE_TEST_SECRETS_BLANK", "")
	// t.Setenv first so the cleanup restores whatever the developer's environment held, then
	// unset: the row needs a name that is reliably absent, not merely unlikely.
	t.Setenv("APOGEE_TEST_SECRETS_ABSENT", "placeholder")
	if err := os.Unsetenv("APOGEE_TEST_SECRETS_ABSENT"); err != nil {
		t.Fatalf("unset the absent-name fixture: %v", err)
	}

	var reported []string
	a, _ := secretsAgent(t, &recordingSink{}, "sk-bound-key-00002", []string{
		"APOGEE_TEST_SECRETS_TOKEN",
		"APOGEE_TEST_SECRETS_SAME",
		"APOGEE_TEST_SECRETS_BLANK",
		"APOGEE_TEST_SECRETS_ABSENT",
		"   ",
		"",
	}, &reported)
	a.SetDelegationTarget(&DelegationTarget{Dial: domain.Dial{Endpoint: "http://grunt.local:1111", APIKey: "sk-delegation-target-key"}, Model: "cheap-4b"})

	want := []string{"sk-delegation-target-key", "sk-bound-key-00002", "sk-env-token-0001"}
	if got := a.secretValues(&a.cfg); !slices.Equal(got, want) {
		t.Errorf("secretValues = %q, want %q", got, want)
	}
	if got := a.cfg.SecretValues.Values(); !slices.Equal(got, want) {
		t.Errorf("the tools' feed answers %q, want the same set %q", got, want)
	}
	if len(reported) != 0 {
		t.Errorf("reports = %q, want none: every value is long enough", reported)
	}
}

// TestSecretValuesAreBuiltPerUse pins the per-use rule: the scrub's holder widens and the upstream
// rebinds mid-session, and the very next set — through the tools' feed, which a tool reads long
// after it was assembled — holds the widened name's value and the arrived key, never the departed
// one.
func TestSecretValuesAreBuiltPerUse(t *testing.T) {
	// No t.Parallel: t.Setenv.
	t.Setenv("APOGEE_TEST_SECRETS_ADOPTED", "sk-adopted-token-1")

	var reported []string
	a, holder := secretsAgent(t, &recordingSink{}, "sk-departed-key-1", nil, &reported)
	feed := a.cfg.SecretValues

	if got := feed.Values(); !slices.Equal(got, []string{"sk-departed-key-1"}) {
		t.Fatalf("set at construction = %q, want the bound key alone", got)
	}

	holder.Widen([]string{"APOGEE_TEST_SECRETS_ADOPTED"})
	if err := a.SwitchUpstream(UpstreamSpec{Dial: domain.Dial{Endpoint: "http://other.local:2222", APIKey: "sk-arrived-key-22"}}); err != nil {
		t.Fatalf("SwitchUpstream: %v", err)
	}

	want := []string{"sk-adopted-token-1", "sk-arrived-key-22"}
	if got := feed.Values(); !slices.Equal(got, want) {
		t.Errorf("set after the widening and the switch = %q, want %q", got, want)
	}
}

// TestDelegatedChildSecretValuesHoldTheParentsAndItsOwnKey pins a delegate's set: its parent's
// whole set, read live, plus its own bound key. The child is routed to a Delegation target, so its
// bound key is that target's; the parent then re-latches another target and widens its scrub, and
// the child's next set still holds its own key — no longer in the parent's set — beside every
// value the parent's set holds now.
func TestDelegatedChildSecretValuesHoldTheParentsAndItsOwnKey(t *testing.T) {
	// No t.Parallel: t.Setenv.
	t.Setenv("APOGEE_TEST_SECRETS_PARENT_ENV", "sk-parent-env-token")

	var reported []string
	parent, holder := secretsAgent(t, &recordingSink{}, "sk-parent-bound-key", nil, &reported)
	parent.SetDelegationTarget(&DelegationTarget{Dial: domain.Dial{Endpoint: "http://grunt.local:1111", APIKey: "sk-first-target-key"}, Model: "cheap-4b"})

	child, err := parent.newChildAgent("call_sub", "the delegated task", "")
	if err != nil {
		t.Fatalf("newChildAgent: %v", err)
	}
	if child.cfg.APIKey != "sk-first-target-key" {
		t.Fatalf("routed child bound key = %q, want the target's", child.cfg.APIKey)
	}

	parent.SetDelegationTarget(&DelegationTarget{Dial: domain.Dial{Endpoint: "http://grunt.local:3333", APIKey: "sk-second-target-key"}, Model: "cheap-4b"})
	holder.Widen([]string{"APOGEE_TEST_SECRETS_PARENT_ENV"})

	got := child.secretValues(&child.cfg)
	for _, value := range []string{"sk-parent-bound-key", "sk-parent-env-token", "sk-second-target-key", "sk-first-target-key"} {
		if !slices.Contains(got, value) {
			t.Errorf("child set = %q, missing %q", got, value)
		}
	}
	if child.cfg.SecretValues != parent.cfg.SecretValues {
		t.Error("the child's Config carries a feed of its own; a delegate must keep (and never rebind) its parent's")
	}
	if feedSet := parent.cfg.SecretValues.Values(); slices.Contains(feedSet, "sk-first-target-key") {
		t.Errorf("the tools' feed answers %q after a spawn; it must still be the root's set", feedSet)
	}
}

// TestShortSecretIsSkippedAndReportedOncePerSession pins the minimum length: a value shorter than
// 8 characters is left out of the set, and the operator is told once — through cfg.Report, never
// an Event, and by source name, never the value — however many sets the session builds, whether a
// delegated child builds one or several fan-out children build theirs at once.
func TestShortSecretIsSkippedAndReportedOncePerSession(t *testing.T) {
	// No t.Parallel: t.Setenv.
	t.Setenv("APOGEE_TEST_SECRETS_SHORT", "sk-1234") // 7 characters
	t.Setenv("APOGEE_TEST_SECRETS_EIGHT", "sk-12345")

	sink := &recordingSink{}
	var reported []string
	parent, _ := secretsAgent(t, sink, "", []string{"APOGEE_TEST_SECRETS_SHORT", "APOGEE_TEST_SECRETS_EIGHT"}, &reported)
	eventsBefore := len(sink.events)

	if got := parent.secretValues(&parent.cfg); !slices.Equal(got, []string{"sk-12345"}) {
		t.Errorf("set = %q, want the 8-character value alone", got)
	}
	parent.secretValues(&parent.cfg)

	children := make([]*Agent, 4)
	for i := range children {
		child, err := parent.newChildAgent("call_sub", "the delegated task", "")
		if err != nil {
			t.Fatalf("newChildAgent: %v", err)
		}
		children[i] = child
	}
	var wg sync.WaitGroup
	for _, child := range children {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if got := child.secretValues(&child.cfg); slices.Contains(got, "sk-1234") {
				t.Errorf("child set = %q, holds the short value", got)
			}
		}()
	}
	wg.Wait()

	if len(reported) != 1 {
		t.Fatalf("reports = %q, want exactly one", reported)
	}
	if !strings.Contains(reported[0], "APOGEE_TEST_SECRETS_SHORT") || strings.Contains(reported[0], "sk-1234") {
		t.Errorf("report = %q, want the variable named and its value never", reported[0])
	}
	if len(sink.events) != eventsBefore {
		t.Errorf("events after the sets = %d, want %d: the skip is reported, never emitted", len(sink.events), eventsBefore)
	}
}

// TestSecretValuesBuiltWhileARebindRunsAreRaceFree pins the feed's lock discipline: a tool may read
// the set on any goroutine — a background workflow's among them — while the host rebinds the
// session, so the feed reads the Config under bindMu and every commit writes it under the same
// lock. Run under -race.
func TestSecretValuesBuiltWhileARebindRunsAreRaceFree(t *testing.T) {
	t.Parallel()

	var reported []string
	a, _ := secretsAgent(t, &recordingSink{}, "sk-session-bound-key", nil, &reported)
	feed := a.cfg.SecretValues

	const rounds = 50
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range rounds {
			feed.Values()
		}
	}()
	for i := range rounds {
		if err := a.Rebind(RebindSpec{Model: testModel}); err != nil {
			t.Errorf("Rebind %d: %v", i, err)
		}
		if err := a.SwitchUpstream(UpstreamSpec{Dial: domain.Dial{Endpoint: "http://other.local:2222", APIKey: "sk-session-bound-key"}}); err != nil {
			t.Errorf("SwitchUpstream %d: %v", i, err)
		}
	}
	wg.Wait()
}
