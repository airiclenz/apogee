package agent

import (
	"encoding/json"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/tools"
)

// offersEscalation reports whether this Agent offers escalation (ADR 0113 decision 3): one
// terminal call the model may ask to run outside the workspace confinement, on a user act. It
// holds in exactly one cell — the effective mode is Auto, confine-to-workspace is on, and the
// injected Confiner can fence the filesystem — because that is the one cell where a terminal call
// runs inside a box the model could need to leave. Everywhere else the call either already runs
// unboxed (confinement off) or already meets a gate (any other mode, or a host that cannot fence),
// so the menu offers the plain schema.
//
// It reads the mode through effectiveMode, the same read resolve() decides from, so a sub-agent
// answers by its own live state folded with its parent's, and every input is live: a /mode or
// /confine switch shows on the next request and the next call.
func (a *Agent) offersEscalation() bool {
	return a.effectiveMode() == domain.ModeAuto && a.ConfineToWorkspace() && a.fsConfinementAvailable()
}

// offeredSchema is the schema the menu publishes for tool when escalation is or is not offered: a
// tool whose schema depends on the escalation state (tools.EscalationSchemaOffering — terminal)
// answers for that state, and every other tool publishes its one Schema. The menu and the
// ignored-argument note both read it, so the arguments a call is told were ignored are exactly the
// ones the schema the model was shown did not declare. networkOpen is the session box's network
// policy (domain.ConfinementBox.NetworkOpen), which words terminal's escalation variant (ADR 0113
// D3, amended 2026-12-12); the caller reads it, since this function holds no Agent.
func offeredSchema(tool domain.Tool, escalation, networkOpen bool) json.RawMessage {
	if offering, ok := tool.(tools.EscalationSchemaOffering); ok {
		return offering.SchemaForEscalation(escalation, networkOpen)
	}
	return tool.Schema()
}
