---
title: "Approval: the human-in-the-loop gate on a single tool call"
---

**Approval**:
The human-in-the-loop gate on a single tool call — the primary safety guarantee in
Ask-Before mode. Delivered through a delegate the host (TUI, embedder) supplies.
An *allow for this session* grant is keyed on the call's canonical, key-folded arguments, so one
executed call is one remembered decision however the model spelled it; a call whose argument keys
COLLIDE under that fold — two spellings of one parameter — is refused before it is resolved, since
no single reading of it would describe what the tool would run. One argument is left out of that
key: an [**Escalation**](escalation.md)'s `justification` — the model's reason for asking to run a
`terminal` call outside **Confinement** in Auto, which meets this gate (the escalation gate, ADR
0113) — since it is prose for the human, not something the tool runs; the `unconfined` flag stays
in, so the grant covers the escalated call alone.
