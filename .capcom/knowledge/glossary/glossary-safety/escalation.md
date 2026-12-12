---
title: "Escalation: the model's request to run one terminal call outside Auto's confinement"
---

**Escalation**:
The model's request to run **one** `terminal` call outside **Confinement** in **Auto**, made by
sending that call with `unconfined: true` and a justification. It is offered only where the call
would otherwise run confined (Auto, confinement on, a backend that fences the filesystem). It meets
an ordinary **Approval**: a yes — the user's answer, or an **Allow rule** that covers the command
line, the built-in `git fetch` rule included — runs that call with no box at all; a no, or no one
to answer, means it does not run. apogee never escalates on its own. See ADR 0113 and ADR 0115.
_Avoid_: "sandbox escape", "bypass" (**Bypass mode** is something else), "elevation" (no privilege
is gained; the call runs as the user, as in Ask-before).
