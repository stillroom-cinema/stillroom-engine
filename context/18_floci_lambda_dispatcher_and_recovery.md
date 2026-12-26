# Step 18 — Lambda dispatch and recovery design

> Status — The original Lambda-to-launcher path is historical. Lambda dispatch survives through Cloud Run, and recovery now operates on task rows.

## The two responsibilities

- Immediate dispatch starts compute promptly after the API creates a job.
- Periodic recovery finds work whose original launch was missed, or whose worker lease expired, and starts a replacement execution.

Keeping these responsibilities independent means an API request can finish even when compute startup fails. The database retains the information required for another attempt.

## Original development flow

The API invoked a Lambda function in FloCI during local development. Lambda forwarded the wake to the local launcher from Step 17, which started a Docker worker. The production plan proposed a replaceable compute adapter. Periodic database recovery was designed alongside the dispatcher and completed later during the Cloud Run and Terraform stages.

## Current implementation

1. [internal/dispatcher/lambda/lambda.go](../internal/dispatcher/lambda/lambda.go) sends the wake event.
2. [cmd/dispatcher/main.go](../cmd/dispatcher/main.go) receives the job ID and stage and invokes Cloud Run Jobs through [internal/dispatcher/cloudrun.go](../internal/dispatcher/cloudrun.go).
3. [cmd/recoverer/main.go](../cmd/recoverer/main.go) recovers expired task leases and atomically reserves eligible job/stage groups. It uses the eligible task count when launching Cloud Run executions.
4. [internal/repository/postgres/task_repo.go](../internal/repository/postgres/task_repo.go) owns task leases, retries and dispatch reservation.

The current worker uses task-level ownership introduced in Step 23. Earlier references to job-level recovery and `cmd/recovery` belong to the original design.

## Next step

Read [Step 19](19_e2e_testing_observability_and_sqs_cutover.md) for the transition acceptance criteria, then [Step 20](20_cloud_run_dispatcher_migration.md) for the actual Cloud Run migration. The [original Lambda and recovery guide](history/18_floci_lambda_dispatcher_and_recovery.md) retains historical deployment commands and the initial recovery proposal.
