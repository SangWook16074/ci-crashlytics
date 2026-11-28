# Diagnosis rules

The engine (`internal/analyze/rules.go`) is deterministic. Rules are evaluated
in order. The first one that matches becomes the primary finding, and later
matches are listed as "Other findings".

## Confidence levels
| Level | Meaning |
|---|---|
| CONFIRMED | A direct record of the failure mechanism exists (kernel OOM record, kernel OOM counter, runtime OOM message, timeout annotation). |
| PROBABLE | Strong indirect evidence (runner lost **and** memory ≥95% at the last sample; SIGKILL while kernel counters show no OOM). |
| SUSPECTED | Consistent but weak evidence (runner lost while memory ≥85% and rising; SIGKILL with high memory but no counters). |
| UNKNOWN | Not enough evidence. The report says what is missing. |

## Rules
1. **Kernel log OOM record** (`Out of memory: Killed process` / `Memory cgroup out of memory`).
   - CONTAINER_OOM if the cgroup is memcg-scoped and has a limit; otherwise SYSTEM_OOM. CONFIRMED.
2. **Kernel OOM counters**
   - `memory.events` `oom_kill`+`oom` increased under a cgroup limit → CONTAINER_OOM, CONFIRMED.
   - Else `/proc/vmstat oom_kill` increased → SYSTEM_OOM, CONFIRMED (victim name may be unknown).
3. **Runtime OOM text** in the output of `ci-crashlytics run` or the job log: `java.lang.OutOfMemoryError`, `JavaScript heap out of memory`, `fatal error: runtime: out of memory`, `MemoryError`, `memory allocation of N bytes failed`, `cc1plus: out of memory`, and others.
   - APPLICATION_HEAP_OOM, CONFIRMED.
4. **Timeout / cancellation** (needs analyze-run).
   - `exceeded the maximum execution time` → TIMEOUT.
   - `cancelled` without runner loss → CANCELLED (PROBABLE, because the reason for the cancellation is not known).
5. **Runner lost or data stopped abruptly** (needs analyze-run).
   - last sample ≥95%, or PSI full ≥10, or cgroup ≥95% → SYSTEM_OOM, PROBABLE.
   - ≥85% and rising → SUSPECTED_OOM, SUSPECTED.
   - Otherwise → RUNNER_CONNECTION_LOST, SUSPECTED.
6. **SIGKILL / exit 137** of a wrapped command.
   - Kernel counters available and unchanged → KILLED_NO_OOM_EVIDENCE, PROBABLE.
   - Counters unavailable and memory high → SUSPECTED_OOM.
   - Otherwise → UNKNOWN.
7. Fallback: UNKNOWN (failed job) or NO_FAILURE_DETECTED.

## Things the report never conflates
- **Last observed** vs. **moment of failure.** Every report states the last sample time and, with analyze-run, the gap to the job end.
- **Top consumer** vs. **killed process.** Kernel-reported victims are listed separately.
- **Host** vs. **cgroup** memory. `memory_scope` is `cgroup` when a cgroup limit below host RAM binds; host values are reported too.
- **RSS sum** over-counts shared pages and is never used as total usage. We use `MemAvailable` or `memory.current`.
