package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/stillroom-cinema/stillroom-engine/internal/cache/redis"
	"github.com/stillroom-cinema/stillroom-engine/internal/config"
	"github.com/stillroom-cinema/stillroom-engine/internal/db"
	"github.com/stillroom-cinema/stillroom-engine/internal/logger"
	"github.com/stillroom-cinema/stillroom-engine/internal/repository/postgres"
	"github.com/stillroom-cinema/stillroom-engine/internal/storage"
	"github.com/stillroom-cinema/stillroom-engine/internal/storage/gcs"
	"github.com/stillroom-cinema/stillroom-engine/internal/storage/s3"
	"github.com/stillroom-cinema/stillroom-engine/internal/types"
)

func calculateRetryDelay(attemptCount int) time.Duration {
	const (
		baseDelay = 30 * time.Second
		maxDelay  = 10 * time.Minute
	)
	if attemptCount < 1 {
		attemptCount = 1
	}
	shift := min(int(attemptCount-1), 10)
	delay := min(baseDelay<<shift, maxDelay)
	jitter := time.Duration(rand.IntN(25)) * time.Second
	return delay + jitter
}

func isRetryableError(err error) bool {
	return errors.Is(err, types.ErrTransientMedia) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, context.Canceled)
}

func run(ctx context.Context,
	jobRepo *postgres.JobRepository,
	taskRepo *postgres.TaskRepository,
	logger *slog.Logger,
	jobId string,
	taskType types.JobStage,
	handlers stageHandlers,
) error {
	hostname, _ := os.Hostname()
	workerId := fmt.Sprintf("%s-%d", hostname, os.Getpid())

	executionToken := uuid.NewString()
	task, err := taskRepo.ClaimNextTask(ctx, &types.ClaimTaskInput{
		JobID:          jobId,
		TaskType:       taskType,
		WorkerID:       workerId,
		ExecutionToken: executionToken,
		LeaseDuration:  60 * time.Second,
	})

	if err != nil {
		return fmt.Errorf("failed to get task: %w", err)
	}

	if task == nil {
		logger.Info("No tasks to process")
		return nil
	}

	taskCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	ticker := time.NewTicker(15 * time.Second)

	// Heartbeat
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if err := taskRepo.RenewTaskLease(taskCtx, &types.RenewTaskInput{
					TaskID:         task.ID,
					ExecutionToken: executionToken,
					LeaseDuration:  60 * time.Second,
				}); err != nil {
					if errors.Is(err, types.ErrTaskOwnershipLost) {
						logger.Error("task ownership lost", "taskId", task.ID, "error", err)
						cancel(types.ErrTaskOwnershipLost)
						return
					}
					logger.Warn("failed to renew task lease", "taskid", task.ID, "error", err)
				}
			case <-taskCtx.Done():
				return
			}
		}
	}()

	logger.Info("started processing", "task", task)

	job, err := jobRepo.GetJob(taskCtx, task.JobID)
	loadFailed := err != nil
	if loadFailed {
		err = fmt.Errorf("load parent job %s: %w", task.JobID, err)
	} else {
		err = handlers.run(taskCtx, job, task)
	}

	if err == nil || errors.Is(err, types.ErrTaskOwnershipLost) || errors.Is(context.Cause(taskCtx), types.ErrTaskOwnershipLost) {
		return nil
	}

	retryable := loadFailed || isRetryableError(err)
	var delay time.Duration
	if retryable {
		delay = calculateRetryDelay(task.AttemptCount)
	}

	failCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()

	failErr := taskRepo.FailTaskAttempt(failCtx, &types.FailTaskAttemptInput{
		TaskID:         task.ID,
		ExecutionToken: executionToken,
		Retryable:      retryable,
		RetryDelay:     delay,
		ErrorMessage:   err.Error(),
	})

	if errors.Is(failErr, types.ErrTaskOwnershipLost) {
		return nil
	}
	if failErr != nil {
		return errors.Join(err, fmt.Errorf("record failed task attempt: %w", failErr))
	}
	return err
}

func runWorker(cfg config.WorkerConfig, logger *slog.Logger) error {
	var storageRepo storage.StorageRepository

	switch cfg.StorageProvider {
	case config.GCS:
		gcsClient, err := gcs.NewGcsClient(context.Background())
		if err != nil {
			return fmt.Errorf("failed to create gcs client: %w", err)
		}
		defer gcsClient.Close()
		storageRepo = gcs.NewStorageRepository(gcsClient, cfg.Aws.Bucket, logger)
	case config.S3:
		s3Client, err := s3.NewS3Client(context.Background(), cfg.Aws)
		if err != nil {
			return fmt.Errorf("failed to create s3 client: %w", err)
		}
		storageRepo = s3.NewStorageRepository(s3Client, cfg.Aws.Bucket)
	default:
		return fmt.Errorf("unsupported storage provider: %s", cfg.StorageProvider)
	}
	// Get DB
	dbConn, err := db.Connect(cfg.DbUrl)
	if err != nil {
		return fmt.Errorf("failed to connect to db: %w", err)
	}
	defer dbConn.Close()

	jobRepo := postgres.NewJobRepository(dbConn)
	taskRepo := postgres.NewTaskRepository(dbConn)

	// Cache
	redisClient, err := redis.CreateNewRedisClient(cfg.RedisUrl)
	if err != nil {
		return fmt.Errorf("failed to connect to redis: %w", err)
	}
	defer redisClient.Close()

	status, err := redisClient.Ping(context.Background()).Result()
	if err != nil {
		return fmt.Errorf("failed to ping redis: %w", err)
	}
	logger.Info("Redis connection created", "status", status)
	redisCache := redis.NewRedisCache(redisClient)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	jobId := os.Getenv("JOB_ID")
	taskType := types.JobStage(os.Getenv("JOB_STAGE"))

	if taskType != types.Prepare && taskType != types.Transcode && taskType != types.Finalize {
		return fmt.Errorf("worker has no handler for stage %q", taskType)
	}

	handlers := stageHandlers{
		prepare:   newPrepareHandler(storageRepo, jobRepo, 3),
		transcode: newTranscode(storageRepo, jobRepo),
		finalize:  newFinalizeHandler(storageRepo, jobRepo, taskRepo, redisCache, logger),
	}

	return run(ctx, jobRepo, taskRepo, logger, jobId, taskType, handlers)
}

func main() {
	cfg := config.MustLoadWorkerConfig()
	logger := logger.NewLogger(cfg.Env)
	slog.SetDefault(logger)

	if err := runWorker(cfg, logger); err != nil {
		logger.Error("Worker exited with error", "error", err)
		os.Exit(1)
	}
}
