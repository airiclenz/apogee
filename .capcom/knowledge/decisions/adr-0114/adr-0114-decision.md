---
title: ADR 0114 decision
---

1. **`workdir` follows the call's fence.** An exec tool's `workdir` names any directory when the call
   runs unconfined, and must resolve inside the workspace when the call runs confined. A call runs
   unconfined under `/confine off`, `confine-to-workspace: false` or an `unconfined-hosts:` entry for
   the machine, as an approved call in Ask-before or Allow-edits, as an approved call in an Auto that
   cannot fence, and as an approved escalation (ADR 0113). It runs confined in Auto with confinement
   effectively on and a backend that fences the filesystem, unless it is an escalation. An empty
   `workdir` is the tool's root, and a relative one resolves against it, as before (the tool's own
   root, `adr-0113-amend-1210b`).

2. **The three exec tools share the rule.** `terminal`, `console_open` and `python_exec` resolve
   `workdir` through one shared check, and the rule covers all three. The other tools are untouched,
   and so is the path fencing of the file tools (read, write, edit).

3. **A confined call's out-of-root `workdir` is refused before the Approval gate.** Whether a call
   will run confined is known before it is gated, so a call that will run confined with a `workdir`
   outside the workspace is refused before any prompt: the user is never asked to approve a call the
   tool would then refuse. The refusal names a route that works and no route that is itself refused
   (ADR 0101): for `terminal` where escalation is offered (ADR 0113 decision 3), calling again with
   `unconfined: true` and a justification. It carries the audit metadata every refusal at the gate
   carries.

4. **The Escalation trust guard reads the repository at an out-of-root `workdir`.** An escalated call
   runs unconfined on a yes, so its `workdir` may lie outside the workspace, and the guard resolves
   it the way the tool will (decision 1) and reads that repository's config: a repo-local
   transport-trust key there is refused exactly as inside the workspace. The guard's note to set
   `workdir` instead of moving inside the command (ADR 0113 decision 8) now names a route that
   works. The rest of decision 8 and of `adr-0113-amend-1210b` stands: the inherited `GIT_DIR`,
   `GIT_WORK_TREE` and `GIT_COMMON_DIR`, the keys, the refusal text and the fail-closed read.

5. **A rule-answered call is not a human-approved one for this rule.** An Allow rule answering an
   ordinary gate in Ask-before or Allow-edits, or Auto's escalation gate (`adr-0096-amend-1210`),
   answers only a call whose `workdir` is empty or resolves inside the workspace. A non-empty
   `workdir` that does not makes the line ask the user. This is the same bound
   `adr-0096-amend-1010` sets on a rule-answered line's starting directory — it moves only by a
   `cd` landing inside the workspace — which this record cites and leaves standing. A rule cannot
   carry a call to a directory the rule's author never saw.

6. **Path safety is unchanged.** `security.ResolveInRoot` and its `ErrPathEscape` sentence
   (`adr-0012-amend-1123`) stay byte-identical; a confined call's `workdir` is still resolved
   through it.
