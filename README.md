# CI Crashlytics

**Crashlytics for CI/CD. Know why your runner died.**

## Problem
A GitHub Actions job runs out of memory, and the only thing you get is:

```
##[error]The runner has received a shutdown signal.
##[error]The operation was canceled.
```

There is no stack trace, no post step and no uploaded logs. Resource monitors
that keep samples in memory or on the runner's disk lose them together with
the runner.

## Why CI Crashlytics?
- **Crash-resistant.** A tiny collector streams rotating checkpoints into the
  run's own artifacts while the job runs: every 15 s, and every 4 s under memory
  pressure. When the VM dies, a separate workflow downloads them and explains
  what happened.
- **Diagnosis, not charts.** A rule engine classifies the failure:
  SYSTEM_OOM, CONTAINER_OOM, APPLICATION_HEAP_OOM, SUSPECTED_OOM,
  KILLED_NO_OOM_EVIDENCE, RUNNER_CONNECTION_LOST, TIMEOUT, CANCELLED or
  UNKNOWN. Each result has a confidence level, evidence and limitations.
- **Zero infrastructure.** No server, account or secret is needed; data stays in your repo's artifacts.
- **Small.** Single static Go binary, 14–16 MiB RSS (measured).

This is the real output of the analyzer for the hosted-runner OOM above
(`e2e/e2e.yml` job `system-oom`, private repo, 2 vCPU / 7.7 GiB):

```text
Job: system-oom
Failure Type: SYSTEM_OOM
Confidence: PROBABLE
Runner died while memory was critical (98.6% used at last sample).

Last Observed Memory: 7.6 GiB / 7.7 GiB (98.6%, host)
Last Successful Sample: 04:07:15 UTC (14 samples)
Gap to job end reported by GitHub: 4s

Top Memory Consumers (at peak, RSS):
1. python3 [python]                            7.0 GiB  (pid 2207)
2. provjobd1048726                             102 MiB  (pid 1991)

Evidence:
- /proc/vmstat oom_kill delta during observation: 0.
- The collector did not stop gracefully (no final checkpoint): the VM/runner probably died.
- Last memory PSI: some avg10=62.2 full avg10=60.9.

Limitations:
- No kernel OOM record was recovered; OOM is inferred from the last sample.
```

## Quick Start
**1. Add the collector as the first step of the jobs you want to protect.**

```yaml
steps:
  - uses: actions/checkout@v4
  - uses: SangWook16074/ci-crashlytics@v0   # starts the collector, post step writes the report
  - run: ./gradlew assembleRelease
```

**2. Required for the "runner died" case: add the analyzer workflow.** It must be on the default branch.

```yaml
# .github/workflows/crashlytics.yml
name: crashlytics
on:
  workflow_run:
    workflows: [Android Build]   # names of the workflows to analyze
    types: [completed]
permissions: { actions: read, checks: read, contents: read }
jobs:
  analyze:
    if: github.event.workflow_run.conclusion != 'success'
    runs-on: ubuntu-latest
    steps:
      - uses: SangWook16074/ci-crashlytics/analyze@v0
```

**3. Optional: wrap a command** to record its exact exit status and runtime OOM messages (JVM, V8, Go, Python, Rust, cc):

```yaml
  - run: ci-crashlytics run -- ./gradlew assembleRelease
```

Without the wrapper, the analyzer still finds those messages in the job log
when the log is available.

## Example diagnostic reports
These were all measured, not invented. [hosted] means a GitHub-hosted runner; [local] means a Docker container.

