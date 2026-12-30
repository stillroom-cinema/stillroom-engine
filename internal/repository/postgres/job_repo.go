package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/stillroom-cinema/stillroom-engine/internal/types"
)

type JobRepository struct {
	db *sql.DB
}

func NewJobRepository(db *sql.DB) *JobRepository {
	return &JobRepository{
		db: db,
	}
}

type rowScanner interface {
	Scan(dest ...any) error
}

const jobSelectColumns = `
	id, video_id, source_generation, source_object_key,
	status, created_at, updated_at, result_manifest_key,
	result_thumbnail_key, started_at, finished_at, stage, manifest_key, total_chunks, last_dispatched_at
`

func scanTranscodingJob(s rowScanner) (*types.TranscodingJob, error) {
	var job types.TranscodingJob
	err := s.Scan(
		&job.ID,
		&job.VideoId,
		&job.SourceGeneration,
		&job.SourceObjectKey,
		&job.Status,
		&job.CreatedAt,
		&job.UpdatedAt,
		&job.ResultManifestKey,
		&job.ResultThumbnailKey,
		&job.StartedAt,
		&job.FinishedAt,
		&job.Stage,
		&job.ManifestKey,
		&job.TotalChunks,
		&job.LastDispatchedAt,
	)
	if err != nil {
		return nil, err
	}
	return &job, nil
}

func (jbr *JobRepository) CreateJob(ctx context.Context, input *types.CreateJobInput) (*types.TranscodingJob, bool, error) {
	tx, err := jbr.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer tx.Rollback()

	insertQuery := `
		INSERT INTO transcoding_jobs (video_id, source_generation, source_object_key)
		VALUES ($1, $2, $3)
		ON CONFLICT (video_id, source_generation) DO NOTHING
		RETURNING ` + jobSelectColumns

	job, err := scanTranscodingJob(
		tx.QueryRowContext(ctx, insertQuery, input.VideoId, input.SourceGeneration, input.SourceObjectKey),
	)

	created := err == nil

	switch {
	case created:
		// Create the initial PREPARE TASK in the same transcation
		_, _, err = createTask(ctx, tx, &types.CreateTaskInput{
			JobID:      job.ID,
			TaskType:   types.Prepare,
			ChunkIndex: nil,
		})
	case errors.Is(err, sql.ErrNoRows):
		// Retrive the existing job without resetting its tasks
		selectQuery := `SELECT` + jobSelectColumns + ` FROM transcoding_jobs WHERE video_id = $1 AND source_generation = $2`

		job, err = scanTranscodingJob(
			tx.QueryRowContext(ctx, selectQuery, input.VideoId, input.SourceGeneration),
		)
	}
	if err != nil {
		return nil, false, err
	}

	if err = tx.Commit(); err != nil {
		return nil, false, err
	}

	return job, created, nil
}

func (jbr *JobRepository) GetJob(ctx context.Context, jobId string) (*types.TranscodingJob, error) {
	query := ` SELECT ` + jobSelectColumns + ` FROM transcoding_jobs WHERE id=$1 `

	job, err := scanTranscodingJob(
		jbr.db.QueryRowContext(ctx, query, jobId),
	)
	if err != nil {
		return nil, err
	}
	return job, nil
}

