---
title: A pinned reply cap can ask for more than the context window has left
status: open
type: bug
priority: 2
plan: 2026-12-18 - 00 - hard-task-completion-plan.md
created: 2026-12-18T17:05:49Z
---

`max-output-tokens:` on a `servers:` entry is sent as written. The context budget does not
know about it: the room for the prompt is the window less the reply reserve (20 % by default),
not less the pin. So with a pin above the reserve, prompt plus `max_tokens` can pass the
window.

Example, the bench endpoint: window 196,608, reserve 39,321, so the prompt may grow to 157,287.
With `max-output-tokens: 65536` the sum passes the window once the prompt is over 131,072. A
strict server answers 400 "maximum context length"; apogee then runs the emergency fold, which
replaces the whole transcript with one summary of at most 4,096 tokens.

Found while designing the reply-cap bench arm (`reply-cap-bench-arm`), which pins 65,536 and
could die this way for a reason that has nothing to do with what it measures.

## What is wanted

On a known window, the cap a request carries is the pin, lowered only when the window has less
left: `min(pin, max(derived cap, window - estimated prompt))`, where the derived cap is what an
unpinned session would send (the reserve clamped to 4,096..32,768). Without a pin, with a pin
at or under the derived cap, or on an unknown window, the request is byte-identical to today's.
The rule is applied when the request is built. Text added afterwards (a pre-request Reaction's
advice, a retry's correction or note) does not move the cap, the cap retry stays the identical
request, and an unpinned request is never touched, so "prompt plus cap fits the window" is
promised only for the pinned request as built. A pre-request Reaction's own `MaxTokens` still
wins. A reply cut at a cap the window lowered is helped by a smaller task or a compacted
history, not by a larger pin, and the amendment and the manual say so. Fault texts that name the cap name the
number the request carried. No key; engine behaviour under ADR 0046, with a dated amendment
that also says: where apogee over-estimates the prompt, a pinned request near the wall carries
less than its pin although the server would have taken it; it never carries less than an
unpinned session's cap.

## Acceptance

- On a small pinned window with a pin above the reserve, the first request carries the pin and,
  once tool results have filled the history, a later request as built carries less, with
  estimated prompt plus cap at most the window and the cap never under the derived one.
- Unpinned sessions, pins at or under the derived cap and unknown windows send what they send
  today; a pre-request Reaction's cap is still the one sent.
- ADR 0046 carries the amendment; the manual and the config template's `max-output-tokens:`
  comment say the pin is a ceiling.

## Log

- 2026-12-18 Airic Lenz: What the bench endpoint does (OpenRouter qwen/qwen4-35b-a3b, Darkbloom int4): it does not refuse prompts above 196,608. 16 requests in three earlier bundles went over that and all returned 200; the largest prompt was 288,280 tokens (bundle openrouter-darkbloom-int4-qwen4-35b-a3b-20261217-152603, export-pagination-gaps). 196,608 is the window the bench gives apogee; the endpoint reports a context length of 1,048,576. So on this pin the reply-cap arm would not meet the 400 described above, and a bench run cannot prove this fix.
