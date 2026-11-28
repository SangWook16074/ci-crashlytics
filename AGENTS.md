# AGENTS.md: guide for AI agents and contributors

- Language: Go, stdlib only. Run `go vet ./... && go test ./...` before every change.
- Layout:
  - `cmd/ci-crashlytics` CLI;
  - `internal/procfs` parsers (fixture-tested);
  - `internal/collector` sampler + checkpoints;
  - `internal/artifact` artifact v4 Twirp client;
  - `internal/analyze` rule engine + renderers;
  - `internal/github` REST client for the post-mortem analyzer;
  - `internal/wrap` command wrapper;
  - `action/` JS glue (no npm dependencies);
  - `analyze/` composite action;
  - `e2e/` destructive workflows for a disposable repo;
  - `test/docker` local scenarios + benchmark.
- Invariants:
  1. Fail-open: tool errors must never change the user's build result. `ci-crashlytics run` must propagate the child's exit code.
  2. Never store raw argv or env. Extend `collector/redact.go` allow-lists only.
  3. CONFIRMED requires a direct signal (docs/diagnosis.md). Add a scenario to `internal/analyze/rules_test.go` for every rule change.
  4. Distinguish last observed vs. failure moment, top consumer vs. killed process, and host vs. cgroup.
  5. Do not fabricate benchmark or e2e numbers. Record measured output in `docs/`.
- Rebuild `bin/` with `make build` when Go code changes (the action runs the committed binaries).
- Destructive tests: Docker (`make scenarios`) or a disposable test repo only.
