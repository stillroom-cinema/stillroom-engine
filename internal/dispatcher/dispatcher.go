package dispatcher

import (
	"context"

	"github.com/stillroom-cinema/stillroom-engine/internal/types"
)

type Dispatcher interface {
	Dispatch(ctx context.Context, jobId string, stage types.JobStage) error
}
