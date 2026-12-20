package main

import (
	"context"
	"fmt"

	"github.com/stillroom-cinema/stillroom-engine/internal/types"
)

type stageHandler func(context.Context, *types.TranscodingJob, *types.TranscodingTask) error

type stageHandlers struct {
	prepare   stageHandler
	transcode stageHandler
	finalize  stageHandler
}

func (h stageHandlers) run(
	ctx context.Context,
	job *types.TranscodingJob,
	task *types.TranscodingTask,
) error {
	switch task.TaskType {
	case types.Prepare:
		return h.prepare(ctx, job, task)
	case types.Transcode:
		return h.transcode(ctx, job, task)
	case types.Finalize:
		return h.finalize(ctx, job, task)
	default:
		return fmt.Errorf("task %s has unsupported stage %q", task.ID, task.TaskType)
	}
}