func (jbr *JobRepository) ClaimNextJob(ctx context.Context, workerId string, executionToken string, leaseDuration time.Duration) (*types.TranscodingJob, error) {
	query := `
		WITH candidate AS (
			SELECT id
			FROM transcoding_jobs
			WHERE status IN ('PENDING','RETRY_PENDING')
			AND next_retry_at <= now()
			AND attempt_count < max_attempts
			ORDER BY next_retry_at, created_at, id
			FOR UPDATE SKIP LOCKED
			LIMIT 1
		)

		UPDATE transcoding_jobs AS j
		SET status = 'PROCESSING',
			attempt_count = j.attempt_count + 1,
			worker_id = $1,
			started_at = COALESCE(j.started_at, now()),
			updated_at = now(),
			execution_token = $2::uuid,
			lease_expires_at = now() + ($3 * interval '1 second'),
			heartbeat_at = now()
		FROM candidate
		WHERE j.id = candidate.id
		RETURNING j.id, j.video_id, j.source_generation, j.source_object_key,
			j.status, j.attempt_count, j.max_attempts, j.next_retry_at,
			j.created_at, j.updated_at, j.worker_id, j.result_manifest_key,
			j.result_thumbnail_key, j.started_at, j.finished_at, j.execution_token,
			j.lease_expires_at, j.heartbeat_at, j.last_error
	`

	job, err := scanTranscodingJob(
		jbr.db.QueryRowContext(ctx, query, workerId, executionToken, leaseDuration.Seconds()),
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	return job, nil
}

func (jbr *JobRepository) CompleteJob(ctx context.Context, input *types.CompleteJobInput) (*string, error) {
	if input == nil {
		return nil, errors.New("invalid input")
	}

	jobID, err := uuid.Parse(input.JobId)
	if err != nil || jobID == uuid.Nil {
		return nil, errors.New("invalid job ID")
	}

	taskID, err := uuid.Parse(input.TaskID)
	if err != nil || taskID == uuid.Nil {
		return nil, errors.New("invalid task ID")
	}

	executionToken, err := uuid.Parse(input.ExecutionToken)
	if err != nil || executionToken == uuid.Nil {
		return nil, errors.New("invalid execution token")
	}

	if input.DurationSeconds <= 0 {
		return nil, errors.New("invalid duration")
	}

	if strings.TrimSpace(input.ManifestKey) == "" || strings.TrimSpace(input.ThumbnailKey) == "" {
		return nil, errors.New("manifest and thumbnail keys are required")
	}

	tx, err := jbr.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	// Lock the parent before the task, as in the other stage transitions.
	const jobQuery = `
		SELECT video_id
		FROM transcoding_jobs
		WHERE id = $1 AND stage = 'FINALIZE' AND status = 'PROCESSING'
		FOR UPDATE`

	var videoID string
	err = tx.QueryRowContext(ctx, jobQuery, jobID.String()).Scan(&videoID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, types.ErrJobNotFound
	}
	if err != nil {
		return nil, err
	}

	const taskQuery = `
		SELECT id
		FROM transcoding_tasks
		WHERE id = $1 AND job_id = $2
		  AND task_type = 'FINALIZE' AND chunk_index IS NULL
		FOR UPDATE`

	var lockedTaskID string
	err = tx.QueryRowContext(ctx, taskQuery, taskID.String(), jobID.String()).Scan(&lockedTaskID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, types.ErrTaskOwnershipLost
	}
	if err != nil {
		return nil, err
	}

	err = completeTask(ctx, tx, &types.CompleteTaskInput{
		TaskID:         lockedTaskID,
		ExecutionToken: executionToken.String(),
		OutputKey:      input.ManifestKey,
	})
	if err != nil {
		return nil, err
	}

	const finishQuery = `
		UPDATE transcoding_jobs
		SET status = 'COMPLETED',
		    result_manifest_key = $2,
		    result_thumbnail_key = $3,
		    finished_at = statement_timestamp(),
		    updated_at = statement_timestamp()
		WHERE id = $1 AND stage = 'FINALIZE' AND status = 'PROCESSING'`
	result, err := tx.ExecContext(ctx, finishQuery, jobID.String(), input.ManifestKey, input.ThumbnailKey)
	if err != nil {
		return nil, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return nil, err
	}
	if affected != 1 {
		return nil, types.ErrJobNotFound
	}

	// Never replace a published stream with another upload's output.
	const publishQuery = `
		UPDATE videos
		SET status = 'published',
		    duration_seconds = $2,
		    thumbnail_url = $3,
		    stream_url = $4,
		    updated_at = statement_timestamp()
		WHERE id = $1 AND status <> 'published'
		RETURNING season_id`

	var seasonID *string
	err = tx.QueryRowContext(ctx, publishQuery, videoID, input.DurationSeconds,
		input.ThumbnailKey, input.ManifestKey).Scan(&seasonID)

	if errors.Is(err, sql.ErrNoRows) {
		return nil, types.ErrVideoAlreadyPublished
	}
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return seasonID, nil
}

func (jbr *JobRepository) FailAttempt(ctx context.Context, jobId string, retryable bool, retryDelay time.Duration, errMsg string, executionToken string) error {
	query := `
		UPDATE transcoding_jobs
		SET status = CASE
				WHEN $2::boolean AND attempt_count < max_attempts THEN 'RETRY_PENDING'
				ELSE 'FAILED'
			END,
			next_retry_at = CASE
				WHEN $2::boolean AND attempt_count < max_attempts THEN now() + ($3 * interval '1 second')
				ELSE next_retry_at
			END,
			finished_at = CASE
				WHEN $2::boolean AND attempt_count < max_attempts THEN NULL
				ELSE now()
			END,
			worker_id = NULL,
			updated_at = now(),
			last_error = $4,
			execution_token = NULL,
			lease_expires_at = NULL
		WHERE id = $1 AND status = 'PROCESSING' AND execution_token = $5 AND lease_expires_at > now()
	`

	res, err := jbr.db.ExecContext(ctx, query, jobId, retryable, retryDelay.Seconds(), errMsg, executionToken)
	if err != nil {
		return err
	}

	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return types.ErrJobNotFound
	}

	return nil
}

