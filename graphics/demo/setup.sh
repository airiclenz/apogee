#!/usr/bin/env bash
# Build the demo rig: an isolated apogee home, the taskman stage repo with its planted
# bugs, the env.sh a take launches apogee under, and the rig's tools (stubllm and
# sessionexpect, which photon.yaml runs) in bin/. Idempotent — re-run it any
# time; it rebuilds the stage from the templates in stage/ and leaves the warm Go cache alone.
#
#   ./setup.sh
#
# The rig is built in $PHOTON_WORK (photon's work dir, exported to every command it runs), else
# ~/.cache/apogee-demo-photon — photon's default for photon.yaml's `name: apogee-demo`.
#
# apogee never talks to a live server directly: its one server entry points at
# http://127.0.0.1:18181, keyless, where photon.yaml's model service runs stubllm — replaying
# the clip's cassette, or under `--profile capture` a recording proxy to the live model (the
# proxy holds the key).
set -euo pipefail

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO="$(cd "$HERE/../.." && pwd)"

WORK="${PHOTON_WORK:-$HOME/.cache/apogee-demo-photon}"

# The model service's port: must match services.model.port in photon.yaml.
PORT=18181

# The server alias and the model id must match the committed cassette (storyboards/
# hero.cassette). Both are ON CAMERA in the footer for the whole clip. The cassette is keyed by
# conversation (wire, stream flag, tool names, first user message and the assistant turns) and
# leaves the model id out, so a changed model still replays the old model's replies without
# complaint — change either and re-capture.
#
# The alias is neutral on purpose: it names neither the hosted service the capture ran on nor a
# local server the replies did not come from.
HOST_ALIAS=demo-server
MODEL='qwen/qwen4-35b-a3b'
# The window OpenRouter advertises for MODEL. Pinned so the take does not open on the notice
# apogee prints when it discovers the window after start-up.
CONTEXT_WINDOW=1048576

DEMO_HOME="$WORK/home"
STAGE="$DEMO_HOME/Repos/taskman"

# The stage repo lives at $DEMO_HOME/Repos/taskman on purpose: HOME is remapped during a
# recording, so the footer renders the workdir as the clean "~/Repos/taskman" rather than
# a long absolute path that would give the staging away.
mkdir -p "$STAGE" "$DEMO_HOME/.apogee"

# Files of an earlier stage would linger in a reused work dir, so the old ones go first.
rm -f "$STAGE"/*.go "$STAGE"/*.md
cp "$HERE/stage/go.mod" "$HERE"/stage/*.go "$STAGE/"
cp "$HERE/stage/gitignore" "$STAGE/.gitignore"
# The stage's AGENTS.md asks for relative paths, because a model left alone writes the workspace's
# absolute path into every sub-agent's brief, where the run view shows the staging on camera. The
# template goes by another name so that no agent working in this checkout reads it as its own.
cp "$HERE/stage/agents-template.md" "$STAGE/AGENTS.md"

# A git repo makes resets trivial (git checkout) and makes the workspace realistic on camera.
if [ ! -d "$STAGE/.git" ]; then
  git -C "$STAGE" init -q
fi
git -C "$STAGE" add -A
git -C "$STAGE" -c user.email=demo@local -c user.name=demo \
    diff --cached --quiet || git -C "$STAGE" -c user.email=demo@local -c user.name=demo \
    commit -qm "taskman: stage with three planted bugs"

# Seed the isolated apogee config from the binary's own template, then append the one server the
# clip runs on. The `servers:` list is the single definition of what apogee can talk to and
# `server:` names the entry a session starts on (ADR 0036); the entry's own name IS the alias the
# footer shows, so one value does both jobs. `model:` pins what goes on the wire so no picker
# beat is needed on camera, and it is quoted because an OpenRouter "latest" alias starts with
# `~`. `parallel-agents: 4` pins the sub-agent width, so the fan-out does not depend on what the
# local port advertises. The entry carries no key: the cassette replayer needs none, and the
# capture proxy authenticates upstream itself. Isolation is via HOME rather than --config so
# sessions never land in the real ~/.apogee.
{
  cat "$REPO/internal/config/defaults/config.yaml"
  printf '\nservers:\n  - name: %s\n    endpoint: http://127.0.0.1:%s\n    model: "%s"\n    parallel-agents: 4\n' \
      "$HOST_ALIAS" "$PORT" "$MODEL"
  printf '\nserver: %s\n' "$HOST_ALIAS"
  printf '\nmode: auto\ncontext-window: %s\n' "$CONTEXT_WINDOW"
} > "$DEMO_HOME/.apogee/config.yaml"

# env.sh is generated (not checked in) because it bakes in machine-specific absolute paths.
# photon.yaml's launch command sources it before it execs apogee in the take's pty, so none of
# this appears on camera.
cat > "$WORK/env.sh" <<ENV
export HOME=$DEMO_HOME
export PATH=$(dirname "$(command -v apogee || echo /usr/local/bin/apogee)"):\$PATH
cd "\$HOME/Repos/taskman"

# Go's build cache and temp dir normally live outside the workspace, which apogee's
# seatbelt confinement fences off in auto mode. Without this the model burns ~7 tool calls
# rediscovering it (GOCACHE/GOPATH/TMPDIR/mkdir/whoami) before \`go test\` ever works.
export GOCACHE="\$PWD/.gocache"
export GOPATH="\$PWD/.gopath"
export GOMODCACHE="\$PWD/.gopath/pkg/mod"
export TMPDIR="\$PWD/.gotmp"
mkdir -p "\$GOCACHE" "\$GOPATH" "\$TMPDIR"
ENV

cp "$HERE/reset.sh" "$WORK/reset.sh"
chmod +x "$WORK/reset.sh"

# The rig's tools, from this checkout: stubllm serves the model (photon.yaml's model service) and
# sessionexpect judges the storyboard's session expects. -C because this script runs from any
# directory, and the trailing slash because -o with two packages needs a directory.
go -C "$REPO" build -o "$WORK/bin/" ./cmd/stubllm ./cmd/sessionexpect

# Warm the build cache so the first on-camera `go test` is fast rather than a cold compile.
( set -a; . "$WORK/env.sh" >/dev/null 2>&1; set +a; go test ./... >/dev/null 2>&1 || true )

echo "demo rig ready"
echo "  work dir : $WORK"
echo "  stage    : $STAGE"
echo "  server   : $HOST_ALIAS at http://127.0.0.1:$PORT   model: $MODEL"
echo "  tools    : $WORK/bin (stubllm, sessionexpect)"
echo
# photon's own default work dir needs no --work; any other one is named, so the hint records
# into the rig just built.
hint="next (from the repo root): photon record graphics/demo/storyboards/hero.yaml"
if [ "$WORK" != "$HOME/.cache/apogee-demo-photon" ]; then
  hint="$hint --work \"$WORK\""
fi
echo "$hint"
