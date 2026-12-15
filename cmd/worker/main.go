package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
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

func run(ctx context.Context, mediaRepo *media.Media, jobRepo *postgres.JobRepository, redisCache *redis.RedisCache, logger *slog.Logger) {
	hostname, _ := os.Hostname()
	workerId := fmt.Sprintf("%s-%d", hostname, os.Getpid())

	executionToken := uuid.NewString()
	job, err := jobRepo.ClaimNextJob(ctx, workerId, executionToken, 60*time.Second)

	if err != nil {
		logger.Error("failed to get job", "error", err)
		return
	}

	if job == nil {
		logger.Info("No jobs to process")
		return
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
		logger.Error("Failed to process video", "error", err)
		if err := jobRepo.FailAttempt(ctx, job.ID, false, 0, err.Error(), executionToken); err != nil {
			logger.Error("Failed to record failed attempt", "error", err)
		}
		return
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
		logger.Error("Failed to update video published", "error", err)
		return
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
}

func main() {
	cfg := config.MustLoadWorkerConfig()
	logger := logger.NewLogger(cfg.Env)
	slog.SetDefault(logger)

	var storageRepo storage.StorageRepository
	switch cfg.StorageProvider {
	case config.GCS:
		gcsClient, err := gcs.NewGcsClient(context.Background())
		if err != nil {
			logger.Error("Failed to create gcs client", "error", err)
			os.Exit(1)
		}
		defer gcsClient.Close()
		storageRepo = gcs.NewStorageRepository(gcsClient, cfg.Aws.Bucket, logger)
	case config.S3:
		s3Client, err := s3.NewS3Client(context.Background(), cfg.Aws)
		if err != nil {
			logger.Error("Failed to create s3 client", "error", err)
			os.Exit(1)
		}
		storageRepo = s3.NewStorageRepository(s3Client, cfg.Aws.Bucket)
	default:
		logger.Error("Unsupported storage provider", "provider", cfg.StorageProvider)
		os.Exit(1)
	}
	mediaRepo := media.NewMedia(storageRepo)

	// Get DB
	dbConn, err := db.Connect(cfg.DbUrl)
	if err != nil {
		logger.Error("Failed to connect to db", "error", err)
		os.Exit(1)
	}
	defer dbConn.Close()

	jobRepo := postgres.NewJobRepository(dbConn)

	// Cache
	redisClient, err := redis.CreateNewRedisClient(cfg.RedisUrl)
	if err != nil {
		logger.Error("Failed to connec to redis", "error", err)
		return
	}
	defer redisClient.Close()

	status, err := redisClient.Ping(context.Background()).Result()
	if err != nil {
		logger.Error("Failed to ping redis", "error", err)
		os.Exit(1)
	}
	logger.Info("Redis connection created", "status", status)
	redisCache := redis.NewRedisCache(redisClient)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	run(ctx, mediaRepo, jobRepo, redisCache, logger)
}