func (jbr *JobRepository) RenewLease(ctx context.Context, input *types.RenewJobInput) error {
	query := `
		UPDATE transcoding_jobs
		SET lease_expires_at = now() + ($3 * interval '1 second'),
			heartbeat_at = now(),
			updated_at = now()
		WHERE id = $1 AND status = 'PROCESSING' AND execution_token = $2::uuid and lease_expires_at > now()
	`

	res, err := jbr.db.ExecContext(ctx, query, input.JobId, input.ExecutionToken, input.LeaseDuration.Seconds())
	if err != nil {
		return err
	}
	rowsAffected, err := res.RowsAffected()

	if err != nil {
		return err
	}

	if rowsAffected == 0 {
		return types.ErrJobOwnershipLost
	}
	return nil
}

func (jbr *JobRepository) RecoverExpiredJobs(ctx context.Context, batchSize int, baseBackOff time.Duration) (int64, error) {
	if batchSize <= 0 {
		batchSize = 100
	}

	if baseBackOff <= 0 {
		baseBackOff = 30 * time.Second
	}

	query := `
		WITH candidate AS (
			SELECT id
			FROM transcoding_jobs
			WHERE status = 'PROCESSING'
			AND lease_expires_at <= now()
			ORDER by lease_expires_at
			FOR UPDATE SKIP LOCKED
			LIMIT $1
		)

		UPDATE transcoding_jobs AS j
		SET status = CASE
					 WHEN j.attempt_count < j.max_attempts
					 THEN 'RETRY_PENDING' ELSE 'FAILED'
				     END,
			worker_id = NULL,
			execution_token = NULL,
			lease_expires_at = NULL,
			next_retry_at = CASE WHEN j.attempt_count < j.max_attempts
							THEN now() + LEAST(($2 * POWER(2, GREATEST(j.attempt_count - 1, 0))),600) * interval '1 second'
							ELSE j.next_retry_at
							END,
			finished_at = CASE WHEN j.attempt_count < j.max_attempts
						  THEN NULL ELSE now()
						  END,
			updated_at = now(),
			last_error = COALESCE(j.last_error, 'worker lease expired')
		FROM candidate
		WHERE j.id = candidate.id
	`

	res, err := jbr.db.ExecContext(ctx, query, batchSize, baseBackOff.Seconds())
	if err != nil {
		return 0, err
	}
	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return rowsAffected, nil
}

/* Gets pending and retry pending jobs */
func (jbr *JobRepository) CountEligibleJobs(ctx context.Context) (int64, time.Duration, error) {
	query := `
 			SELECT COUNT(*),
    		COALESCE(GREATEST(EXTRACT(EPOCH FROM (now() - MIN(next_retry_at))), 0), 0)
			FROM transcoding_jobs
			WHERE status IN ('PENDING','RETRY_PENDING')
			AND next_retry_at <= now()
			AND attempt_count < max_attempts
	`
	var count int64
	var oldestAgeSeconds float64
	err := jbr.db.QueryRowContext(ctx, query).Scan(&count, &oldestAgeSeconds)

	if err != nil {
		return 0, 0, err
	}
	return count, time.Duration(oldestAgeSeconds * float64(time.Second)), nil
}

