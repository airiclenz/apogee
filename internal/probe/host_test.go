package probe_test

import (
	"context"
	"os/exec"
	"strings"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/probe"
	"github.com/airiclenz/apogee/internal/provider"
	"github.com/airiclenz/apogee/internal/stubllm"
)

// fakeConfiner is a Confiner whose capability matrix the test dictates — the seam that makes
// the report's confinement verdict provable on ANY machine, capable or not. Its name is what
// the report's backend label derives from ("fakeConfiner" → "fake").
type fakeConfiner struct{ caps domain.ConfinementCaps }

func (f fakeConfiner) Capabilities() domain.ConfinementCaps { return f.caps }

func (fakeConfiner) Confine(context.Context, domain.ConfinementBox, *exec.Cmd) error { return nil }

// Every upstream here is a discovery-only stubllm Script advertising openAIModels, with or
// without llamaCppProps — the two server SHAPES the report must distinguish: a llama.cpp server
// that reports a runtime context window, and a bare OpenAI-compatible one that has no /props at
// all (404, which a nil Props scripts). Both fixtures are read-only.
var (
	openAIModels  = []stubllm.DiscoveredModel{{ID: "loaded-model", ContextLength: 32768}, {ID: "other-model"}}
	llamaCppProps = &stubllm.Props{NCtx: 8192}
)

// A host probe handed no Confiner reports the backend absent: the caps keep ConfinementCaps'
// invariant (a Cause is set exactly when FSWrite is false) with the same typed cause the
// platform's no-backend stub returns.
func TestGatherHostWithoutAConfinerReportsTheBackendAbsent(t *testing.T) {
	t.Parallel()
	host := probe.GatherHost(context.Background(), probe.Inputs{})

	if host.Caps.FSWrite {
		t.Errorf("Caps.FSWrite = true without a Confiner, want false")
	}
	if host.Caps.Cause != domain.CauseBackendAbsent {
		t.Errorf("Caps.Cause = %q without a Confiner, want %q", host.Caps.Cause, domain.CauseBackendAbsent)
	}
}

// The report states the host facts it was given and the confinement verdict it derived, on a
// backend that CAN fence: auto is eligible, and the degradation notice — which exists only for
// the gating case — must not appear.
func TestReportCapableHostAndLlamaCppEndpoint(t *testing.T) {
	t.Parallel()
	srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{Models: openAIModels, Props: llamaCppProps}})

	report := probe.GatherHost(context.Background(), probe.Inputs{
		GOOS:               "linux",
		GOARCH:             "arm64",
		Confiner:           fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
		HostID:             "test-host-id",
		Workspace:          "/tmp/ws",
		ConfigHome:         "/tmp/home/.apogee",
		Endpoint:           srv.URL,
		ConfineToWorkspace: true,
	}).Report()

	for _, want := range []string{
		"linux/arm64",
		"test-host-id",
		"/tmp/ws",
		"/tmp/home/.apogee",
		"fake (fs-write: available · network: unavailable)",
		"eligible —",
		"2 advertised · active: loaded-model",
		// /props is authoritative for the window and overrides the model's advertised
		// 32768 — the report states the number a session would actually run with.
		"context window 8192",
		"runtime context window 8192 (llama.cpp)",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("report does not state %q:\n%s", want, report)
		}
	}
	if strings.Contains(report, "auto mode is gating terminal commands") {
		t.Errorf("a backend that CAN fence got the degradation notice:\n%s", report)
	}
}

