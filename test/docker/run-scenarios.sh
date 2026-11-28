#!/usr/bin/env bash
# Reproducible failure scenarios in disposable Docker containers.
#
# Every destructive action (OOM, SIGKILL, `docker kill`) happens inside a
# throwaway container with a hard memory limit. Nothing touches the host.
#
# Usage: test/docker/run-scenarios.sh [scenario...]
# Output: test/docker/results/<scenario>/{report.txt,report.json,...}
set -euo pipefail
cd "$(dirname "$0")/../.."
ROOT=$PWD
ARCH=$(docker info --format '{{.Architecture}}')
case "$ARCH" in aarch64|arm64) GOARCH=arm64 ;; *) GOARCH=amd64 ;; esac
BIN="$ROOT/bin/ci-crashlytics-linux-$GOARCH"
[ -x "$BIN" ] || { echo "build $BIN first (make build)"; exit 1; }
OUT="$ROOT/test/docker/results"
mkdir -p "$OUT"
IMG=debian:bookworm-slim
NODE_IMG=node:22-slim

# Fake runtime token: header.payload.sig with the Actions.Results scope.
b64() { printf '%s' "$1" | base64 | tr -d '=\n' | tr '/+' '_-'; }
TOKEN="$(b64 '{"alg":"none"}').$(b64 '{"scp":"Actions.GenericRead Actions.Results:11111111-run:22222222-job"}').sig"

# Common in-container prelude: start collector, run workload, stop collector.
prelude='
set -u
CC=/opt/cc/ci-crashlytics
S=/out/state
mkdir -p $S
$CC collect --dir $S --interval 1s --checkpoint-interval 5s --pressure-checkpoint-interval 2s $COLLECT_ARGS &
CPID=$!
sleep 3
'
finish='
kill -TERM $CPID 2>/dev/null; wait $CPID 2>/dev/null
$CC analyze --dir $S --format text > /out/report.txt
$CC analyze --dir $S --format json > /out/report.json
$CC analyze --dir $S --format markdown > /out/report.md
'

run() { # name memory image workload [extra docker args...]
  local name=$1 mem=$2 img=$3 workload=$4; shift 4
  local dir="$OUT/$name"; rm -rf "$dir"; mkdir -p "$dir"
  echo "=== $name"
  docker run --rm --name "cc-$name" --memory="$mem" --memory-swap="$mem" \
    -e COLLECT_ARGS="${COLLECT_ARGS:-}" -v "$BIN:/opt/cc/ci-crashlytics:ro" -v "$dir:/out" "$@" "$img" \
    bash -c "$prelude
$workload
echo \"workload exit code: \$?\" > /out/exit.txt
$finish" || true
  cat "$dir/exit.txt" 2>/dev/null || true
  python3 -c "import json;r=json.load(open('$dir/report.json'));print('  ->',r['failure_type'],r['confidence'],'| peak',r['peak_used_pct'],'| collector rss',r['collector_max_rss_kb'],'KiB cpu',round(r['collector_avg_cpu_pct_of_one_core'],2),'%')" 2>/dev/null || echo "  -> no report"
}

scenario_normal() {
  run normal 1g $IMG '$CC run --dir $S -- bash -c "for i in \$(seq 1 10); do echo build step \$i; sleep 1; done"'
}

scenario_gradual() { # grows to ~420MiB of a 512MiB container, then exits 0
  run gradual 512m $NODE_IMG '$CC run --dir $S -- node -e "
    const a=[]; let i=0;
    const t=setInterval(()=>{ a.push(Buffer.alloc(20*1024*1024,1)); if(++i>=21){clearInterval(t);setTimeout(()=>{},2000)} },500);"'
}

scenario_container_oom() {
  run container-oom 256m $IMG '$CC run --dir $S -- bash -c "tail /dev/zero"'
}

scenario_container_oom_gradual() { # observable growth: 16MiB every 300ms into a 300MiB limit
  run container-oom-gradual 300m $NODE_IMG '$CC run --dir $S -- node -e "const a=[];setInterval(()=>a.push(Buffer.alloc(16*1024*1024,1)),300)"'
}

scenario_heap_oom() { # real V8 heap OOM, far below the container limit
  run heap-oom 1g $NODE_IMG '$CC run --dir $S -- node --max-old-space-size=64 -e "const a=[]; while(true) a.push(new Array(1e6).fill(1.5));"'
}