func (jbr *JobRepository) CompletePrepare(ctx context.Context, input *types.CompleteParentInput) error {
	if input == nil {
		return errors.New("input cannot be nil")
	}

	jobId, err := uuid.Parse(input.JobID)
	if err != nil || jobId == uuid.Nil {
		return errors.New("invalid job ID")
	}

	taskId, err := uuid.Parse(input.TaskID)
	if err != nil || taskId == uuid.Nil {
		return errors.New("invalid task ID")
	}

	if input.TotalChunks <= 0 || input.TotalChunks > 2147483647 {
		return errors.New("total chunks must be a positive PostgreSQL integer")
	}

	tx, err := jbr.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	jobQuery := `
		SELECT id
		FROM transcoding_jobs
		WHERE id = $1
			AND status IN ('PROCESSING', 'PENDING')
			AND stage = 'PREPARE'
		FOR UPDATE
	`

	var lockedJobID string
	err = tx.QueryRowContext(ctx, jobQuery, jobId.String()).Scan(&lockedJobID)

	if errors.Is(err, sql.ErrNoRows) {
		return types.ErrJobNotFound
	}
	if err != nil {
		return err
	}

	taskQuery := `
		SELECT id
		FROM transcoding_tasks
		WHERE id = $1
		AND job_id = $2
		AND task_type = 'PREPARE'
		FOR UPDATE
	`

	var lockedTaskId string
	err = tx.QueryRowContext(
		ctx, taskQuery, taskId.String(), lockedJobID,
	).Scan(&lockedTaskId)

	if errors.Is(err, sql.ErrNoRows) {
		return types.ErrTaskOwnershipLost
	}
	if err != nil {
		return err
	}

	// Complete Prepare task
	err = completeTask(ctx, tx, &types.CompleteTaskInput{
		TaskID:         lockedTaskId,
		ExecutionToken: input.ExecutionToken,
		OutputKey:      input.ManifestKey,
	})
	if err != nil {
		return err
	}

	// Create Transcode task per chunk
	for i := range input.TotalChunks {
		_, created, err := createTask(ctx, tx, &types.CreateTaskInput{
			JobID:      lockedJobID,
			TaskType:   types.Transcode,
			ChunkIndex: &i,
		})
		if err != nil {
			return err
		}
		if !created {
			return errors.New("unexpected existing TRANSCODE task during PREPARE")
		}
	}

	// Advance the job to TRANSCODE stage
	advanceQuery := `
		UPDATE transcoding_jobs
		SET stage = 'TRANSCODE',
			status = 'PROCESSING',
			manifest_key = $2,
			total_chunks = $3,
			last_dispatched_at = NULL,
			started_at = COALESCE(started_at, now()),
			updated_at = clock_timestamp()
		WHERE id = $1
	`

	result, err := tx.ExecContext(ctx, advanceQuery, lockedJobID, input.ManifestKey, input.TotalChunks)
	if err != nil {
		return err
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return errors.New("failed to advance job stage to TRANSCODE")
	}

	return tx.Commit()
}

