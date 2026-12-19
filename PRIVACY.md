# Privacy policy — apogee

*Last updated: 2026-12-19. Applies to the apogee program from version 0.39.0 onward, however it
is installed (Homebrew, Scoop, winget, `go install` or a release archive).*

apogee is an open-source AI coding agent that runs in your terminal. It is published by Airic
Lenz (https://github.com/airiclenz) under the MIT licence. This policy says what apogee reads,
what it keeps on your computer, what it sends and to whom, and how you control each of those.

## In short

- **apogee collects nothing for its author.** There is no account, no apogee server, no
  telemetry, no analytics and no crash reporting.
- **You choose where your conversation goes.** apogee has no built-in model service. It talks
  only to the model servers you put in its configuration. With a model server on your own
  machine or network, your prompts and code stay there.
- **When you configure a remote model server** (for example a hosted OpenAI-compatible API,
  OpenRouter or Anthropic), apogee sends that server your prompts, the conversation so far,
  relevant workspace content (files and command output the agent reads), tool results and any
  images you attach. That provider handles the data under its own terms and privacy policy.
- **apogee keeps your sessions on your computer** under `~/.apogee`, readable only by your user
  account, until you delete them or set a retention limit.

## 1. What apogee accesses

To do its work, apogee reads and processes:

- the prompts you type and any images or `@file` references you attach;
- files in your workspace and the output of commands the agent runs there, as its tools read
  them (what the agent may do without asking depends on the mode you choose);
- the workspace's `AGENTS.md` (or other configured context files) and skills;
- its own configuration in `~/.apogee/config.yaml` and, once you adopt it, a project's
  `.apogee/config.yaml`;
- API keys and tokens you give it (see section 6).

## 2. What apogee stores on your computer

Everything is stored under your apogee home, `~/.apogee` (`%USERPROFILE%\.apogee` on Windows),
unless you move it with `--config` or `APOGEE_CONFIG`. Folders are created readable only by
your user account (0700) and files likewise (0600), unless you opt into `sessions.share-group`.

| What | Where | Contents | Kept |
|---|---|---|---|
| Sessions | `sessions/` | The whole conversation: your prompts, the model's replies and reasoning, every tool call and its result (so file contents and command output), attached images, the screen transcript, the workspace path, model names and token counts | **Indefinitely by default.** Set `sessions.max-age` or `sessions.max-count` to have older sessions removed at start-up |
| Live session journal | `sessions/*.events.jsonl` | The same conversation, streamed while a session is open | Removed when the session closes; leftovers from a crash are removed at the next start |
| Undo snapshots | `snapshots/` | Copies of the workspace files the agent changed, so you can undo its edits (paths your `.gitignore` excludes are skipped) | Removed with the session, or after 14 days unused. `undo-snapshots: false` turns them off |
| Scratch space | `scratch/` | Working files the agent writes for a session, including helper agents' conversations in workflows | Removed after 14 days unused |
| Prompt history | `prompts/` | The prompts you typed, per workspace, for up-arrow recall, with the workspace path and time | Up to 2000 per workspace, then trimmed to the newest 1000. `prompt-recall: false` stops apogee writing and reading them; files already there stay until you delete them |
| Server statistics | `server-stats.jsonl` | Response times and outcomes per model server (host and model name, no conversation content) | The newest 50 per server and model. `server-stats: off` turns it off |
| MCP sign-ins | `mcp-auth/` | Access and refresh tokens for MCP servers you signed in to | Until `apogee mcp logout <name>` |
| Settings and records | `config.yaml`, `workspaces/`, `probe/`, `daemon/`, `skills/`, `schemes/` | Your settings, which project settings you adopted, model probe results, daemon schedules, items you exported | Until you delete them |

Inside a project, apogee itself writes only `.apogee/config.yaml`, and only when you save a
setting for that project. The agent's file and shell tools change your workspace as you direct
and as your chosen mode allows.

## 3. What apogee sends, and to whom

apogee sends data only to the destinations below. It shares nothing with its author or with any
other party.

**Model servers you configure.** apogee has no default model server and will not start without
one. Each request to your configured server carries the system prompt (which includes the
workspace's path and today's date), the workspace's context files, the list of available tools
and skills, the conversation so far including tool results, and attached images (sent only to
servers you mark `vision: true`). Also sent to the same server:

- **Session naming**, on by default: the first 1500 characters of the first prompt, the
  workspace folder's name and the date, to name the session. `auto-title: false` turns it off.
- **Availability checks**: while a session is open, apogee asks the server for its model list
  about once a minute. These requests carry no conversation content.
- For a server whose address ends in `.local`, a multicast DNS lookup on your local network.

Model providers process this data under their own terms; for a hosted provider, check its
privacy policy and data-retention terms, which apogee does not control.

**Requests apogee makes on its own**, both of which you can turn off:

- **Release check**: when the interactive interface starts, one request to
  `https://github.com/airiclenz/apogee/releases/latest` to see whether a newer version exists.
  It sends nothing about you or your work; GitHub sees your IP address. Turn it off with
  `update-check: false` or the `APOGEE_NO_UPDATE_CHECK` environment variable.
- **Background `git fetch`**: every five minutes, against your workspace repository's own
  remote, using your git credentials, so the status bar can show how far you are behind.
  Turn it off with `ui.git-fetch: false`.

**Tools the agent uses, under your approval settings:**

- **Web search** sends the search text the model wrote to DuckDuckGo by default, or to the
  provider you set in `web-search-endpoint:`. Set it to `off` to disable it.
- **Web fetch and HTTP requests** contact the addresses the model chooses. Private, loopback
  and cloud-metadata addresses are always blocked, and `url-safety:` lets you allow or deny
  hosts.
- In the `ask-before` (default) and `allow-edits` modes, these three tools ask you before each
  request; in `auto` mode they run without asking. `tools.disabled:` removes any tool entirely.
- **MCP servers** you configure receive the tool calls made to them; MCP calls always ask first.
  Local (stdio) MCP servers run as programs on your computer.
- **Webhooks** you configure as reactions receive the session events you choose. There are
  none by default.
- **Shell commands** the agent runs can reach the network like any program you run.
- **Document viewer**: when you work over SSH, apogee can show documents through a small
  temporary web server, reachable only with a random per-document link, that stops when apogee
  exits.

`apogee update`, when you run it, downloads the release from github.com.

## 4. Why apogee uses this data

Only to do what you ask: run the coding agent, show and resume your sessions, undo the agent's
edits, recall your prompts, name sessions, and keep its connections working. apogee does not
use your data for advertising, profiling or training, and does not sell or share it.

## 5. Deleting your data

- **One session**: in `/sessions`, select it and press `ctrl+d`. This removes the session
  record, its journal and its undo snapshots. Its scratch folder is removed after 14 days.
- **Automatic retention**: set `sessions.max-age` (for example `720h`) or `sessions.max-count`
  in `~/.apogee/config.yaml`.
- **Not recording at all**: `apogee headless --no-save` runs without writing a session.
- **Prompt history**: delete the files in `~/.apogee/prompts/`. Deleting a session does not
  remove its prompts from them. Set `prompt-recall: false` in `~/.apogee/config.yaml` to stop
  apogee keeping your prompts there (releases after 0.41.0); that setting deletes nothing by
  itself.
- **MCP sign-ins**: `apogee mcp logout <name>`. This deletes the local tokens; revoke access at
  the MCP provider as well if you want the grant itself withdrawn.
- **Everything**: delete the `~/.apogee` folder. Uninstalling the program does not delete it.

Data you have already sent to a remote model provider, search provider, MCP server or webhook
is held by that party under its own terms; deleting it locally does not delete it there.

## 6. Credentials

You give apogee a model server's API key in one of three ways: written in `config.yaml`
(`api-key:`), read from an environment variable (`api-key-env:`), or produced by a command such
as a password manager (`api-key-cmd:`). On macOS (Keychain) and Linux (Secret Service), apogee
offers to move a key written in the configuration file into the system's secret store.

apogee sends each key only to the server it belongs to. It removes configured key values from
tool results before the model, the session record or a log sees them, removes key variables from
the environment of commands it runs, and keeps `config.yaml` and MCP tokens readable only by
your user account. A key you type into a prompt yourself is not removed.

## 7. Security

- Files under `~/.apogee` are readable only by your user account.
- In `auto` mode the agent's writes are confined by the operating system's sandbox to the
  workspace and its scratch folder; where no sandbox is available, each shell command asks
  first. Other modes ask before changes.
- A secret scan runs before the agent commits, and guards stop dangerous commands.
- See [SECURITY.md](SECURITY.md) for the full security model and how to report a vulnerability.

## 8. Your choices

apogee runs only with the model servers, tools, MCP servers and webhooks you configure, so
using a remote service is your choice and you can withdraw it by removing that configuration.
The release check, background fetch, session naming, web search, undo snapshots and server
statistics can each be turned off as described above, and the approval mode decides what the
agent may do without asking.

## 9. Changes and contact

Changes to this policy are made in this file, and its history is public in the repository.
Questions: open an issue at https://github.com/airiclenz/apogee/issues.
