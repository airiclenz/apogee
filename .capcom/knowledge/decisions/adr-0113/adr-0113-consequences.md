---
title: ADR 0113 consequences
---

- **The first unattended ordinary `terminal` gate.** Headless Auto needs a fencing backend, so until
  now an unattended run never reached an ordinary terminal gate. An escalation does; a covering
  Allow rule then runs it unconfined with no human. The comment in `cmd/apogee/wire_config.go` that
  says unattended gates "are refused before a rule is read" is wrong for the code today and must be
  corrected.
- **Sub-agents share the yes.** Children share the parent's Approver, session cache and rules, so a
  session yes for an exact escalated call also covers a child that sends the identical call. That
  is the same reach a session yes has for any ordinary gate.
- **A model-facing argument.** The two arguments are new schema tokens in one cell (decision 3).
  Whether a small model over-uses the flag is a bench question; the gate bounds the cost of a bad
  request to one prompt.
- **The macOS per-user temp dir stays outside the box.** Bare `mktemp` in a script ignores `TMPDIR`
  and fails confined; that is a separate question (a contract §7 loosen), filed on its own, not
  decided here.
- **pac's silent 60 s lock wait gets no fast-fail of its own.** The label and rules move such calls
  to escalation; the wait is at most a one-time cost.
- **The trust guard covers escalated calls only.** A rule-answered git push in Ask-before runs
  without it, as it does today.
