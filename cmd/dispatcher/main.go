package main

import (
	"context"
	"os"
	"time"

	"github.com/aws/aws-lambda-go/lambda"
	"github.com/stillroom-cinema/stillroom-engine/internal/config"
	"github.com/stillroom-cinema/stillroom-engine/internal/dispatcher"
	"github.com/stillroom-cinema/stillroom-engine/internal/logger"
)

type WakeEvent struct {
	DispatchId string `json:"dispatch_id"`
	JobId      string `json:"job_id"`
	JobStage   string `json:"job_stage"`
}

func main() {
	cfg := config.MustLoadDispatcherConfig()
	logger := logger.NewLogger(cfg.Env)

	jobsClient, err := dispatcher.NewCloudRunJobsClient(context.Background(), cfg.IsLocal(), cfg.GcpEndpoint)
	if err != nil {
		logger.Error("failed to initialize cloud run jobs client", "error", err)
		os.Exit(1)
	}
	defer jobsClient.Close()

	handleRequest := func(ctx context.Context, event WakeEvent) error {
		start := time.Now()

		opName, resourceName, err := dispatcher.RunCloudRunJob(ctx, jobsClient, cfg.GcpProjectId, cfg.GcpRegion, cfg.GcpJobName, event.JobId, event.JobStage, 1)

		latencyMs := time.Since(start).Milliseconds()
		if err != nil {
			logger.Error("failed to dispatch cloud run job",
				"dispatch_id", event.DispatchId,
				"resource_name", resourceName,
				"latency_ms", latencyMs,
				"error", err,
			)
			return err
		}

		logger.Info("dispatched cloud run job",
			"dispatch_id", event.DispatchId,
			"resource_name", resourceName,
			"operation_name", opName,
			"latency_ms", latencyMs,
		)
		return nil
	}

	lambda.Start(handleRequest)
}
