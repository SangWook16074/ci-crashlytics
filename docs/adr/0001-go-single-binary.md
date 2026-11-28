# ADR 0001: Go single static binary + thin JS action

Status: accepted

## Context
The collector runs next to the build for the whole job and must survive
memory pressure. It must not need a runtime install and must stay small.

## Options
- **Node.js collector** (like workflow-telemetry-action): no build step, but a
  Node process idles at tens of MiB RSS, competing with the build at exactly the
  moment memory is scarce.
- **Shell script**: tiny, but spawns `ps`/`awk`/`cat` processes every sample,
  and those forks can fail under memory pressure. JSON, zip and HTTP uploads in
  shell are fragile.
- **Rust**: smallest footprint, but a heavier contributor toolchain for little
  gain over Go here.
- **Go**: one static binary (~7 MiB on disk), stdlib-only (procfs, zip, HTTP,
  JSON), no forks in the sampling loop.

## Decision
Go, with zero third-party dependencies. A ~60-line JS action (`node24`) only
starts the binary detached, and the post step stops it. JS is required anyway,
because `ACTIONS_RUNTIME_TOKEN`/`ACTIONS_RESULTS_URL` are only exposed to JS
actions (actions/runner `NodeScriptActionHandler.cs`).

## Consequences
- Measured collector RSS was 10–14 MiB in the Docker experiments (see `docs/benchmark.md`).
- Prebuilt linux/amd64 and linux/arm64 binaries are committed in `bin/`.
  Releases must rebuild them, and CI warns when they are stale.