| Scenario | Result |
|---|---|
| Normal build [local][hosted] | NO_FAILURE_DETECTED |
| Gradual increase to 88% of a container limit [local] | NO_FAILURE_DETECTED + "close to the limit" |
| Container OOM, 256 MiB, spike faster than sampling [local] | CONTAINER_OOM / CONFIRMED (memory.events) + limitation "peak not observed" |
| Container OOM, gradual [local] | CONTAINER_OOM / CONFIRMED, peak 95.6% |
| Node heap OOM (wrapped) [local][hosted] | APPLICATION_HEAP_OOM / CONFIRMED |
| Node heap OOM (not wrapped, from job log) [hosted] | APPLICATION_HEAP_OOM / CONFIRMED |
| Host OOM, runner shut down [hosted] | SYSTEM_OOM / PROBABLE |
| Gradle task eats the host, `-Xmx12g` [hosted, via published `@v0`] | SYSTEM_OOM / PROBABLE, top consumer `java [gradle-daemon] -Xmx12g` 7.0 GiB, Gradle jvmargs advice |
| JVM `java.lang.OutOfMemoryError: Java heap space` [hosted, via published `@v0`] | APPLICATION_HEAP_OOM / CONFIRMED |
| Runner.Worker killed by OOM [hosted] | SYSTEM_OOM / PROBABLE |
| `kill -9` without memory pressure [local][hosted] | KILLED_NO_OOM_EVIDENCE / PROBABLE (never OOM) |
| Collector itself killed [local] | build unaffected (exit 0) |
| Container/"VM" killed [local] | data recovered 5/5, gap 0–11 s |
| Hard VM reboot (`sysrq b`) [hosted] | job log lost (`BlobNotFound`); 23 samples recovered from checkpoints, ≈2–4 s gap |

Details: `docs/e2e-results.md`, `docs/feasibility.md`.

## Architecture
```
 job runner (may die)                          healthy runner (workflow_run)
 ┌───────────────────────────────┐            ┌──────────────────────────────┐
 │ action main.js ─spawn─▶ collector (Go)     │ analyze-run                  │
 │   /proc, cgroup v2, PSI,      │  every     │  • download checkpoints      │
 │   vmstat, sudo dmesg          │ 15s / 4s   │  • jobs API, annotations     │
 │        │ ring buffer          │──────────▶ │  • job log OOM / runner-lost │
 │        ▼ zip ─ artifact a/b ──┼─ Artifacts │  • rule engine → summary     │
 │ post.js: stop, report summary │   (v4)     └──────────────────────────────┘
 └───────────────────────────────┘
```
Design decisions: `docs/adr/`. Diagnosis rules and confidence: `docs/diagnosis.md`.

## Comparison with existing solutions
Verified against their source code on 2026-11-28; full table in `docs/feasibility.md`.

| | workflow-telemetry-action | ci-observe | runs-on/action | ci-crashlytics |
|---|---|---|---|---|
| Data survives runner death | No | No | Yes (CloudWatch) | Yes (artifacts) |
| OOM diagnosis | No | No | No | Yes |
| Per-process memory | No | Yes | No | Yes (top-N) |
| GitHub-hosted, no infra | Yes | Yes (Docker) | No (RunsOn/AWS) | Yes |

ci-observe records much richer data (Meta `below`). Use it if you want deep
profiling of jobs that finish.

## Supported environments
- Linux runners on x64 and arm64. Tested on GitHub-hosted `ubuntu-latest` and Docker (cgroup v2).
- cgroup v1 hosts: host-level data only.
- macOS and Windows: the action prints a warning and does nothing.
- Container jobs (`container:`): JS actions run inside the container, so only container-level `/proc` is visible. [unverified]

## Configuration
| Input | Default | |
|---|---|---|
| `interval` | 2 | sampling interval (s) |
| `warning-threshold` | 85 | % used that counts as pressure |
| `checkpoint-interval` / `pressure-checkpoint-interval` | 15 / 4 | artifact checkpoint cadence (s) |
| `upload` | true | disable to keep data local only |
| `retention-days` | 7 | checkpoint artifact retention |
| `kernel-log` | auto | `auto`, `dmesg`, `sudo`, `off` |
| `protect-collector` | true | lower the collector's `oom_score_adj` via passwordless sudo |
| `summary` | true | write the job summary in the post step |

## Limitations
- The last observed sample is up to one checkpoint interval old. A spike faster than the sampling interval is not observed, and the report says so.
- On GitHub-hosted runners, the host agent shut the runner down **before** the kernel OOM killer acted in our tests, so host OOM is PROBABLE, not CONFIRMED.
- Checkpoints use the artifact service protocol of `@actions/artifact`. It is not a documented public API and has already changed once (`mime_type`). If it breaks, the collector logs it and your build is unaffected.
- Each job keeps 2 artifacts (`ci-crashlytics-<job>-<hash>-a|b`).
- The `workflow_run` analyzer only runs from the default branch.

## Security & Privacy
No env vars, secrets or command arguments are collected (only a redacted
process summary), and data stays in your run's artifacts. See `SECURITY.md`.

## Benchmark
See `docs/benchmark.md`.

## Contributing
See `CONTRIBUTING.md`. License: MIT.
