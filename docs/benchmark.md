# Benchmark

All numbers below were measured. Reproduce them with `make bench` (Docker) and `e2e/e2e.yml` (hosted).

## Collector self-cost, local Docker
Setup: linux/arm64, `--cpus=2 --memory=2g`, ~300 extra processes (`test/docker/bench.sh`).
CPU is computed from the collector's own utime+stime between its first and last sample.

| Scenario | Samples | Collector max RSS | Collector avg CPU (% of one core) |
|---|---|---|---|
| ~300 procs, idle, 2 s | 31 | 14.6 MiB | 0.50% |
| ~300 procs, memory churn, 2 s | 31 | 15.2 MiB | 0.48% |
| ~300 procs, idle, 0.5 s | 61 | 14.4 MiB | 1.93% |

## Collector self-cost, GitHub-hosted (ubuntu-latest, 2 vCPU)
Measured on run 3 (`docs/e2e-run3.json`, after the stat-only process scan).

| Job length | RSS | CPU |
|---|---|---|
| 30–60 s jobs | 13–15 MiB | 0.23–0.56% |
| < 10 s jobs | 13 MiB | 1.29–1.57% (start-up probes dominate) |

Before the optimization, which read `status` and `oom_score*` for every process, hosted CPU was 1.2–2.9%.

## Build duration overhead, local Docker
The workload is a fixed CPU loop plus 200 MiB of allocation (~1.9 s). Runs with and without the collector were interleaved, 4 repetitions each.

| | median | raw |
|---|---|---|
| without collector | 1.873 s | 1.870, 1.867, 1.915, 1.877 |
| with collector (2 s) | 1.901 s | 1.896, 1.906, 1.881, 1.918 |

The median overhead is **+1.5%**. The ranges overlap, so with n=4 this is not
distinguishable from noise. It is also **not proven to meet the ≤1% target**.
A longer, multi-minute benchmark on hosted runners is still to do.

## Against the initial targets
| Target | Status |
|---|---|
| RSS ≤ 30 MiB | **Met** (≤ 15.6 MiB everywhere) |
| CPU ≤ 1% of one core | **Met** at the default 2 s interval in jobs longer than ~30 s; not met at 0.5 s or in very short jobs |
| Build overhead ≤ 1% | **Inconclusive** (+1.5% median, within noise, n=4) |
| Bounded storage | Ring of 900 samples in checkpoints (≈2–5 KB zipped per job in e2e); local NDJSON capped at 32 MiB |
| Bounded network | One zip per 15 s (4 s under pressure), each a few KB. Up to 4 HTTPS calls per checkpoint |
