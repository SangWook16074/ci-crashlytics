# ADR 0002: Rotating artifact checkpoints as the crash-resistant channel

Status: accepted. The local experiment validated it; see feasibility.md H1 for the GitHub-hosted result.

## Context
When the VM dies, these are all lost: the post step, `$GITHUB_STEP_SUMMARY`
(uploaded only after a step finishes), and the unfinished log page of the
running step (pages are uploaded at 8 MB or at step end, per actions/runner
`Logging.cs`). Data must leave the VM *periodically, before* the failure.

## Options considered
| Channel | Survives VM death | Needs infra | Notes |
|---|---|---|---|
| Step log (stdout) | No (current page lost) | No | Background process output after its step ends is not captured at all |
| Job summary | No | No | Written after step completion only |
| Post step / `if: always()` | No | No | Never runs if the VM is gone |
| **Artifacts v4, periodic** | **Yes (once finalized)** | **No** | Uses the toolkit's Twirp API + runtime token |
| GitHub REST (e.g. gists, issues) | Yes | PAT/secret | Needs extra credentials and permissions; noisy |
| External storage (S3 etc.) | Yes | Yes | Violates zero-infra default; possible future opt-in |

## Decision
The collector uploads a small zip (session, last N samples, events) every 15 s,
and every 4 s under pressure. It alternates two artifact names, `…-a` and
`…-b`. Each write deletes and re-creates only one slot, so one complete
checkpoint is always readable. Uploads start at job start and never for the
first time under pressure.

## Risks
- The Twirp `ArtifactService` endpoints are used by `@actions/artifact` but are
  not a documented public API. A protocol change would disable checkpoints;
  the collector logs the failure and the build is unaffected (fail-open).
- We use a single blob `PUT` (`x-ms-blob-type: BlockBlob`), while the toolkit
  uses block uploads. Whether the backend accepts this is verified in the e2e repo.
- There is a limit of 500 artifacts per job. We use 2 names, and delete+create
  does not accumulate artifacts (verify in e2e).
- Checkpoint size is bounded: a 900-sample ring is ~100–300 KB zipped.