// A bare OpenAI-compatible server has no /props, so the runtime window is absent — and the
// report says which probe found nothing, rather than blaming the endpoint as a whole.
func TestReportBareOpenAIEndpoint(t *testing.T) {
	t.Parallel()
	srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{Models: openAIModels}})

	report := probe.GatherHost(context.Background(), probe.Inputs{
		Confiner:           fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
		Endpoint:           srv.URL,
		ConfineToWorkspace: true,
	}).Report()

	if !strings.Contains(report, "yes — GET /v1/models answered") {
		t.Errorf("report does not record the reachable endpoint:\n%s", report)
	}
	if !strings.Contains(report, "context window 32768") {
		t.Errorf("report does not state the advertised context window:\n%s", report)
	}
	if !strings.Contains(report, "no runtime window reported") {
		t.Errorf("report does not record the missing /props runtime window:\n%s", report)
	}
	if strings.Contains(report, "llama.cpp)") {
		t.Errorf("a server without /props was reported as llama.cpp-shaped:\n%s", report)
	}
}

// An unreachable endpoint is a FINDING, not a command failure: the report names the failed
// probe and carries the error, and the /props line says it was never tried rather than
// implying the server is not llama.cpp.
func TestReportUnreachableEndpoint(t *testing.T) {
	t.Parallel()
	srv := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{Models: openAIModels}})
	url := srv.URL
	srv.Close() // the port is now closed: the probe's dial is refused

	report := probe.GatherHost(context.Background(), probe.Inputs{
		Confiner:           fakeConfiner{},
		Endpoint:           url,
		ConfineToWorkspace: true,
	}).Report()

	if !strings.Contains(report, "NO — GET /v1/models did not complete") {
		t.Errorf("report does not record the unreachable endpoint:\n%s", report)
	}
	if !strings.Contains(report, "not probed") {
		t.Errorf("report does not say /props was never tried:\n%s", report)
	}
}

// The reachable line names the path the models probe asked: an `api-prefix: /` entry reports
// GET /models, whether it answered or not, and a Discovery that names no path — one a Driver
// assembled by hand — renders the default entry's GET /v1/models, byte for byte as before.
func TestReportNamesTheModelsPathItAsked(t *testing.T) {
	t.Parallel()
	prefixed := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{Models: openAIModels}},
		stubllm.WithAPIPrefix("/"))
	closed := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{Models: openAIModels}})
	closedURL := closed.URL
	closed.Close() // the port is now closed: the probe's dial is refused

	cases := []struct {
		name string
		host probe.Host
		want string
	}{
		{
			name: "a prefix-less entry that answered",
			host: probe.GatherHost(context.Background(), probe.Inputs{
				Endpoint: prefixed.URL, Dial: []provider.Option{provider.WithAPIPrefix("/")},
			}),
			want: "reachable:     yes — GET /models answered\n",
		},
		{
			name: "a prefix-less entry that did not answer",
			host: probe.GatherHost(context.Background(), probe.Inputs{
				Endpoint: closedURL, Dial: []provider.Option{provider.WithAPIPrefix("/")},
			}),
			want: "reachable:     NO — GET /models did not complete: ",
		},
		{
			name: "a hand-assembled Discovery with no path",
			host: probe.Host{Discovery: probe.Discovery{Endpoint: "http://box", Attempted: true, Reached: true}},
			want: "reachable:     yes — GET /v1/models answered\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if report := tc.host.Report(); !strings.Contains(report, tc.want) {
				t.Errorf("report lacks %q:\n%s", tc.want, report)
			}
		})
	}
}

// With no endpoint configured there is nothing to ask — the report says so and names the three
// places an endpoint can come from, instead of reporting a failure the user did not cause.
func TestReportNoEndpointConfigured(t *testing.T) {
	t.Parallel()
	report := probe.GatherHost(context.Background(), probe.Inputs{
		Confiner:           fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
		ConfineToWorkspace: true,
	}).Report()

	if !strings.Contains(report, "not asked — no endpoint is configured") {
		t.Errorf("report does not state that no endpoint was configured:\n%s", report)
	}
	for _, want := range []string{"config.yaml", "APOGEE_ENDPOINT", "--endpoint"} {
		if !strings.Contains(report, want) {
			t.Errorf("report does not name %q as a place to set the endpoint:\n%s", want, report)
		}
	}
}

