# End-to-end results on GitHub-hosted runners

- Environment: private disposable repository, `ubuntu-latest` x64, 2 vCPU, 7.7 GiB, cgroup v2, kernel OOM log via sudo only.
- Workflow: [`e2e/e2e.yml`](../e2e/e2e.yml).
- Analyzer: `ci-crashlytics analyze-run` (same binary as the `analyze` action).
- Raw report: [`e2e-run3.json`](e2e-run3.json), run of 2026-11-28 with commit "lighter process scan".

| Job | Failure type | Confidence | Samples recovered | Last sample → job end | Last used | PSI full avg10 | Collector RSS | Collector CPU |
|---|---|---|---|---|---|---|---|---|
| system-oom | SYSTEM_OOM | PROBABLE | 19 | 7s | 99% | 83.25 | 13 MiB | 0.56% |
| heap-oom | APPLICATION_HEAP_OOM | CONFIRMED | 3 | 3s | 15.2% | 0 | 13 MiB | 1.29% |
| runner-oom-killed | SYSTEM_OOM | PROBABLE | 29 | 4s | 98.7% | 80.9 | 14 MiB | 0.39% |
| normal | NO_FAILURE_DETECTED | CONFIRMED | 17 | 3s | 10% | 0 | 15 MiB | 0.23% |
| sigkill-no-oom | KILLED_NO_OOM_EVIDENCE | PROBABLE | 7 | 3s | 10.1% | 0 | 14 MiB | 0.50% |
| vm-death | UNKNOWN | UNKNOWN | 23 | n/a | 41.6% | 0 | 14 MiB | 0.27% |
| heap-oom-unwrapped | APPLICATION_HEAP_OOM | CONFIRMED | 3 | 3s | 17.1% | 0 | 13 MiB | 1.57% |

The `vm-death` job was still `in_progress` when analyzed. GitHub had not
declared the runner lost more than 20 minutes after the hard reboot, so we
cancelled the run to stop using minutes. Its kill time can only be estimated,
because the job log was lost:
- the collector's first sample was 04:08:57Z;
- the step reboots ~45 s after the action starts;
- the last recovered sample was 04:09:41.7Z;
- so ≈2–4 s of data was lost (estimate).

The verdict UNKNOWN is correct: memory was at 41.6% and nothing indicated OOM.

"Last sample → job end" uses GitHub's `completed_at`, which is an upper bound on data loss.

## Observations
1. **The protocol changed under us.** On run 1, `CreateArtifact` rejected requests with `mime_type a valid mime_type is required` (HTTP 400). Builds were unaffected (fail-open); fixed by sending `mime_type: application/zip`.
2. **Host OOM does not reach the kernel OOM killer on hosted runners.**
   - In `system-oom` and `runner-oom-killed`, `oom_kill` stayed 0.
   - PSI `full avg10` reached 80+, and then the runner got "The runner has received a shutdown signal."
   - The check-run annotation only says "The operation was canceled."; the shutdown text exists only in the job log. The analyzer reads both.
3. **Post steps do not run** when the runner is shut down. The only report comes from the checkpoints and the `workflow_run` analyzer.
4. **The job log of a hard-rebooted VM is gone.** The logs API returned `BlobNotFound` for `vm-death` jobs, while the checkpoint artifacts were downloadable.
5. A detached collector survives until the end of the job. The runner then kills it as an orphan ("Terminate orphan process: pid (…) (ci-crashlytics-linux-amd64)").
6. Unwrapped heap OOMs are still CONFIRMED from the job log when the runner survives.
7. CPU overhead is higher in jobs that last only a few seconds (≈1.3–1.6 %), because fixed start-up work (sudo/dmesg probe, first full scan) dominates. In longer jobs it was 0.2–0.6 %.
8. **Hard VM reboot (`sysrq b`):** GitHub left the job `in_progress` for over 20 minutes, with no conclusion or annotation. The 23 checkpointed samples were readable through the REST API the whole time.

## Consumer test with the published action (`@v0`)
The private test repo used `uses: SangWook16074/ci-crashlytics@v0` and `SangWook16074/ci-crashlytics/analyze@v0`, exactly as in the README.

| Job | Result |
|---|---|
| `java -Xmx64m` heap OOM (wrapped) | APPLICATION_HEAP_OOM / CONFIRMED |
| `gradle eat` with `org.gradle.jvmargs=-Xmx12g` | runner got "shutdown signal". The analyzer reported SYSTEM_OOM / PROBABLE: 98.4% used, PSI full 77.6, top consumer `java [gradle-daemon] -Xmx12g` 7.0 GiB, advice to review `org.gradle.jvmargs`; gap 7 s |
| no checkout, `sleep 20` | NO_FAILURE_DETECTED |

Bug found and fixed:
- The analyzer read the ci-crashlytics report printed by its own post step back from the job log, which duplicated evidence.
- It also re-printed `##[error]` prefixes from log lines.
- `FilterLog` now skips our report block and strips workflow-command prefixes.
