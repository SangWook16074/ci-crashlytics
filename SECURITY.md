# Security & Privacy

## What is collected
For each sample:
- `/proc/meminfo` totals, memory PSI, cgroup v2 memory files, `/proc/vmstat oom_kill`, and load average.
- For the top-N processes by RSS: pid, ppid, `comm`, RSS, oom_score/oom_score_adj, and a **redacted command summary**.

The command summary contains only:
- the executable basename,
- an allow-listed marker that identifies well-known tools (e.g. `GradleDaemon`, `KotlinCompileDaemon`),
- the heap flag (`-Xmx…`, `--max-old-space-size=…`).

All other arguments are dropped, so paths, URLs and tokens never leave `/proc`. This is tested in `internal/collector/redact_test.go`.

Other data collected:
- Kernel log lines that report OOM kills (process name/pid/RSS only).
- With `ci-crashlytics run`: lines matching OOM signatures (max 50, 300 chars each) and the exit status.

## What is NOT collected
- Environment variables.
- Secrets, tokens, credentials.
- Source code.
- Full logs: analyze-run streams the job log and keeps only matching lines.

The collector receives a filtered environment: it gets the runtime token for
uploading checkpoints, but not your secrets/env.

## Where data goes
Only to **artifacts of the same workflow run**, using the job's own short-lived
`ACTIONS_RUNTIME_TOKEN`. Nothing is sent to third parties. Retention defaults
to 7 days (`retention-days`).

## Privileges
`sudo -n` is used only if passwordless, for two purposes:
1. lowering the collector's `oom_score_adj`,
2. reading `dmesg`.

Both can be turned off: `protect-collector: false`, `kernel-log: off`.

## Reporting a vulnerability
Please use GitHub private vulnerability reporting on this repository.
Do not open public issues for security problems.