func (jbr *JobRepository) CompleteTranscode(ctx context.Context, input *types.CompleteTranscodeInput) error {
	if input == nil {
		return errors.New("input cannot be nil")
	}

	jobID, err := uuid.Parse(input.JobID)
	if err != nil || jobID == uuid.Nil {
		return errors.New("invalid job ID")
	}

	taskID, err := uuid.Parse(input.TaskID)
	if err != nil || taskID == uuid.Nil {
		return errors.New("invalid task ID")
	}

	tx, err := jbr.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	jobQuery := `
		SELECT id, total_chunks
		FROM transcoding_jobs
		WHERE id = $1
			AND stage = 'TRANSCODE'
			AND status = 'PROCESSING'
			AND total_chunks > 0
		FOR UPDATE
	`

	var lockedJobID string
	var totalChunks int
	err = tx.QueryRowContext(ctx, jobQuery, jobID.String()).Scan(&lockedJobID, &totalChunks)
	if errors.Is(err, sql.ErrNoRows) {
		return types.ErrJobNotFound
	}
	if err != nil {
		return err
	}

	taskQuery := `
		SELECT id
		FROM transcoding_tasks
		WHERE id = $1
			AND job_id = $2
			AND task_type = 'TRANSCODE'
			AND chunk_index >= 0 AND chunk_index < $3
		FOR UPDATE
	`

	var lockedTaskID string
	err = tx.QueryRowContext(ctx, taskQuery, taskID.String(), lockedJobID, totalChunks).Scan(&lockedTaskID)
	if errors.Is(err, sql.ErrNoRows) {
		return types.ErrTaskOwnershipLost
	}
	if err != nil {
		return err
	}

	// Complete the TRANSCODE task
	err = completeTask(ctx, tx, &types.CompleteTaskInput{
		TaskID:         lockedTaskID,
		ExecutionToken: input.ExecutionToken,
		OutputKey:      input.OutputKey,
	})
	if err != nil {
		return err
	}

	// The parent lock serializes completions. This separate query sees earlier commits.
	const progressQuery = `
		SELECT COUNT(*),
		       COUNT(*) FILTER (WHERE chunk_index >= 0 AND chunk_index < $2),
		       COUNT(*) FILTER (WHERE status = 'COMPLETED'),
		       COUNT(*) FILTER (WHERE status = 'COMPLETED' AND output_key ~ '[^[:space:]]')
		FROM transcoding_tasks
		WHERE job_id = $1 AND task_type = 'TRANSCODE'
	`
	var total, inRange, completed, withOutput int
	err = tx.QueryRowContext(ctx, progressQuery, lockedJobID, totalChunks).
		Scan(&total, &inRange, &completed, &withOutput)
	if err != nil {
		return err
	}
	if total != totalChunks || inRange != totalChunks {
		return errors.New("transcode tasks do not match the expected chunk indices")
	}
	if completed != withOutput {
		return errors.New("completed transcode task has no output key")
	}
	if completed < totalChunks {
		return tx.Commit()
	}

	// Only the last chunk creates the FINALIZE task and advances the parent.
	_, created, err := createTask(ctx, tx, &types.CreateTaskInput{
		JobID:    lockedJobID,
		TaskType: types.Finalize,
	})
	if err != nil {
		return err
	}
	if !created {
		return errors.New("unexpected existing FINALIZE task during TRANSCODE")
	}

	const advanceQuery = `
		UPDATE transcoding_jobs
		SET stage = 'FINALIZE',
		    last_dispatched_at = NULL,
		    updated_at = clock_timestamp()
		WHERE id = $1 AND stage = 'TRANSCODE' AND status = 'PROCESSING'
	`
	result, err := tx.ExecContext(ctx, advanceQuery, lockedJobID)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return errors.New("failed to advance job stage to FINALIZE")
	}
	return tx.Commit()
}

// MarkJobDispatched records an immediate wake dispatch if no dispatch has been stamped for the current stage yet.
func (jbr *JobRepository) MarkJobDispatched(ctx context.Context, jobID string, stage types.JobStage) error {
	parsedID, err := uuid.Parse(jobID)
	if err != nil || parsedID == uuid.Nil {
		return errors.New("invalid job ID")
	}

	const query = `
		UPDATE transcoding_jobs
		SET last_dispatched_at = now(), updated_at = now()
		WHERE id = $1
		  AND stage = $2
		  AND status IN ('PENDING', 'PROCESSING')
		  AND last_dispatched_at IS NULL`
	_, err = jbr.db.ExecContext(ctx, query, parsedID.String(), stage)
	return err
}

func (jbr *JobRepository) GetJobs(ctx context.Context) ([]*types.TranscodingJob, error) {
	query := `SELECT ` + jobSelectColumns + ` FROM transcoding_jobs ORDER BY created_at DESC`

	var jobs = make([]*types.TranscodingJob, 0)
	rows, err := jbr.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		job, err := scanTranscodingJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}
	return jobs, nil
}

