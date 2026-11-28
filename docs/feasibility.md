# Technical feasibility report

Status as of 2026-11-28. Tags used throughout:
- **[source]**: read in upstream code.
- **[docs]**: official documentation.
- **[local]**: reproduced in Docker on the author's machine (Docker Desktop, linux/arm64, cgroup v2).
- **[hosted]**: observed on GitHub-hosted `ubuntu-latest` in a private, disposable test repository.
- **[unverified]**: not yet confirmed by any of the above.

## 1. Existing solutions

| | workflow-telemetry-action¹ | dtinth/ci-observe | runs-on/action | **ci-crashlytics** |
|---|---|---|---|---|
| Resource monitoring | CPU/mem/net/disk, 5 s (`systeminformation`) | host, process, cgroup, PSI via Meta `below`, 1 s | CloudWatch agent, 10 s | host, cgroup v2, PSI, vmstat, 2 s |
| Process-level memory | No (process tracer records exec/exit, not memory) | Yes | No | Yes (top-N RSS, redacted) |
| OOM detection | None (no `oom` in `src/`) | None explicit | None | Kernel log + `vmstat oom_kill` + `memory.events` + runtime messages |
| Survives runner death | **No**: samples live in the worker's memory, read in the post step | **No**: store on local disk, dumped by `if: always()` | **Yes**: shipped to CloudWatch every ~5 s | **Yes**: rotating artifacts [hosted] |
| Post-mortem analysis | No | No | No | `workflow_run` analyzer |
| Infrastructure | none | Docker + ghcr image | RunsOn on your AWS account only | none |
| License | Apache-2.0 | MIT | MIT | MIT |

¹ The catchpoint repo now returns 404. We read the maintained fork `step-security/workflow-telemetry-action`, which has the same code. [source]

Conclusion: no inspected tool combines GitHub-hosted support, data that
survives runner loss, and an OOM diagnosis. This justifies a new project. The
closest overlap is ci-observe's data richness; we do not claim more detail
than `below`.

## 2. GitHub Actions architecture (answers to the 10 questions)

1. **Are logs already sent preserved?** Live console lines are pushed every 500 ms, but persisted log *pages* are uploaded only at 8 MB or at step end (`Runner.Common/Logging.cs`, `JobServerQueue.cs`). [source]
   - [hosted] Our test runs reached the server's log with the content of the killed step up to the kill, including the runner's "shutdown signal" error.
   - [hosted] After an abrupt VM reboot, the job log was **gone** (`BlobNotFound`), and the job stayed `in_progress` for over 20 minutes.
2. **Step log transfer.** Console feed every 500 ms in batches of ≤100 lines. Pages are 8 MB and results blocks 2 MB, finalized at step end. [source]
3. **Possible loss.** Up to the unfinished page/block of the current step. A detached background process's stdout is not part of any step log after its step ends. This is why stdout is not used as a channel.
4. **Periodic artifact upload during a run.** Yes. The collector uploads via the toolkit's Twirp `ArtifactService` with the job's runtime token. [hosted] 13 checkpoint artifacts appeared via the REST API while the run was still in progress.
5. **Artifacts after runner death.** [hosted] Checkpoints from the `system-oom` job, whose runner died with "received a shutdown signal", were downloadable after the run finished. Same for `runner-oom-killed`, and `vm-death`; see §4.
6. **Job summary on abnormal termination.** It is written only after a step completes (`FileCommandManager.ProcessFiles` in `finally`), so it is lost if the VM dies mid-step. [source]
7. **`workflow_run` for post-mortem analysis.** Fires on `completed` regardless of conclusion, but only for workflow files on the default branch. [docs]
   - [hosted] Our analyzer ran on a separate runner after each e2e run.
8. **Follow-up conditions.** `workflow_run` with `types: [completed]` fires for failure, cancelled and timed-out runs. [docs] Chaining is limited to 3 levels.
9. **Permissions.**
   - Collector: none beyond the runtime token that JS actions receive automatically (`NodeScriptActionHandler.cs`). [source]
   - Analyzer: `actions: read` (artifacts, jobs, logs) and `checks: read` (annotations).
10. **Public interfaces only?** Not fully. The REST API (analyzer) is public. The artifact Twirp endpoints are the ones the official `@actions/artifact` uses, but they are not documented as a public API. This is the main dependency risk; see ADR 0002.
    - [hosted] The protocol changed already: `version: 7` now requires `mime_type`, and our first run failed with HTTP 400 until we added it. Because of fail-open, the build was unaffected.