scenario_sigkill() {
  run sigkill-no-oom 1g $IMG '$CC run --dir $S -- bash -c "sleep 3; kill -9 \$\$"'
}

scenario_collector_killed() { # collector dies; build must be unaffected
  run collector-killed 1g $IMG '( sleep 4; kill -9 $CPID ) &
$CC run --dir $S -- bash -c "sleep 8; echo build ok"; echo "build exit: $?" > /out/build-exit.txt'
  cat "$OUT/collector-killed/build-exit.txt"
}

# Hypothesis 1: kill the whole "runner" (container) and recover from the
# checkpoints that already reached the (fake) results service.
scenario_runner_killed() {
  local trials=${TRIALS:-5}
  local data="$OUT/runner-killed"; rm -rf "$data"; mkdir -p "$data"
  ( cd "$ROOT" && go build -o "$data/fakeresults" ./test/fakeresults )
  "$data/fakeresults" -addr :18080 -dir "$data/server" & local FPID=$!
  sleep 1
  echo "=== runner-killed ($trials trials)"
  echo "trial,mode,kill_at,last_sample,gap_s,samples,last_used_pct,failure_with_job_metadata,confidence" > "$data/results.csv"
  printf '%s' '{"conclusion":"failure","annotations":["The hosted runner: trial lost communication with the server."]}' > "$data/job.json"
  for i in $(seq 1 "$trials"); do
    local mode=idle wl='sleep 600'
    if (( i % 2 == 0 )); then mode=pressure; wl='node -e "const a=[];setInterval(()=>a.push(Buffer.alloc(16*1024*1024,1)),400)"'; fi
    rm -rf "$data/server"/*.zip
    local img=$IMG; [ $mode = pressure ] && img=$NODE_IMG
    docker run -d --rm --name cc-runner-$i --memory=600m --memory-swap=600m --add-host=host.docker.internal:host-gateway \
      -e ACTIONS_RUNTIME_TOKEN="$TOKEN" -e ACTIONS_RESULTS_URL="http://host.docker.internal:18080/" \
      -e GITHUB_JOB=build -e RUNNER_NAME="trial-$i" -v "$BIN:/opt/cc/ci-crashlytics:ro" "$img" \
      bash -c "/opt/cc/ci-crashlytics collect --dir /tmp/s --interval 2s --checkpoint-interval 10s --pressure-checkpoint-interval 4s --upload & sleep 2; $wl" >/dev/null
    local wait_s=$(( 20 + RANDOM % 15 ))
    [ $mode = pressure ] && wait_s=$(( 11 + RANDOM % 4 ))
    sleep "$wait_s"
    local kill_at; kill_at=$(python3 -c 'import time;print(time.time())')
    docker kill cc-runner-$i >/dev/null 2>&1 || true
    sleep 1
    local zips; zips=$(ls "$data/server"/*.zip 2>/dev/null || true)
    if [ -z "$zips" ]; then echo "$i,$mode,$kill_at,,,0,NO_DATA," >> "$data/results.csv"; continue; fi
    # analyze on the host with the darwin/linux native binary
    go run ./cmd/ci-crashlytics analyze --format json --job "$data/job.json" $zips > "$data/trial-$i.json"
    go run ./cmd/ci-crashlytics analyze --format text --job "$data/job.json" $zips > "$data/trial-$i.txt"
    python3 - "$data/trial-$i.json" "$kill_at" "$i" "$mode" >> "$data/results.csv" <<'PY'
import json,sys,datetime
r=json.load(open(sys.argv[1])); kill=float(sys.argv[2])
ls=datetime.datetime.fromisoformat(r['last_sample'].replace('Z','+00:00')).timestamp()
print(f"{sys.argv[3]},{sys.argv[4]},{kill:.1f},{r['last_sample']},{kill-ls:.1f},{r['samples']},{r['last_used_pct']},{r['failure_type']},{r['confidence']}")
PY
    tail -1 "$data/results.csv"
  done
  kill $FPID 2>/dev/null || true
}

ALL=(normal gradual container_oom container_oom_gradual heap_oom sigkill collector_killed runner_killed)
for s in "${@:-${ALL[@]}}"; do "scenario_${s//-/_}"; done