func (jbr *JobRepository) GetJobWithTasks(ctx context.Context, jobId string) (*types.JobWithTasks, error) {
	query := `
		WITH task_payloads AS (
			SELECT
				t.id,
				t.job_id,
				t.task_type,
				t.chunk_index,
				t.created_at,
				json_build_object(
					'id', t.id,
					'job_id', t.job_id,
					'task_type', t.task_type,
					'chunk_index', t.chunk_index,
					'status', t.status,
					'execution_token', t.execution_token,
					'attempt_count', t.attempt_count,
					'max_attempts', t.max_attempts,
					'worker_id', t.worker_id,
					'next_retry_at', t.next_retry_at AT TIME ZONE 'UTC',
					'last_error', t.last_error,
					'lease_expires_at', t.lease_expires_at AT TIME ZONE 'UTC',
					'heartbeat_at', t.heartbeat_at AT TIME ZONE 'UTC',
					'output_key', t.output_key,
					'created_at', t.created_at AT TIME ZONE 'UTC',
					'updated_at', t.updated_at AT TIME ZONE 'UTC',
					'started_at', t.started_at AT TIME ZONE 'UTC',
					'finished_at', t.finished_at AT TIME ZONE 'UTC'
				) AS payload
			FROM transcoding_tasks t
			WHERE t.job_id = $1
		)
		SELECT
			j.id, j.video_id, j.source_generation, j.source_object_key,
			j.status, j.created_at, j.updated_at, j.result_manifest_key,
			j.result_thumbnail_key, j.started_at, j.finished_at, j.stage,
			j.manifest_key, j.total_chunks, j.last_dispatched_at,
			COALESCE(
				JSON_AGG(t.payload ORDER BY t.chunk_index ASC NULLS LAST, t.created_at ASC)
					FILTER (WHERE t.id IS NOT NULL AND t.task_type = 'PREPARE'),
				'[]'::json
			) AS prepare_tasks,
			COALESCE(
				JSON_AGG(t.payload ORDER BY t.chunk_index ASC NULLS LAST, t.created_at ASC)
					FILTER (WHERE t.id IS NOT NULL AND t.task_type = 'TRANSCODE'),
				'[]'::json
			) AS transcode_tasks,
			COALESCE(
				JSON_AGG(t.payload ORDER BY t.chunk_index ASC NULLS LAST, t.created_at ASC)
					FILTER (WHERE t.id IS NOT NULL AND t.task_type = 'FINALIZE'),
				'[]'::json
			) AS finalize_tasks
		FROM transcoding_jobs j
		LEFT JOIN task_payloads t ON t.job_id = j.id
		WHERE j.id = $1
		GROUP BY j.id
	`

	var res types.JobWithTasks
	var prepareJSON, transcodeJSON, finalizeJSON []byte

	err := jbr.db.QueryRowContext(ctx, query, jobId).Scan(
		&res.ID,
		&res.VideoId,
		&res.SourceGeneration,
		&res.SourceObjectKey,
		&res.Status,
		&res.CreatedAt,
		&res.UpdatedAt,
		&res.ResultManifestKey,
		&res.ResultThumbnailKey,
		&res.StartedAt,
		&res.FinishedAt,
		&res.Stage,
		&res.ManifestKey,
		&res.TotalChunks,
		&res.LastDispatchedAt,
		&prepareJSON,
		&transcodeJSON,
		&finalizeJSON,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, types.ErrJobNotFound
		}
		return nil, err
	}

	res.Tasks = types.GroupedJobTasks{
		Prepare:   make([]*types.TranscodingTask, 0),
		Transcode: make([]*types.TranscodingTask, 0),
		Finalize:  make([]*types.TranscodingTask, 0),
	}
	if len(prepareJSON) > 0 {
		if err := json.Unmarshal(prepareJSON, &res.Tasks.Prepare); err != nil {
			return nil, err
		}
	}
	if len(transcodeJSON) > 0 {
		if err := json.Unmarshal(transcodeJSON, &res.Tasks.Transcode); err != nil {
			return nil, err
		}
	}
	if len(finalizeJSON) > 0 {
		if err := json.Unmarshal(finalizeJSON, &res.Tasks.Finalize); err != nil {
			return nil, err
		}
	}

	return &res, nil
}
