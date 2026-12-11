package probe

import (
	"context"
	"fmt"
	"strings"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/provider"
)

// Inputs are the facts the composition root has already resolved and the host report merely
// states: the machine's identity and roots, the Confiner backend this build selected, and the
// EFFECTIVE confine-to-workspace after the host acknowledgement was applied (ADR 0012's
// amendment — the report must show what would actually happen here, not what the config file
// literally says). Everything is injected rather than looked up, so the report is testable on
// any machine with any backend: GatherHost derives, it never discovers a host fact of its own.
type Inputs struct {
	GOOS               string
	GOARCH             string
	Confiner           domain.Confiner
	HostID             string
	Workspace          string
	ConfigHome         string
	Endpoint           string
	ConfineToWorkspace bool
	// APIKey is the resolved upstream API key, "" when none is configured. It is used to
	// reach the endpoint exactly as a session would and is never carried into the Host: the
	// report states only THAT a key exists, because "is my key even loaded?" is the first
	// question behind a 401 and the answer must not print the secret to a terminal.
	APIKey string
	// Dial is the startup entry's dial facts as provider options — its wire (ADR 0078), its
	// `api-prefix:` and the rest a session's Monitor is dialled with — handed to Discover whole.
	// The discovery is dialled with them as that Monitor is, so the models probe asks under the
	// entry's prefix and on its wire, and the report names the header the key travelled in, which
	// probes that wire makes and the path it asked. The key is not among them: APIKey above
	// carries it, because the report states its presence.
	Dial []provider.Option
	// Residue is the backend's outstanding disk mutation, "" when there is none — today
	// only the Windows token backend has one to report (mandatory labels a killed run did
	// not revert; ADR 0020 §2). It is injected like every other fact here: the report
	// states it, it never goes looking for it.
	Residue string
}

// Host is the finished host report: the facts, resolved once, ready to render. It is a value
// so a caller can assert on individual findings (a test, a later machine-readable format)
// without parsing the text Report produces.
type Host struct {
	GOOS               string
	GOARCH             string
	Backend            string
	Caps               domain.ConfinementCaps
	AutoEligible       bool
	ConfineToWorkspace bool
	HostID             string
	Workspace          string
	ConfigHome         string
	Residue            string
	Discovery          Discovery
	// APIKeyConfigured reports whether the startup entry names a KEY SOURCE that answered —
	// the PRESENCE of Inputs.APIKey and nothing more. Since an entry may point at a command or
	// an environment variable rather than carry the key itself, "configured" is the same
	// question either way: a source that refused never reaches this report (the command that
	// gathers it fails first, naming the entry), so true means a token is in hand and false
	// means the entry named no source at all. The value never enters the report: a boolean is
	// the whole of what a reader needs to tell "my key is not loaded" from "my key is wrong".
	APIKeyConfigured bool
}

// GatherHost runs the host half of `apogee probe`: it reads the backend's capability matrix
// (already probed once at the Confiner's construction — the report does not re-probe the
// kernel) and, when an endpoint is configured, the Upstream's discovery outcome. It runs no
// agent, no tool and no model call, and it writes nothing.
func GatherHost(ctx context.Context, in Inputs) Host {
	// No Confiner is the backend being absent, and the caps say so with the same typed cause the
	// platform's no-backend stub returns: a Cause is set exactly when FSWrite is false.
	caps := domain.ConfinementCaps{Cause: domain.CauseBackendAbsent}
	if in.Confiner != nil {
		caps = in.Confiner.Capabilities()
	}
	return Host{
		GOOS:               in.GOOS,
		GOARCH:             in.GOARCH,
		Backend:            BackendName(in.Confiner),
		Caps:               caps,
		AutoEligible:       caps.AutoEligible(),
		ConfineToWorkspace: in.ConfineToWorkspace,
		HostID:             in.HostID,
		Workspace:          in.Workspace,
		ConfigHome:         in.ConfigHome,
		Residue:            in.Residue,
		APIKeyConfigured:   in.APIKey != "",
		Discovery:          Discover(ctx, in.Endpoint, in.APIKey, in.Dial...),
	}
}

// Report renders the host report for a terminal. It is pure — Gather did the observing — so the
// wording is table-testable without a host, an endpoint, or a captured stdout.
//
// The order is the order the questions get asked: which machine is this, what can Auto do here
// (the question the command exists for — the issue register's "diagnosable without running an
// agent"), and is the Upstream answering. It closes with the SAME degradation notice the session
// prints at startup when Auto would gate here, so the off-session diagnosis and the in-session
// one are literally the same sentence.
func (h Host) Report() string {
	lines := []string{
		"apogee probe — host report",
		"  (no agent runs, no model is called, nothing is written)",
		"",
		"host",
		field("os/arch", h.GOOS+"/"+h.GOARCH),
		field("host id", orUnknown(h.HostID)),
		field("workspace", orUnknown(h.Workspace)),
		field("config home", orUnknown(h.ConfigHome)),
		"",
		"confinement (ADR 0012)",
		field("backend", CapabilityLine(h.Backend, h.Caps)),
		field("auto", h.autoLine()),
		field("confined", h.confinedLine()),
	}
	// The one backend-specific line the report carries: a Windows run that was killed before
	// it could revert its mandatory labels leaves them on the user's disk, and off-session is
	// exactly where that has to be visible (ADR 0020 §2, ADR 0021's host report).
	if h.Residue != "" {
		lines = append(lines, field("labels", h.Residue))
	}
	lines = append(lines, "", "upstream")
	lines = append(lines, h.upstreamLines()...)

	report := strings.Join(lines, "\n")
	// The one cell where Auto is entered, confinement is asked for, and the backend cannot
	// fence it. Reusing the startup notice verbatim is the point: a user who saw it scroll past
	// and ran `apogee probe` to understand it must find the same words, not a paraphrase.
	if notice := DegradedNotice(h.Backend, h.Caps, domain.ModeAuto, h.ConfineToWorkspace); notice != "" {
		report += "\n\n" + notice
	}
	return report
}

