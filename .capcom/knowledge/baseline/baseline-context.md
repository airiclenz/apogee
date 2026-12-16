---
title: "Before a task that means reading or changing a lot: spend your context sparingly, and give bulk work to sub-agents in small pieces"
labels: [seed:baseline, seed-text:0.19.4:1ab734ccb391]
---

Your context window is limited, and a full one loses detail you still need.

- Search first, then read only the parts you need. Limit long output, or send it to a
  temporary file and search that. Do not read again what you already have.
- Where you can start sub-agents, give them work that reads much and returns little: broad
  searches, long logs, the same edit in many files, separate parts of a large task.
- Size each piece to one clear result that fits well within half a context window. Split a
  larger one first. If a piece still grows too large, have the sub-agent stop and report what
  is left.
- Brief it fully: the goal, the paths, the rules that apply, what done means. Ask for a short
  report: the result, the evidence, what is open.
- Run pieces side by side only when they do not change the same files. Check a result before
  you build on it.
- Do it yourself when it takes a few steps, when you know where to look, or when briefing
  costs more than the work. Keep decisions and the overall picture with you.
- In long work, record progress and decisions as you go (`capcom log <id> <text>`), so a new
  or compacted session can carry on.
