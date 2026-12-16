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
	"github.com/stillroom-cinema/stillroom-engine/internal/constants"
	"github.com/stillroom-cinema/stillroom-engine/internal/db"
	"github.com/stillroom-cinema/stillroom-engine/internal/logger"
	"github.com/stillroom-cinema/stillroom-engine/internal/media"
	"github.com/stillroom-cinema/stillroom-engine/internal/repository/postgres"
	"github.com/stillroom-cinema/stillroom-engine/internal/storage"
	"github.com/stillroom-cinema/stillroom-engine/internal/storage/gcs"
	"github.com/stillroom-cinema/stillroom-engine/internal/storage/s3"
	"github.com/stillroom-cinema/stillroom-engine/internal/types"
)

func calculateRetryDelay(attemptCount int16) time.Duration {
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

func run(ctx context.Context, mediaRepo *media.Media, jobRepo *postgres.JobRepository, redisCache *redis.RedisCache, logger *slog.Logger) error {
	hostname, _ := os.Hostname()
	workerId := fmt.Sprintf("%s-%d", hostname, os.Getpid())

	executionToken := uuid.NewString()
	job, err := jobRepo.ClaimNextJob(ctx, workerId, executionToken, 60*time.Second)

	if err != nil {
		return fmt.Errorf("failed to get job: %w", err)
	}

	if job == nil {
		logger.Info("No jobs to process")
		return nil
	}

	jobCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	ticker := time.NewTicker(15 * time.Second)

	// Heartbeat
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				if err := jobRepo.RenewLease(jobCtx, &types.RenewJobInput{
					JobId:          job.ID,
					ExecutionToken: executionToken,
					LeaseDuration:  60 * time.Second,
				}); err != nil {
					if errors.Is(err, types.ErrJobOwnershipLost) {
						logger.Error("job ownership lost", "jobId", job.ID, "error", err)
						cancel()
						return
					}
					logger.Warn("failed to renew job lease", "jobId", job.ID, "error", err)
				}
			case <-jobCtx.Done():
				return
			}
		}
	}()

	logger.Info("started processing", "job", job)

	videoId := job.VideoId

	metadata, err := mediaRepo.ProcessVideo(jobCtx, videoId, executionToken)
	cancel()

	if err != nil {
		logger.Error("Failed to process video", "jobId", job.ID, "videoId", job.VideoId, "error", err)

		isRetryable := isRetryableError(err)
		var delay time.Duration
		if isRetryable {
			delay = calculateRetryDelay(job.AttemptCount)
		}

		failCtx := ctx
		var failCancel context.CancelFunc
		if ctx.Err() != nil {
			failCtx, failCancel = context.WithTimeout(context.Background(), 5*time.Second)
			defer failCancel()
		}

		if failErr := jobRepo.FailAttempt(failCtx, job.ID, isRetryable, delay, err.Error(), executionToken); failErr != nil {
			if errors.Is(failErr, types.ErrJobNotFound) {
				logger.Warn("Job ownership lost or already finalized before FailAttempt", "jobId", job.ID)
			} else {
				logger.Error("Failed to record failed attempt", "jobId", job.ID, "error", failErr)
			}
		}
		return err
	}

	logger.Info("processing complete", "videoId", videoId, "duration", metadata.Duration)

	thumbnailUrl := fmt.Sprintf("hls/%s/%s/thumbnail.jpg", videoId, executionToken)
	streamUrl := fmt.Sprintf("hls/%s/%s/master.m3u8", videoId, executionToken)

	seasonID, err := jobRepo.CompleteJob(ctx, &types.CompleteJobInput{
		JobId:           job.ID,
		DurationSeconds: int(metadata.Duration),
		ManifestKey:     streamUrl,
		ThumbnailKey:    thumbnailUrl,
		ExecutionToken:  executionToken,
	})

	if err != nil {
		return fmt.Errorf("failed to complete job: %w", err)
	}

	// Delete original file once job is completed
	if err = mediaRepo.DeleteOriginalVideo(ctx, videoId); err != nil {
		// Just do logging for failed delete no need to block later operations
		logger.Error("failed to delete the original video", "video id ", videoId, "error", err)
	}

	logger.Info("video published successfully", "videoId", videoId)

	// delete the cache also
	err = redisCache.Delete(ctx, string(constants.VideosCacheKey))
	if err != nil {
		logger.Error(fmt.Sprintf("videos cache clear error %v", err))
	}
	err = redisCache.Delete(ctx, constants.VideoKey(videoId))

	if err != nil {
		logger.Error(fmt.Sprintf("videos cache clear error %v", err))
	}

	if seasonID != nil {
		if err := redisCache.Delete(ctx, constants.SeasonKey(*seasonID)); err != nil {
			logger.Error("Failed to clear season cache", "seasonId", *seasonID, "error", err)
		}
	}

	logger.Info("cache cleared successfully")
	return nil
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
	mediaRepo := media.NewMedia(storageRepo)

	// Get DB
	dbConn, err := db.Connect(cfg.DbUrl)
	if err != nil {
		return fmt.Errorf("failed to connect to db: %w", err)
	}
	defer dbConn.Close()

	jobRepo := postgres.NewJobRepository(dbConn)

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

	return run(ctx, mediaRepo, jobRepo, redisCache, logger)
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
