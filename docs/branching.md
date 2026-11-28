# Branching, issues and versioning

## Branches
| Branch | From | Merges into | Purpose |
|---|---|---|---|
| `main` | - | - | Released code only. Every commit on `main` is tagged `vX.Y.Z`. Users pin `@v0` / `@vX.Y.Z`. |
| `develop` | `main` | `main` (via `release/*`) | Integration branch for the next release |
| `feature/<issue>-<slug>` | `develop` | `develop` | New capability (issue label `enhancement`) |
| `fix/<issue>-<slug>` | `develop` | `develop` | Non-urgent bug fix (issue label `bug`) |
| `release/X.Y.Z` | `develop` | `main`, then back to `develop` | Release prep: bump `VERSION`, CHANGELOG, `make build` |
| `hotfix/<issue>-<slug>` | `main` | `main`, then back to `develop` | Urgent fix of a released version (issue label `hotfix`) |

`main` and `develop` are protected:
- changes go through a pull request;
- CI (`test`) and `branch-policy` must pass;
- no force pushes or deletion.

`branch-policy` rejects PRs that do not follow the table above.

## Issue-driven work
1. Open an issue with the Bug or Feature template.
2. The `issue-branch` workflow creates the branch automatically and comments the checkout command:
   - `feature/12-memory-trend` from `develop`;
   - `fix/13-…` for `bug`;
   - `hotfix/14-…` from `main` when a maintainer adds the `hotfix` label.
3. Work on that branch, open a PR into its base with `Closes #<issue>`.

## Versioning: Semantic Versioning 2.0.0
`MAJOR.MINOR.PATCH`:
- **MAJOR**: incompatible change to action inputs/outputs, the report JSON schema (`schema_version`), or the checkpoint format.
- **MINOR**: new diagnosis rules, inputs or report fields, backwards compatible.
- **PATCH**: bug fixes and doc changes.
- While `0.y.z`, MINOR may contain breaking changes, but they are called out in CHANGELOG.

The single source of truth is the `VERSION` file. The binary embeds it (`ci-crashlytics version`).

## Releasing
```sh
git switch develop && git pull
git switch -c release/0.2.0
echo 0.2.0 > VERSION
# move CHANGELOG "Unreleased" items under "## 0.2.0"
make build && git commit -am "release 0.2.0"
git push -u origin release/0.2.0       # PR: release/0.2.0 -> main
# after merge:
git switch main && git pull && git tag v0.2.0 && git push origin v0.2.0
# then PR main -> develop (or release/0.2.0 -> develop)
```

Pushing the tag runs `release.yml`, which:
- checks that the tag matches `VERSION`, that it is on `main`, and that CHANGELOG has a section for it;
- re-checks that the committed binaries match a fresh build (the builds are reproducible: pinned toolchain, `-trimpath -buildvcs=false`);
- creates the GitHub Release with the binaries and SHA256SUMS;
- moves the major tag (`v0`).

A hotfix follows the same flow, except the PR is `hotfix/*` → `main` with a PATCH bump.
