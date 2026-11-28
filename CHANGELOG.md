# Changelog

Format: [Keep a Changelog](https://keepachangelog.com/en/1.1.0/). Versioning: [SemVer](https://semver.org/).

## Unreleased
- Repository workflow: git-flow branches, issue-to-branch automation, branch policy check, tag-driven releases.
- Reproducible builds (`toolchain go1.27.4`, `-buildvcs=false`).

## 0.1.1
- analyze-run: do not cite our own post-step report from job logs; strip `##[error]` prefixes.

## 0.1.0
- Collector: host, cgroup v2, PSI, vmstat and per-process memory sampling; kernel OOM capture.
- Rotating A/B artifact checkpoints that survive runner/VM death.
- Rule-based diagnosis with confidence levels; text, Markdown (job summary) and JSON reports.
- `ci-crashlytics run` wrapper (exit status + runtime OOM messages).
- `analyze` composite action for `workflow_run` post-mortems.