// autoLine states the AutoEligible verdict (ADR 0012: FSWrite alone) in terms of what the user
// will observe — a fenced command or an approval prompt — rather than as a bare boolean.
func (h Host) autoLine() string {
	if h.AutoEligible {
		return "eligible — the backend can fence terminal commands, so auto runs them confined"
	}
	return "NOT eligible — commands cannot be fenced here, so auto gates each one for approval"
}

// confinedLine states the EFFECTIVE confine-to-workspace (ADR 0012 as amended 2026-07-21),
// naming both routes to an unconfined host so the reader can find the setting that did it: the
// blanket `confine-to-workspace: false`, or an `unconfined-hosts:` entry matching the host id
// printed above.
func (h Host) confinedLine() string {
	if h.ConfineToWorkspace {
		return "yes — auto fences what it can and gates the rest (confine-to-workspace: true)"
	}
	return "NO — auto runs every command with your full privileges\n" +
		"                 (confine-to-workspace: false, or an unconfined-hosts entry for this host id)"
}

// upstreamLines render the endpoint block: the URL, whether an api key is configured, whether
// GET <prefix>/models answered (the path the probe asked, /v1/models for a default entry), what
// it advertised, and whether llama.cpp's GET /props supplied a
// runtime context window. Each probe reports its own outcome, so "the server is down" and "the
// server is not llama.cpp" cannot be confused for one another — and on the anthropic wire, where
// no /props is asked at all, the line says so rather than reporting a probe that never ran.
//
// The no-endpoint shape is no longer reachable through `apogee probe` — startup selection refuses
// before the report is gathered when no server is determinable (ADR 0036 decision 8) — but it stays
// because [Host] is a value any Driver can assemble, and the zero [Discovery] is a report shape
// rather than a fault.
//
// The api-key line sits beside the endpoint in BOTH the reached and the unreached shape,
// because it is the endpoint's credential either way: on a failure it separates "no key was
// sent" from "the key was rejected", and on a success it confirms the run everyone is about to
// trust was authenticated. It states presence only — the token itself is never rendered.
func (h Host) upstreamLines() []string {
	d := h.Discovery
	if !d.Attempted {
		return []string{
			field("endpoint", "(none — add a servers: entry to config.yaml, or set APOGEE_ENDPOINT / --endpoint)"),
			field("reachable", "not asked — no endpoint is configured"),
		}
	}
	if !d.Reached {
		return []string{
			field("endpoint", d.Endpoint),
			field("api key", h.apiKeyLine()),
			field("reachable", "NO — GET "+d.modelsPath()+" did not complete: "+d.Failure),
			field("/props", d.propsLine("not probed (the model probe failed first)")),
		}
	}

	models := fmt.Sprintf("%d advertised · active: %s", len(d.Models), orUnknown(d.ActiveModel))
	if d.ContextWindow > 0 {
		models += fmt.Sprintf(" (context window %d)", d.ContextWindow)
	} else {
		models += " (context window unknown)"
	}

	props := "no runtime window reported — not a llama.cpp server, or /props is absent"
	if d.RuntimeContextWindow > 0 {
		props = fmt.Sprintf("runtime context window %d (llama.cpp)", d.RuntimeContextWindow)
	}

	return []string{
		field("endpoint", d.Endpoint),
		field("api key", h.apiKeyLine()),
		field("reachable", "yes — GET "+d.modelsPath()+" answered"),
		field("models", models),
		field("/props", d.propsLine(props)),
	}
}

// defaultModelsPath is the models probe's path under the default /v1 prefix — what the zero
// Discovery.ModelsPath renders as.
const defaultModelsPath = "/v1/models"

// modelsPath is the path the models probe asked, the default one when the Discovery names none.
func (d Discovery) modelsPath() string {
	if d.ModelsPath == "" {
		return defaultModelsPath
	}
	return d.ModelsPath
}

// propsNotOnAnthropicWire is the /props line on the anthropic wire, whatever the models probe did:
// the probe is not made there, so neither "the model probe failed first" nor "no runtime window
// reported" would be true.
const propsNotOnAnthropicWire = "not probed (the anthropic wire has no /props; the context-window: pin supplies the window)"

// propsLine is the /props line: the openai-wire outcome the caller rendered, unless the wire is
// the anthropic one — where the probe is never made and the line says so instead.
func (d Discovery) propsLine(openAIOutcome string) string {
	if d.Wire == provider.WireAnthropic {
		return propsNotOnAnthropicWire
	}
	return openAIOutcome
}

// apiKeyLine states whether an upstream api key was resolved — never which one — and the header
// it travelled in, which is the wire's: a bearer token on the openai wire, `x-api-key` on the
// anthropic one. "none" is the ordinary local-server answer rather than a fault, so it names the
// two places a key comes from instead of reading as a missing setting.
func (h Host) apiKeyLine() string {
	if !h.APIKeyConfigured {
		return "none — no api-key on the servers: entry and no APOGEE_API_KEY (a local server needs none)"
	}
	if h.Discovery.Wire == provider.WireAnthropic {
		return "configured (sent as x-api-key)"
	}
	return "configured (sent as a bearer token)"
}

// field renders one "  label:        value" line, padded so the values align in a terminal.
func field(label, value string) string {
	return fmt.Sprintf("  %-14s %s", label+":", value)
}

// orUnknown renders an empty fact as "unknown" — never a blank space where a value should be.
func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}
