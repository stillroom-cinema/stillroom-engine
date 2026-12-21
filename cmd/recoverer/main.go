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

		groups, err := taskRepo.ClaimEligibleTaskGroups(ctx, cfg.MaxDispatches, 90*time.Second)
		if err != nil {
			return fmt.Errorf("claim eligible task groups: %w", err)
		}

		for i, group := range groups {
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
				for _, rem := range groups[i:] {
					if clearErr := taskRepo.ClearJobDispatch(ctx, rem.JobID, rem.Stage); clearErr != nil {
						logger.Warn("failed to clear job dispatch after launch error", "job_id", rem.JobID, "stage", rem.Stage, "error", clearErr)
					}
				}
				return fmt.Errorf("dispatch job %s stage %s: %w", group.JobID, group.Stage, err)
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
