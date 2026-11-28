# Contributing

Work is issue-driven: open an issue, and a branch is created for you (`feature/`, `fix/` or `hotfix/`). Open the PR into the branch it came from (`develop`, or `main` for hotfixes). Full flow, release steps and SemVer rules: [docs/branching.md](docs/branching.md).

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
