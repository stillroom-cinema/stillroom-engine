package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/stillroom-cinema/stillroom-engine/internal/types"
)

type TaskRepository struct {
	db *sql.DB
}

func NewTaskRepository(db *sql.DB) *TaskRepository {
	return &TaskRepository{
		db: db,
	}
}

const taskSelectColumns = `
	id, job_id, task_type, chunk_index, status, execution_token, attempt_count, max_attempts, worker_id, next_retry_at, last_error,
	lease_expires_at, heartbeat_at, output_key, created_at, updated_at, started_at, finished_at
`

func scanTranscodingTask(s rowScanner) (*types.TranscodingTask, error) {
	var task types.TranscodingTask
	err := s.Scan(
		&task.ID,
		&task.JobID,
		&task.TaskType,
		&task.ChunkIndex,
		&task.Status,
		&task.ExecutionToken,
		&task.AttemptCount,
		&task.MaxAttempts,
		&task.WorkerId,
		&task.NextRetryAt,
		&task.LastError,
		&task.LeaseExpiresAt,
		&task.HeartBeatAt,
		&task.OutputKey,
		&task.CreatedAt,
		&task.UpdatedAt,
		&task.StartedAt,
		&task.FinishedAt,
	)
	if err != nil {
		return nil, err
	}
	return &task, nil
}

type rowQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func createTask(
	ctx context.Context,
	q rowQuerier,
	input *types.CreateTaskInput,
) (*types.TranscodingTask, bool, error) {
	insertQuery := `
		INSERT INTO transcoding_tasks (job_id, task_type, chunk_index)
		VALUES ($1, $2, $3)
		ON CONFLICT (job_id, task_type, chunk_index) DO NOTHING
		RETURNING ` + taskSelectColumns

	task, err := scanTranscodingTask(
		q.QueryRowContext(ctx, insertQuery, input.JobID, input.TaskType, input.ChunkIndex),
	)

	if err == nil {
		return task, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}

	selectQuery := `SELECT` + taskSelectColumns + `
		FROM transcoding_tasks
		WHERE job_id = $1 AND task_type = $2 AND chunk_index IS NOT DISTINCT FROM $3
	`

	task, err = scanTranscodingTask(
		q.QueryRowContext(ctx, selectQuery, input.JobID, input.TaskType, input.ChunkIndex),
	)
	if err != nil {
		return nil, false, err
	}
	return task, false, nil
}

func (tr *TaskRepository) CreateTask(ctx context.Context, input *types.CreateTaskInput) (*types.TranscodingTask, bool, error) {
	return createTask(ctx, tr.db, input)
}

func (tr *TaskRepository) GetTask(ctx context.Context, taskId string) (*types.TranscodingTask, error) {
	query := `SELECT ` + taskSelectColumns + ` FROM transcoding_tasks WHERE id=$1`

	task, err := scanTranscodingTask(
		tr.db.QueryRowContext(ctx, query, taskId),
	)
	if err != nil {
		return nil, err
	}
	return task, nil
}

func (tr *TaskRepository) ListTasksByJob(ctx context.Context, jobId string) ([]*types.TranscodingTask, error) {
	query := `SELECT` + taskSelectColumns + ` FROM transcoding_tasks WHERE job_id=$1 ORDER BY task_type, chunk_index`

	rows, err := tr.db.QueryContext(ctx, query, jobId)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	tasks := make([]*types.TranscodingTask, 0)
	for rows.Next() {
		task, err := scanTranscodingTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, task)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	return tasks, nil
}

const eligibleTaskConditions = `
	j.stage = t.task_type
	AND j.status IN ('PENDING', 'PROCESSING')
	AND t.status IN ('PENDING', 'RETRY_PENDING')
	AND t.next_retry_at <= now()
	AND t.attempt_count < t.max_attempts`

