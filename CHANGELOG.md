# Changelog

## 0.1.0 (unreleased)
- Collector: host, cgroup v2, PSI, vmstat and per-process memory sampling; kernel OOM capture.
- Rotating A/B artifact checkpoints that survive runner/VM death.
- Rule-based diagnosis with confidence levels; text, Markdown (job summary) and JSON reports.
- `ci-crashlytics run` wrapper (exit status + runtime OOM messages).
- `analyze` composite action for `workflow_run` post-mortems.