// "Is my key even loaded?" is the first question behind a 401, and the report answers it —
// with a PRESENCE, never the value. The secret must not appear anywhere in the report, on a
// reachable server or an unreachable one, and an absent key reads as the ordinary local
// default rather than as a fault.
func TestHostReportNamesAPIKeyPresence(t *testing.T) {
	t.Parallel()
	const secret = "sk-super-secret-token"

	reachable := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{Models: openAIModels, Props: llamaCppProps}})
	unreachable := stubllm.New(t, stubllm.Script{Discovery: stubllm.Discovery{Models: openAIModels}})
	closedURL := unreachable.URL
	unreachable.Close() // the port is now closed: the probe's dial is refused

	cases := []struct {
		name       string
		endpoint   string
		apiKey     string
		wantLine   string
		unwantLine string
	}{
		{
			name:       "reachable server with a key",
			endpoint:   reachable.URL,
			apiKey:     secret,
			wantLine:   "api key:       configured (sent as a bearer token)",
			unwantLine: "none —",
		},
		{
			name:       "reachable server without a key",
			endpoint:   reachable.URL,
			wantLine:   "api key:       none —",
			unwantLine: "configured (sent as a bearer token)",
		},
		{
			// The shape the line exists for: the probe failed, and the reader has to tell
			// "no key was sent" apart from "the key was rejected".
			name:       "unreachable server with a key",
			endpoint:   closedURL,
			apiKey:     secret,
			wantLine:   "api key:       configured (sent as a bearer token)",
			unwantLine: "none —",
		},
		{
			name:       "unreachable server without a key",
			endpoint:   closedURL,
			wantLine:   "api key:       none —",
			unwantLine: "configured (sent as a bearer token)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			host := probe.GatherHost(context.Background(), probe.Inputs{
				Confiner:           fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
				Endpoint:           tc.endpoint,
				APIKey:             tc.apiKey,
				ConfineToWorkspace: true,
			})
			report := host.Report()

			if host.APIKeyConfigured != (tc.apiKey != "") {
				t.Errorf("APIKeyConfigured = %v, want %v", host.APIKeyConfigured, tc.apiKey != "")
			}
			if !strings.Contains(report, tc.wantLine) {
				t.Errorf("report does not state %q:\n%s", tc.wantLine, report)
			}
			if strings.Contains(report, tc.unwantLine) {
				t.Errorf("report states the wrong api-key verdict %q:\n%s", tc.unwantLine, report)
			}
			// The whole point of a presence line: the token itself never reaches a terminal.
			if strings.Contains(report, secret) {
				t.Errorf("the report leaked the api key value:\n%s", report)
			}
		})
	}
}

// With no endpoint there is nothing to authenticate to, so the block stays the two-line "nothing
// to ask" shape — an api-key verdict about a server that was never contacted would be noise.
func TestHostReportOmitsAPIKeyWithoutAnEndpoint(t *testing.T) {
	t.Parallel()
	report := probe.GatherHost(context.Background(), probe.Inputs{
		Confiner:           fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
		APIKey:             "sk-unused",
		ConfineToWorkspace: true,
	}).Report()

	if strings.Contains(report, "api key:") {
		t.Errorf("the no-endpoint report carries an api-key line:\n%s", report)
	}
	if strings.Contains(report, "sk-unused") {
		t.Errorf("the report leaked the api key value:\n%s", report)
	}
}

// The question the command exists for: on a host whose backend cannot fence, a confined Auto
// gates every command — and the report closes with the SAME notice the session prints at
// startup, so the off-session diagnosis and the in-session one are one sentence.
func TestReportDegradedHostCarriesTheStartupNotice(t *testing.T) {
	t.Parallel()
	host := probe.GatherHost(context.Background(), probe.Inputs{
		Confiner:           fakeConfiner{},
		ConfineToWorkspace: true,
	})
	report := host.Report()

	if host.AutoEligible {
		t.Error("a backend reporting FSWrite=false was gathered as auto-eligible")
	}
	if !strings.Contains(report, "NOT eligible") {
		t.Errorf("report does not state the auto verdict:\n%s", report)
	}
	notice := probe.DegradedNotice(host.Backend, host.Caps, domain.ModeAuto, true)
	if notice == "" || !strings.Contains(report, notice) {
		t.Errorf("report does not carry the startup degradation notice verbatim:\n%s", report)
	}
}