// ClaimEligibleTaskGroups atomically reserves ready job/stage groups that have no active PROCESSING
// task and are outside the dispatch cooldown, preventing overlapping Cloud Run executions.
func (tr *TaskRepository) ClaimEligibleTaskGroups(
	ctx context.Context,
	limit int,
	dispatchCooldown time.Duration,
) ([]types.EligibleTaskGroup, error) {
	if limit <= 0 {
		limit = 2
	}
	if dispatchCooldown < 0 {
		dispatchCooldown = 0
	}
	cooldownUS := dispatchCooldown.Microseconds()

	const query = `
		WITH candidates AS (
			SELECT j.id, j.stage, COUNT(*)::int AS task_count, MIN(t.next_retry_at) AS earliest_due
			FROM transcoding_jobs AS j
			JOIN transcoding_tasks AS t ON t.job_id = j.id
			WHERE ` + eligibleTaskConditions + `
			  AND (j.last_dispatched_at IS NULL OR j.last_dispatched_at <= now() - $2::bigint * interval '1 microsecond')
			  AND NOT EXISTS (
			      SELECT 1
			      FROM transcoding_tasks AS p
			      WHERE p.job_id = j.id
			        AND p.task_type = j.stage
			        AND p.status = 'PROCESSING'
			  )
			GROUP BY j.id, j.stage
			ORDER BY earliest_due, j.id, j.stage
			LIMIT $1
		),
		claimed AS (
			UPDATE transcoding_jobs AS j
			SET last_dispatched_at = now(),
			    updated_at = now()
			FROM candidates AS c
			WHERE j.id = c.id
			  AND j.stage = c.stage
			  AND j.status IN ('PENDING', 'PROCESSING')
			  AND (j.last_dispatched_at IS NULL OR j.last_dispatched_at <= now() - $2::bigint * interval '1 microsecond')
			  AND NOT EXISTS (
			      SELECT 1
			      FROM transcoding_tasks AS p
			      WHERE p.job_id = j.id
			        AND p.task_type = j.stage
			        AND p.status = 'PROCESSING'
			  )
			RETURNING j.id, j.stage, c.task_count, c.earliest_due
		)
		SELECT id, stage, task_count
		FROM claimed
		ORDER BY earliest_due, id, stage`

	rows, err := tr.db.QueryContext(ctx, query, limit, cooldownUS)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	groups := make([]types.EligibleTaskGroup, 0)
	for rows.Next() {
		var group types.EligibleTaskGroup
		if err := rows.Scan(&group.JobID, &group.Stage, &group.TaskCount); err != nil {
			return nil, err
		}
		groups = append(groups, group)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return groups, nil
}

// ClearJobDispatch resets last_dispatched_at if a Cloud Run launch fails so the next tick can retry.
func (tr *TaskRepository) ClearJobDispatch(ctx context.Context, jobID string, stage types.JobStage) error {
	const query = `
		UPDATE transcoding_jobs
		SET last_dispatched_at = NULL, updated_at = now()
		WHERE id = $1 AND stage = $2`
	_, err := tr.db.ExecContext(ctx, query, jobID, stage)
	return err
}

func (tr *TaskRepository) ClaimNextTask(ctx context.Context, input *types.ClaimTaskInput) (*types.TranscodingTask, error) {
	if input == nil {
		return nil, errors.New("claim input is required")
	}
	jobID, err := uuid.Parse(input.JobID)
	if err != nil || jobID == uuid.Nil {
		return nil, errors.New("invalid job ID")
	}

	token, err := uuid.Parse(input.ExecutionToken)
	if err != nil || token == uuid.Nil {
		return nil, errors.New("invalid execution token")
	}

	workerID := strings.TrimSpace(input.WorkerID)
	if workerID == "" {
		return nil, errors.New("worker ID is required")
	}

	switch input.TaskType {
	case types.Prepare, types.Transcode, types.Finalize:
	default:
		return nil, fmt.Errorf("invalid task type: %s", input.TaskType)
	}

	leaseUS := input.LeaseDuration.Microseconds()
	if leaseUS <= 0 {
		return nil, errors.New("lease must be at least one microsecond")
	}

	query := `
		WITH candidate AS (
			SELECT t.id AS candidate_id
			FROM transcoding_tasks AS t
			JOIN transcoding_jobs AS j ON j.id = t.job_id
			WHERE t.job_id = $1
			  AND t.task_type = $2
			  AND ` + eligibleTaskConditions + `
			ORDER BY t.next_retry_at, t.created_at, t.id
			LIMIT 1
			FOR SHARE OF j SKIP LOCKED
			FOR UPDATE OF t SKIP LOCKED
		)

		UPDATE transcoding_tasks AS t
		SET status = 'PROCESSING',
		    attempt_count = t.attempt_count + 1,
			worker_id = $3,
			execution_token = $4,
			started_at = COALESCE(t.started_at, now()),
			updated_at = now(),
			heartbeat_at = now(),
			lease_expires_at = now() + $5::bigint * interval '1 microsecond'
		FROM candidate
		WHERE t.id = candidate.candidate_id
		RETURNING ` + taskSelectColumns

	task, err := scanTranscodingTask(
		tr.db.QueryRowContext(ctx, query, jobID.String(), input.TaskType, workerID, token.String(), leaseUS),
	)

	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return task, nil
}

func (tr *TaskRepository) RenewTaskLease(ctx context.Context, input *types.RenewTaskInput) error {
	if input == nil {
		return errors.New("renew input is required")
	}
	taskID, err := uuid.Parse(input.TaskID)
	if err != nil || taskID == uuid.Nil {
		return errors.New("invalid task ID")
	}

	token, err := uuid.Parse(input.ExecutionToken)
	if err != nil || token == uuid.Nil {
		return errors.New("invalid execution token")
	}

	leaseUS := input.LeaseDuration.Microseconds()
	if leaseUS <= 0 {
		return errors.New("lease must be at least one microsecond")
	}

	query := `
		WITH locked_task AS MATERIALIZED (
			SELECT id, lease_expires_at
			FROM transcoding_tasks
			WHERE id = $2
			AND execution_token = $3
			AND status = 'PROCESSING'
			FOR UPDATE
		),
		timed_task AS MATERIALIZED (
			SELECT id, lease_expires_at, clock_timestamp() AS checked_at
			FROM locked_task
		)
		UPDATE transcoding_tasks AS t
		SET lease_expires_at = tt.checked_at + $1::bigint * interval '1 microsecond',
			heartbeat_at = tt.checked_at,
			updated_at = tt.checked_at
		FROM timed_task AS tt
		WHERE t.id = tt.id
		AND tt.lease_expires_at > tt.checked_at
	`

	result, err := tr.db.ExecContext(ctx, query, leaseUS, taskID.String(), token.String())
	if err != nil {
		return err
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return types.ErrTaskOwnershipLost
	}
	return nil
}

type rowExecer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func completeTask(
	ctx context.Context,
	q rowExecer,
	input *types.CompleteTaskInput,
) error {
	if input == nil {
		return errors.New("complete input is required")
	}

	taskID, err := uuid.Parse(input.TaskID)
	if err != nil || taskID == uuid.Nil {
		return errors.New("invalid task ID")
	}

	token, err := uuid.Parse(input.ExecutionToken)
	if err != nil || token == uuid.Nil {
		return errors.New("invalid execution token")
	}

	if strings.TrimSpace(input.OutputKey) == "" {
		return errors.New("output key is required")
	}

	query := `
		WITH locked_task AS MATERIALIZED (
			SELECT id,lease_expires_at
			FROM transcoding_tasks
			WHERE id = $1
			AND execution_token = $2
			AND status = 'PROCESSING'
			FOR UPDATE
		),
		timed_task AS MATERIALIZED (
			SELECT id, lease_expires_at, clock_timestamp() AS current_time
			FROM locked_task
		)
		UPDATE transcoding_tasks AS t
		SET status = 'COMPLETED',
			output_key = $3,
			finished_at = tt.current_time,
			updated_at = tt.current_time,
			worker_id = NULL,
			execution_token = NULL,
			lease_expires_at = NULL,
			heartbeat_at = NULL,
			last_error = NULL
		FROM timed_task AS tt
		WHERE t.id = tt.id
		AND tt.lease_expires_at > tt.current_time
	`

	result, err := q.ExecContext(ctx, query, taskID.String(), token.String(), input.OutputKey)
	if err != nil {
		return err
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return types.ErrTaskOwnershipLost
	}
	return nil
}

func (tr *TaskRepository) CompleteTask(ctx context.Context, input *types.CompleteTaskInput) error {
	return completeTask(ctx, tr.db, input)
}

func (tr *TaskRepository) FailTaskAttempt(ctx context.Context, input *types.FailTaskAttemptInput) error {
	if input == nil {
		return errors.New("fail input is required")
	}

	taskID, err := uuid.Parse(input.TaskID)
	if err != nil || taskID == uuid.Nil {
		return errors.New("invalid task ID")
	}

	token, err := uuid.Parse(input.ExecutionToken)
	if err != nil || token == uuid.Nil {
		return errors.New("invalid execution token")
	}

	if strings.TrimSpace(input.ErrorMessage) == "" {
		return errors.New("error message is required")
	}

	if input.RetryDelay < 0 {
		return errors.New("retry delay cannot be negative")
	}
	retryDelayUS := input.RetryDelay.Microseconds()

	tx, err := tr.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// Match the lock order used by the stage transitions: parent, then task.
	const parentQuery = `
		SELECT j.id
		FROM transcoding_jobs j
		JOIN transcoding_tasks t ON t.job_id = j.id AND t.task_type = j.stage
		WHERE t.id = $1 AND j.status IN ('PENDING', 'PROCESSING')
		FOR UPDATE OF j`

	var jobID string
	err = tx.QueryRowContext(ctx, parentQuery, taskID.String()).Scan(&jobID)
	if errors.Is(err, sql.ErrNoRows) {
		return types.ErrTaskOwnershipLost
	}
	if err != nil {
		return err
	}

	const failQuery = `
		WITH locked_task AS MATERIALIZED (
			SELECT id, lease_expires_at, attempt_count, max_attempts
			FROM transcoding_tasks
			WHERE id = $1 AND job_id = $2 AND execution_token = $3 AND status = 'PROCESSING'
			FOR UPDATE
		), decision AS MATERIALIZED (
			SELECT id, lease_expires_at, clock_timestamp() AS checked_at,
			       $4::boolean AND attempt_count < max_attempts AS retry
			FROM locked_task
		)
		UPDATE transcoding_tasks t
		SET status = CASE WHEN d.retry THEN 'RETRY_PENDING' ELSE 'FAILED' END,
		    next_retry_at = CASE WHEN d.retry THEN d.checked_at + $5::bigint * interval '1 microsecond'
		                         ELSE t.next_retry_at END,
		    finished_at = CASE WHEN d.retry THEN NULL ELSE d.checked_at END,
		    updated_at = d.checked_at, last_error = $6,
		    worker_id = NULL, execution_token = NULL, lease_expires_at = NULL, heartbeat_at = NULL
		FROM decision d
		WHERE t.id = d.id AND d.lease_expires_at > d.checked_at
		RETURNING t.status`

	var status types.JobStatus
	err = tx.QueryRowContext(ctx, failQuery, taskID.String(), jobID, token.String(),
		input.Retryable, retryDelayUS, input.ErrorMessage).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return types.ErrTaskOwnershipLost
	}
	if err != nil {
		return err
	}
	if status == types.JobFailed {
		if err := failParentJob(ctx, tx, jobID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (tr *TaskRepository) RecoverExpiredTasks(ctx context.Context, batchSize int, baseBackOff time.Duration) (int64, error) {
	if batchSize <= 0 {
		batchSize = 100
	}
	if baseBackOff <= 0 {
		baseBackOff = 30 * time.Second
	}

	// Discovery takes no row locks. Recheck expiry under the parent lock below.
	const discoverQuery = `
		SELECT t.job_id, t.id
		FROM transcoding_tasks t
		JOIN transcoding_jobs j ON j.id = t.job_id AND j.stage = t.task_type
		WHERE j.status IN ('PENDING', 'PROCESSING')
		  AND t.status = 'PROCESSING' AND t.lease_expires_at <= now()
		ORDER BY t.lease_expires_at, t.id
		LIMIT $1`
	rows, err := tr.db.QueryContext(ctx, discoverQuery, batchSize)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	var jobs []string
	byJob := make(map[string][]string)
	for rows.Next() {
		var jobID, taskID string
		if err := rows.Scan(&jobID, &taskID); err != nil {
			return 0, err
		}
		if _, seen := byJob[jobID]; !seen {
			jobs = append(jobs, jobID)
		}
		byJob[jobID] = append(byJob[jobID], taskID)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}

	var recovered int64
	for _, jobID := range jobs {
		n, err := tr.recoverExpiredTasksForJob(ctx, jobID, byJob[jobID], baseBackOff)
		if err != nil {
			return recovered, err
		}
		recovered += n
	}
	return recovered, nil
}

func (tr *TaskRepository) recoverExpiredTasksForJob(ctx context.Context, jobID string, taskIDs []string, baseBackOff time.Duration) (int64, error) {
	tx, err := tr.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	const lockQuery = `
		SELECT stage FROM transcoding_jobs
		WHERE id = $1 AND status IN ('PENDING', 'PROCESSING')
		FOR UPDATE SKIP LOCKED`
	var stage string
	err = tx.QueryRowContext(ctx, lockQuery, jobID).Scan(&stage)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}

	const recoverQuery = `
		WITH expired AS MATERIALIZED (
			SELECT id, attempt_count, max_attempts
			FROM transcoding_tasks
			WHERE job_id = $1 AND task_type = $2 AND id = ANY($3::text[]::uuid[])
			  AND status = 'PROCESSING' AND lease_expires_at <= now()
			ORDER BY lease_expires_at, id
			FOR UPDATE SKIP LOCKED
		), recovered AS (
			UPDATE transcoding_tasks t
			SET status = CASE WHEN e.attempt_count < e.max_attempts THEN 'RETRY_PENDING' ELSE 'FAILED' END,
			    next_retry_at = CASE WHEN e.attempt_count < e.max_attempts THEN
			        statement_timestamp() + LEAST(600, $4::double precision *
			            power(2, LEAST(40, GREATEST(e.attempt_count - 1, 0)))) * interval '1 second'
			        ELSE t.next_retry_at END,
			    finished_at = CASE WHEN e.attempt_count < e.max_attempts THEN NULL ELSE statement_timestamp() END,
			    updated_at = statement_timestamp(), last_error = 'Worker lease expired',
			    worker_id = NULL, execution_token = NULL, lease_expires_at = NULL, heartbeat_at = NULL
			FROM expired e
			WHERE t.id = e.id
			RETURNING t.status
		)
		SELECT count(*), count(*) FILTER (WHERE status = 'FAILED') FROM recovered`
	var recovered, failed int64
	err = tx.QueryRowContext(ctx, recoverQuery, jobID, stage, taskIDs, baseBackOff.Seconds()).Scan(&recovered, &failed)
	if err != nil {
		return 0, err
	}
	if failed > 0 {
		if err := failParentJob(ctx, tx, jobID); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return recovered, nil
}

// failParentJob requires the caller to hold the parent row lock.
func failParentJob(ctx context.Context, tx *sql.Tx, jobID string) error {
	const failJobQuery = `
		UPDATE transcoding_jobs
		SET status = 'FAILED', finished_at = statement_timestamp(), updated_at = statement_timestamp()
		WHERE id = $1 AND status IN ('PENDING', 'PROCESSING')`
	result, err := tx.ExecContext(ctx, failJobQuery, jobID)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return types.ErrJobNotFound
	}

	// Preserve completed outputs and the failed task's original error.
	const stopQuery = `
		UPDATE transcoding_tasks
		SET status = 'FAILED', last_error = 'Stopped because another task failed',
		    worker_id = NULL, execution_token = NULL, lease_expires_at = NULL, heartbeat_at = NULL,
		    finished_at = statement_timestamp(), updated_at = statement_timestamp()
		WHERE job_id = $1 AND status IN ('PENDING', 'PROCESSING', 'RETRY_PENDING')`
	_, err = tx.ExecContext(ctx, stopQuery, jobID)
	return err
}
