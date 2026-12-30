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