// A backend that cannot fence says WHY on the report's backend line — the same ` · why:` cell
// the startup line and /confine status carry — and the degradation notice still closes the
// report: the reason explains the gating, it never replaces the remedy.
func TestReportUnfenceableHostSaysWhy(t *testing.T) {
	t.Parallel()
	const reason = bwrapAbsent
	host := probe.GatherHost(context.Background(), probe.Inputs{
		Confiner:           fakeConfiner{caps: domain.ConfinementCaps{Unavailable: reason}},
		ConfineToWorkspace: true,
	})
	report := host.Report()

	backendLine := "backend:       fake (fs-write: unavailable · network: unavailable · why: " + reason + ")"
	if !strings.Contains(report, backendLine) {
		t.Errorf("report's backend field does not carry the why cell %q:\n%s", backendLine, report)
	}
	notice := probe.DegradedNotice(host.Backend, host.Caps, domain.ModeAuto, true)
	if notice == "" || !strings.Contains(report, notice) {
		t.Errorf("report does not still carry the startup degradation notice verbatim:\n%s", report)
	}
}

// The one backend-specific line: residue the composition root handed in is rendered verbatim
// under a "labels:" field, so a Windows run that was killed before it could revert its
// mandatory labels is diagnosable off-session (ADR 0020 §2).
func TestReportRendersTheResidueLabelsLine(t *testing.T) {
	t.Parallel()
	const residue = `1 path(s) may still carry apogee's Low integrity label: C:\work\proj`

	report := probe.GatherHost(context.Background(), probe.Inputs{
		Confiner:           fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
		ConfineToWorkspace: true,
		Residue:            residue,
	}).Report()

	if !strings.Contains(report, "labels:") {
		t.Errorf("report does not carry the labels field:\n%s", report)
	}
	if !strings.Contains(report, residue) {
		t.Errorf("report does not state the residue verbatim:\n%s", report)
	}
	// It belongs to the confinement block, not the upstream one: a reader scanning for what
	// this host does to Auto must find it there.
	if labels, upstream := strings.Index(report, "labels:"), strings.Index(report, "upstream"); labels > upstream {
		t.Errorf("the labels line landed outside the confinement block:\n%s", report)
	}
}

// The overwhelmingly common case — nothing outstanding — renders NO labels line at all,
// rather than an empty field a reader would have to interpret.
func TestReportOmitsTheLabelsLineWithoutResidue(t *testing.T) {
	t.Parallel()
	report := probe.GatherHost(context.Background(), probe.Inputs{
		Confiner:           fakeConfiner{caps: domain.ConfinementCaps{FSWrite: true}},
		ConfineToWorkspace: true,
	}).Report()

	if strings.Contains(report, "labels:") {
		t.Errorf("a host with no residue got a labels line:\n%s", report)
	}
}

// An unconfined host (an explicit confine-to-workspace: false, or an unconfined-hosts entry
// matching this machine) gets no gating notice — nothing is being gated — and the report states
// the blast radius plainly instead.
func TestReportUnconfinedHostStatesTheBlastRadius(t *testing.T) {
	t.Parallel()
	report := probe.GatherHost(context.Background(), probe.Inputs{
		Confiner:           fakeConfiner{},
		ConfineToWorkspace: false,
	}).Report()

	if !strings.Contains(report, "NO — auto runs every command with your full privileges") {
		t.Errorf("report does not state the unconfined blast radius:\n%s", report)
	}
	if !strings.Contains(report, "unconfined-hosts") {
		t.Errorf("report does not name where an unconfined host is recorded:\n%s", report)
	}
	if strings.Contains(report, "auto mode is gating terminal commands") {
		t.Errorf("an unconfined host got the gating notice:\n%s", report)
	}
}
