#!/usr/bin/env bash
# fuzz.sh — fuzz every native Go fuzz target in the root module, one target at a time.
#
# It finds the targets itself: every `func FuzzName(` at the start of a line in a `*_test.go`
# file of the root module, so a new target is fuzzed from its first commit with no edit here.
# A directory under a nested go.mod (graphics/demo/stage/, a worktree under .claude/) belongs to
# another module and is skipped, as is anything under a testdata/ directory.
#
# Each target runs as its own `go test` process, in sequence:
#
#   go test -run '^$' -fuzz '^Name$' -fuzztime "$FUZZTIME" -fuzzminimizetime "$FUZZMINIMIZETIME" \
#     -parallel "$FUZZPARALLEL" ./dir/
#
# `-run '^$'` keeps the package's ordinary tests from rerunning before every target, and the
# anchored `-fuzz` pattern keeps a target whose name prefixes another's (FuzzStrip, FuzzStripX)
# from matching both — `go test -fuzz` refuses a pattern that matches two.
#
# One target at a time, never several at once: a fuzz run holds a worker per `-parallel` slot,
# each with its own copy of the target's working set, so the default `FUZZPARALLEL=1` keeps a
# small box (a Raspberry Pi) inside its memory. Run it there with a GOMEMLIMIT, e.g.
# `GOMEMLIMIT=2GiB make fuzz`. CI may raise FUZZPARALLEL; it never runs two targets together.
#
# FUZZMINIMIZETIME defaults to 2s, not Go's 60s: Go minimises every new interesting input before
# it keeps fuzzing, and on the PDF, HTML, escape and skill targets that minimisation held the
# workers at 0 execs/sec for up to the whole minute, so most of a 2m budget went on shrinking
# inputs rather than finding new ones. A crasher is still written to testdata/fuzz/<Name>/ when
# its minimisation runs out of time; it is only less small.
#
# A target that fails — a crasher, or a build error — does not stop the run: every target is
# fuzzed, the failures are listed at the end, and the script exits 1. The crashing input sits
# in <dir>/testdata/fuzz/<Name>/ as an untracked file, ready to commit as a regression seed.
#
# Usage: scripts/fuzz.sh   (FUZZTIME=2m FUZZPARALLEL=1 FUZZMINIMIZETIME=2s by default)

set -euo pipefail

cd "$(dirname "$0")/.."

fuzztime="${FUZZTIME:-2m}"
parallel="${FUZZPARALLEL:-1}"
minimizetime="${FUZZMINIMIZETIME:-2s}"

# The directories of every nested module, so their files can be left out.
nested=()
while IFS= read -r mod; do
	nested+=("$(dirname "$mod")/")
done < <(find . -mindepth 2 -name go.mod -not -path './.git/*' | sed 's|^\./||' | sort)

in_nested_module() {
	local file="$1" dir
	for dir in "${nested[@]+"${nested[@]}"}"; do
		case "$file" in
		"$dir"*) return 0 ;;
		esac
	done
	return 1
}

# Every target, as "dir<TAB>Name", sorted so a run's order is stable.
targets=()
while IFS= read -r file; do
	in_nested_module "$file" && continue
	while IFS= read -r name; do
		targets+=("$(dirname "$file")	$name")
	done < <(grep -oE '^func Fuzz[A-Za-z0-9_]*\(' "$file" | sed -e 's/^func //' -e 's/($//')
done < <(find . -name '*_test.go' -not -path './.git/*' -not -path '*/testdata/*' | sed 's|^\./||' | sort)

if [ ${#targets[@]} -eq 0 ]; then
	echo "fuzz: no fuzz targets found" >&2
	exit 1
fi

echo "fuzz: ${#targets[@]} target(s), ${fuzztime} each, -parallel ${parallel}, -fuzzminimizetime ${minimizetime}"

failed=()
for target in "${targets[@]}"; do
	dir="${target%%	*}"
	name="${target#*	}"
	echo "==> ${name} (./${dir}/)"
	if ! go test -run '^$' -fuzz "^${name}\$" -fuzztime "$fuzztime" -fuzzminimizetime "$minimizetime" \
		-parallel "$parallel" "./${dir}/"; then
		failed+=("${name} (./${dir}/)")
	fi
done

if [ ${#failed[@]} -ne 0 ]; then
	echo "" >&2
	echo "fuzz: ${#failed[@]} of ${#targets[@]} target(s) failed:" >&2
	for f in "${failed[@]}"; do
		echo "  ${f}" >&2
	done
	echo "A crashing input is under the package's testdata/fuzz/<Name>/; commit it with the fix." >&2
	exit 1
fi

echo "fuzz: all ${#targets[@]} target(s) passed"
