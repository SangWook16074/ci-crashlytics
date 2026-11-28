# ADR 0003: Diagnosis in the post step and in a separate `workflow_run` analyzer

Status: accepted

When the job ends normally, the post step stops the collector and writes the
report to the job summary. When the runner dies, there is no post step.

A second, small workflow (`on: workflow_run: types: [completed]`) then runs on a
healthy runner. It downloads the checkpoints, reads the job conclusion,
check-run annotations ("lost communication", "shutdown signal", timeout) and
OOM-like lines of the job log via REST, and runs the same rule engine.

This workflow is **required** for the "runner died" case, and the README says
so in the install steps rather than hiding it. Constraint: `workflow_run` only
fires for workflow files on the default branch.
