package postgres

import (
	"context"
	"database/sql"
	"errors"
	"time"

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
	status, attempt_count, max_attempts, next_retry_at,
	created_at, updated_at, worker_id, result_manifest_key,
	result_thumbnail_key, started_at, finished_at, execution_token,
	lease_expires_at, heartbeat_at, last_error
`

func scanTranscodingJob(s rowScanner) (*types.TranscodingJob, error) {
	var job types.TranscodingJob
	err := s.Scan(
		&job.ID,
		&job.VideoId,
		&job.SourceGeneration,
		&job.SourceObjectKey,
		&job.Status,
		&job.AttemptCount,
		&job.MaxAttempts,
		&job.NextRetryAt,
		&job.CreatedAt,
		&job.UpdatedAt,
		&job.WorkerId,
		&job.ResultManifestKey,
		&job.ResultThumbnailKey,
		&job.StartedAt,
		&job.FinishedAt,
		&job.ExecutionToken,
		&job.LeaseExpiresAt,
		&job.HeartBeatAt,
		&job.LastError,
	)
	if err != nil {
		return nil, err
	}
	return &job, nil
}

func (jbr *JobRepository) CreateJob(ctx context.Context, input *types.CreateJobInput) (*types.TranscodingJob, bool, error) {
	maxAttempts := input.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 3
	}

	insertQuery := `
		INSERT INTO transcoding_jobs (video_id, source_generation, source_object_key, max_attempts)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (video_id, source_generation) DO NOTHING
		RETURNING ` + jobSelectColumns

	job, err := scanTranscodingJob(
		jbr.db.QueryRowContext(ctx, insertQuery, input.VideoId, input.SourceGeneration, input.SourceObjectKey, maxAttempts),
	)
	if err == nil {
		return job, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}

	selectQuery := `
		SELECT ` + jobSelectColumns + `
		FROM transcoding_jobs
		WHERE video_id = $1 AND source_generation = $2
	`
	job, err = scanTranscodingJob(
		jbr.db.QueryRowContext(ctx, selectQuery, input.VideoId, input.SourceGeneration),
	)
	if err != nil {
		return nil, false, err
	}
	return job, false, nil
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
	// Start trasaction
	tx, err := jbr.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	jobQuery := `
		UPDATE transcoding_jobs
		SET status = 'COMPLETED',
			result_manifest_key = $2,
		 	result_thumbnail_key = $3,
		  	finished_at = now(),
		   	updated_at = now(),
		    worker_id = NULL,
			last_error = NULL,
			execution_token = NULL,
			lease_expires_at = NULL
	    WHERE id = $1 AND status = 'PROCESSING' AND execution_token = $4::uuid AND lease_expires_at > now()
	    RETURNING video_id`

	var videoId string
	err = tx.QueryRowContext(ctx, jobQuery, input.JobId, input.ManifestKey, input.ThumbnailKey, input.ExecutionToken).Scan(&videoId)
	if err != nil {
		return nil, err
	}

	videoQuery := `
		UPDATE videos
		SET status='published', duration_seconds=$2, thumbnail_url=$3, stream_url=$4
		WHERE id=$1
		RETURNING season_id
	`

	var seasonId *string
	err = tx.QueryRowContext(ctx, videoQuery, videoId, input.DurationSeconds, input.ThumbnailKey, input.ManifestKey).Scan(&seasonId)

	if err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	return seasonId, nil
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
