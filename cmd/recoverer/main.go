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

	taskRepo := postgres.NewTaskRepository(db)

	jobsClient, err := dispatcher.NewCloudRunJobsClient(context.Background(), cfg.IsLocal(), cfg.GcpEndpoint)

	if err != nil {
		logger.Error("jobs client error", "error", err)
		os.Exit(1)
	}
	defer jobsClient.Close()

	handleStart := func(ctx context.Context) error {
		// Recover the expired tasks
		recovered, err := taskRepo.RecoverExpiredTasks(ctx, cfg.BatchSize, 30*time.Second)
		if err != nil {
			logger.Error("failed to recover expired tasks", "error", err)
			return err
		}

		logger.Info(fmt.Sprintf("updated jobs count %d", recovered))

		groups, err := taskRepo.ListEligibleTaskGroups(ctx, cfg.MaxDispatches)
		if err != nil {
			return fmt.Errorf("list eligible task groups: %w", err)
		}

		for _, group := range groups {
			opName, resourceName, err := dispatcher.RunCloudRunJob(
				ctx,
				jobsClient,
				cfg.GcpProjectId,
				cfg.GcpRegion,
				cfg.GcpJobName,
				group.JobID,
				string(group.Stage),
				group.TaskCount,
			)
			if err != nil {
				return fmt.Errorf("disptch job %s stage %s: %w", group.JobID, group.Stage, err)
			}

			logger.Info("dispatched cloud run job",
				"job_id", group.JobID,
				"stage", group.Stage,
				"task_count", group.TaskCount,
				"resource_name", resourceName,
				"operation_name", opName,
			)
		}
		return nil
	}

	lambda.Start(handleStart)
}
