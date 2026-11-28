Closes #

## Change

## Branch flow
- [ ] `feature/*` / `fix/*` → `develop`
- [ ] `release/x.y.z` → `main` (and back to `develop`)
- [ ] `hotfix/*` → `main` (and back to `develop`)

## Checklist
- [ ] `go vet ./... && go test ./...` pass
- [ ] `make build` re-run if Go code changed (bin/ is committed)
- [ ] Rule changes have a scenario in `internal/analyze/rules_test.go`
- [ ] CHANGELOG.md updated under `Unreleased`
