package service

import (
	"context"
	"log/slog"

	"github.com/stillroom-cinema/stillroom-engine/internal/repository"
	"github.com/stillroom-cinema/stillroom-engine/internal/types"
)

type JobService struct {
	jobRepo repository.JobRepository
	logger  *slog.Logger
}

func NewJobService(jobRepo repository.JobRepository, logger *slog.Logger) *JobService {
	return &JobService{
		jobRepo: jobRepo,
		logger:  logger,
	}
}

func (jbs *JobService) GetJobs(ctx context.Context) ([]*types.TranscodingJob, error) {
	jobs, err := jbs.jobRepo.GetJobs(ctx)
	if err != nil {
		jbs.logger.Error("failed to get jobs", "error", err)
		return nil, err
	}
	return jobs, nil
}

func (jbs *JobService) GetJobWithTasks(ctx context.Context, jobId string) (*types.JobWithTasks, error) {
	job, err := jbs.jobRepo.GetJobWithTasks(ctx, jobId)
	if err != nil {
		jbs.logger.Error("failed to get job with tasks", "job_id", jobId, "error", err)
		return nil, err
	}
	return job, nil
}
