package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/aws/aws-lambda-go/lambda"
	"github.com/stillroom-cinema/stillroom-engine/internal/config"
	"github.com/stillroom-cinema/stillroom-engine/internal/db"
	"github.com/stillroom-cinema/stillroom-engine/internal/dispatcher"
	"github.com/stillroom-cinema/stillroom-engine/internal/logger"
	"github.com/stillroom-cinema/stillroom-engine/internal/repository/postgres"
)

func main() {
	cfg := config.MustLoadRecoverConfig()
	logger := logger.NewLogger(cfg.Env)

	db, err := db.Connect(cfg.DBUrl)
	if err != nil {
		logger.Error("failed to connect to db", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	jobRepo := postgres.NewJobRepository(db)

	jobsClient, err := dispatcher.NewCloudRunJobsClient(context.Background(), cfg.IsLocal(), cfg.GcpEndpoint)

	if err != nil {
		logger.Error("jobs client error", "error", err)
		os.Exit(1)
	}
	defer jobsClient.Close()

	handleStart := func(ctx context.Context) error {
		// Recover the expired jobs
		updatedCount, err := jobRepo.RecoverExpiredJobs(ctx, cfg.BatchSize, 30*time.Second)
		if err != nil {
			logger.Error("failed to recover expired jobs", "error", err)
			return err
		}

		logger.Info(fmt.Sprintf("updated jobs count %d", updatedCount))

		// Get jobs count if something is updated
		readyCount, oldestAge, err := jobRepo.CountEligibleJobs(ctx)
		if err != nil {
			logger.Error("failed to get eligible jobs", "error", err)
			return err
		}

		logger.Info("eligible jobs checked", "ready_count", readyCount, "oldest_age", oldestAge.String())

		if readyCount == 0 {
			logger.Info("no pending or restart pending jobs found")
			return nil
		}

		for range min(readyCount, int64(cfg.MaxDispatches)) {
			start := time.Now()

			opName, resourceName, err := dispatcher.RunCloudRunJob(ctx, jobsClient, cfg.GcpProjectId, cfg.GcpRegion, cfg.GcpJobName)

			latencyMs := time.Since(start).Milliseconds()
			if err != nil {
				logger.Error("failed to dispatch cloud run job",
					"resource_name", resourceName,
					"latency_ms", latencyMs,
					"error", err,
				)
				return err
			}

			logger.Info("dispatched cloud run job",
				"resource_name", resourceName,
				"operation_name", opName,
				"latency_ms", latencyMs,
			)
		}
		return nil
	}

	lambda.Start(handleStart)
}