Other facts:
- Orphan processes are killed only in `FinalizeJob`, after post steps, via `RUNNER_TRACKING_ID`. A detached collector therefore lives until the post step. [source] [hosted] The log shows "Terminate orphan process: pid (…) (ci-crashlytics-linux-amd64)" after the runner died.
- Single-`PUT` Azure blob upload (instead of block upload) is accepted by the backend. [hosted]
- A/B rotation (delete + create of the same name) keeps exactly 2 artifacts per job. [hosted]

## 3. Linux interfaces on GitHub-hosted ubuntu-latest (private repo)

| Interface | Access | Notes |
|---|---|---|
| `/proc/meminfo`, `/proc/[pid]/stat`, `/proc/[pid]/status`, `oom_score*` | user | [hosted] |
| `/proc/pressure/memory` (PSI) | user | [hosted] present; `full avg10` reached 60.9 before the OOM shutdown |
| `/proc/vmstat oom_kill` | user | [hosted]; host-wide, not namespaced [local] |
| cgroup v2 | user | [hosted] `cgroup2fs`. The runner's processes live in `/system.slice/hosted-compute-agent.service`, with **no memory limit**, so host memory is the binding scope |
| `dmesg` | **sudo only** | [hosted] "Operation not permitted" without sudo; passwordless sudo works [docs][hosted] |
| `/proc/[pid]/smaps_rollup` (PSS) | user for own procs | Not used in MVP: reading it for every process is expensive; RSS + `MemAvailable` are enough for diagnosis |
| RAM | 7.7 GiB visible | Private repo, 2 vCPU [hosted]; public repos get 16 GB [docs] |

**Key hosted finding.** When the machine ran out of memory, GitHub's agent
shut the runner down *before* the kernel OOM killer fired. `oom_kill` stayed
at 0, and the job log only said "The runner has received a shutdown signal."
So on hosted runners a system-wide OOM usually cannot be CONFIRMED by kernel
evidence. ci-crashlytics reports it as PROBABLE, with PSI and the last-sample
evidence. [hosted]

## 4. Hypotheses

### H1: data survives runner/VM death
- **Local method.** Fake results service plus `docker kill` of the container that runs the collector. Five trials, alternating idle and memory pressure.
- **Local result.** 5/5 recovered.
  - Gap between the last recovered sample and the kill: 0.0, 5.0, 4.1, 3.0, 11.0 s. The idle trials use a 10 s checkpoint interval; the pressure trials use 4 s.
  - **Success.**
- **Hosted result.**

  | Job | How it died | Recovered | Last sample → job end (GitHub) |
  |---|---|---|---|
  | system-oom | runner shut down by host at OOM | yes, 14 samples | 4 s |
  | runner-oom-killed | Runner.Worker made OOM victim | yes, 20 samples | 6 s |
  | vm-death | `sysrq b` hard reboot | yes, 23 samples | ≈2–4 s before the reboot (estimated; the job log was lost) |

- **Limitation.** The gap is bounded by the checkpoint interval (15 s normal, 4 s under pressure) plus upload time. A spike faster than that is not observed.
- **Reproduce.** `test/docker/run-scenarios.sh runner_killed`; `e2e/e2e.yml`.

### H2: useful diagnosis without a server
Supported. Diagnosis needs only GitHub artifacts, the REST API and a
`workflow_run` workflow, with no external accounts. [hosted]

### H3: OOM classification with reasonable confidence
Supported. See the scenario table in README.

- Kernel/cgroup evidence gives CONFIRMED [local].
- Runtime messages give CONFIRMED [local][hosted].
- Hosted system OOM gives PROBABLE, because the kernel never fires; see above [hosted].
- A SIGKILL without OOM evidence is never labelled OOM [local][hosted].

### H4: acceptable overhead
See `docs/benchmark.md`.
- RSS is 14–16 MiB, under the 30 MiB target.
- CPU is ~0.45 % of one core at a 2 s interval with ~300 processes [local], and 1.2–2.9 % in short hosted jobs. The hosted figure was measured before the stat-only scan optimization and includes the startup probes.
- The target of ≤1 % is met at the default interval locally. On hosted runners it is [unverified] after the optimization; see `docs/e2e-results.md`.
