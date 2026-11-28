#!/usr/bin/env bash
# Overhead benchmark in a disposable container (2 CPUs, 2 GiB).
#  A) collector self-cost with ~300 processes: idle, memory churn, 0.5s interval
#  B) wall-clock of a fixed CPU+alloc workload with vs without the collector (interleaved)
set -euo pipefail
cd "$(dirname "$0")/../.."
ARCH=$(docker info --format '{{.Architecture}}'); case "$ARCH" in aarch64|arm64) A=arm64;; *) A=amd64;; esac
BIN=$PWD/bin/ci-crashlytics-linux-$A
OUT=$PWD/test/docker/results/bench; rm -rf "$OUT"; mkdir -p "$OUT"
REPS=${REPS:-5}
docker run --rm --cpus=2 --memory=2g -e REPS="$REPS" -v "$BIN:/cc:ro" -v "$OUT:/out" node:22-slim bash -c '
for i in $(seq 300); do sleep 1000 & done
/cc collect --dir /out/idle --interval 2s & P=$!; sleep 60; kill -TERM $P; wait $P
node -e "let a=[];setInterval(()=>{a.push(Buffer.alloc(8<<20,1)); if(a.length>100)a=[]},50)" & N=$!
/cc collect --dir /out/churn --interval 2s & P=$!; sleep 60; kill -TERM $P; wait $P; kill $N
/cc collect --dir /out/fast --interval 500ms & P=$!; sleep 30; kill -TERM $P; wait $P
for d in idle churn fast; do /cc analyze --dir /out/$d --format json > /out/$d.json; done
echo mode,rep,seconds > /out/workload.csv
for r in $(seq $REPS); do
  for mode in off on; do
    if [ $mode = on ]; then /cc collect --dir /out/w$r --interval 2s & P=$!; sleep 1; fi
    node -e "const t=Date.now();let s=0;for(let i=0;i<1e9;i++)s+=i%7;const a=[];for(let j=0;j<200;j++)a.push(Buffer.alloc(1<<20,j));console.log(\"'\$mode'\",'\$r',((Date.now()-t)/1000).toFixed(3))" | tr " " , >> /out/workload.csv
    if [ $mode = on ]; then kill -TERM $P; wait $P; fi
  done
done
'
python3 - "$OUT" <<'PY'
import json,sys,csv,statistics as st
o=sys.argv[1]
print("| Scenario | Samples | Collector max RSS | Collector avg CPU (% of 1 core) |")
print("|---|---|---|---|")
for d,label in [("idle","~300 procs, idle, 2s"),("churn","~300 procs, memory churn, 2s"),("fast","~300 procs, idle, 0.5s")]:
    r=json.load(open(f"{o}/{d}.json"))
    print(f"| {label} | {r['samples']} | {r['collector_max_rss_kb']/1024:.1f} MiB | {r['collector_avg_cpu_pct_of_one_core']:.2f}% |")
rows=list(csv.DictReader(open(f"{o}/workload.csv")))
off=[float(x['seconds']) for x in rows if x['mode']=='off']; on=[float(x['seconds']) for x in rows if x['mode']=='on']
print()
print(f"Workload median: off {st.median(off):.3f}s, on {st.median(on):.3f}s (n={len(off)} each), overhead {100*(st.median(on)-st.median(off))/st.median(off):+.2f}%")
print("raw off:",off); print("raw on:",on)
PY
