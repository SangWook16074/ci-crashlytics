# Contributing

```sh
make test          # unit + scenario tests (no root, no Docker)
make scenarios     # destructive OOM/kill scenarios in disposable Docker containers
make bench         # overhead benchmark in Docker
make build         # rebuild bin/ (commit the result)
```

Rules:
- stdlib only;
- every diagnosis change needs a scenario in `internal/analyze/rules_test.go`;
- never raise confidence without a direct signal (see docs/diagnosis.md);
- destructive tests only in containers or a disposable test repository (`e2e/`).
