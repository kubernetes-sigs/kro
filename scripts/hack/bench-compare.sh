#!/usr/bin/env bash
# Runs the benchmarks on BENCH_BASE and on the working tree, in alternating
# rounds on the same machine, and compares them with benchstat.
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "${REPO_ROOT}"

BENCH_BASE="${BENCH_BASE:-main}"
BENCH_COUNT="${BENCH_COUNT:-6}"
BENCHSTAT="${BENCHSTAT:-${REPO_ROOT}/bin/benchstat}"
LIFECYCLE="test/integration/suites/perf"
# Prow uploads ARTIFACTS.
OUT="${ARTIFACTS:-${REPO_ROOT}/_artifacts}/bench"
mkdir -p "${OUT}"

run_benchmarks() {
	(cd "$1" && go test -run '^$' -bench . -benchmem -timeout 1h \
		./pkg/... "./${LIFECYCLE}/") | tee -a "$2"
}

base_tree="$(mktemp -d)"
# The fallback is for a BENCH_BASE that could not be added as a worktree.
trap 'git worktree remove --force "${base_tree}" 2>/dev/null || rm -rf "${base_tree:?}"' EXIT
git worktree add --detach "${base_tree}" "${BENCH_BASE}"
# Both sides run the lifecycle benchmark of the working tree: the same workload.
rm -rf "${base_tree:?}/${LIFECYCLE}"
cp -R "${LIFECYCLE}" "${base_tree}/${LIFECYCLE}"

rm -f "${OUT}/base.txt" "${OUT}/head.txt"
# Alternating rounds: drift of the machine lands in both sides as variance.
for _ in $(seq "${BENCH_COUNT}"); do
	run_benchmarks "${base_tree}" "${OUT}/base.txt"
	run_benchmarks "${REPO_ROOT}" "${OUT}/head.txt"
done

"${BENCHSTAT}" "base=${OUT}/base.txt" "head=${OUT}/head.txt" | tee "${OUT}/benchstat.txt"

# The digest: what benchstat did not mark as noise, per lifecycle.
awk '
	/vs base/ { unit = $2 }
	/\(p=/ {
		group = "pkg"
		if ($1 ~ /^(Instances|Graphs)\//) { group = $1; sub(/\/.*/, "", group) }
		rows[group]++
		if ($0 ~ /~/) next
		changed[group]++
		for (i = 2; i <= NF; i++) if ($i ~ /^[+-][0-9.]+%$/) list[group] = list[group] (list[group] ? ", " : "") unit " " $i
	}
	END {
		printf "Instances:         %s\n", (list["Instances"] ? list["Instances"] : "no change")
		printf "Graphs:            %s\n", (list["Graphs"] ? list["Graphs"] : "no change")
		printf "Benchmarks in pkg: %d of %d rows changed\n", changed["pkg"], rows["pkg"]
	}
' "${OUT}/benchstat.txt" | tee "${OUT}/summary.txt"
