# ADR 0004: Deterministic rule engine with explicit confidence

Status: accepted

No LLM or external service is used. Each rule needs a direct signal to reach
CONFIRMED:

- a kernel log OOM record,
- an increase in `/proc/vmstat oom_kill`, or `memory.events oom_kill` together with `oom` under a cgroup limit,
- a runtime OOM message (JVM, V8, Go, Python, Rust, cc).

Indirect signals (runner lost, last sample ≥95%, rising trend, exit 137) only
reach PROBABLE or SUSPECTED. A SIGKILL while the kernel counters did not move
is reported as `KILLED_NO_OOM_EVIDENCE`, never as OOM. See `docs/diagnosis.md`.
