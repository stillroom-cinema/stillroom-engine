package media

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/stillroom-cinema/stillroom-engine/internal/storage"
	"github.com/stillroom-cinema/stillroom-engine/internal/types"
)

type Media struct {
	storage storage.StorageRepository
}

func NewMedia(storage storage.StorageRepository) *Media {
	return &Media{
		storage: storage,
	}
}

/*Delete the original file from storage */
func (m *Media) DeleteOriginalVideo(ctx context.Context, videoId string) error {
	err := m.storage.DeleteObject(ctx, videoId)
	if err != nil {
		slog.Error("failed to delete original video", "error", err)
		return err
	}
	slog.Info("Deleted the original video", "video id ", videoId)
	return nil
}

func wrapMediaError(ctx context.Context, msg string, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("%s: %w: %w", msg, types.ErrTransientMedia, ctx.Err())
	}
	return fmt.Errorf("%s: %w: %w", msg, types.ErrPermanentMedia, err)
}

func (m *Media) ProcessVideo(ctx context.Context, videoId string, executionToken string) (*VideoMetadata, error) {
	jobDir, err := os.MkdirTemp("", "job-"+videoId)

	if err != nil {
		return nil, fmt.Errorf("failed to create temp job dir: %w: %w", types.ErrTransientMedia, err)
	}
	defer os.RemoveAll(jobDir)

	rawPath := filepath.Join(jobDir, "raw.mp4")

	currentTime := time.Now()
	if err := m.storage.DownloadObject(ctx, videoId, rawPath); err != nil {
		return nil, fmt.Errorf("failed to download raw video: %w: %w", types.ErrTransientMedia, err)
	}
	slog.Info(fmt.Sprintf("time taken to download object %s", time.Since(currentTime)))

	// Get video metadata
	videoMetadata, audioMetadata, err := Probe(ctx, rawPath)
	if err != nil {
		return nil, wrapMediaError(ctx, "failed to probe video", err)
	}

	outputDir := filepath.Join(jobDir, "hls")
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create hls output dir: %w: %w", types.ErrTransientMedia, err)
	}

	thumPath := filepath.Join(outputDir, "thumbnail.jpg")
	if err := ExtractThumbnail(ctx, rawPath, thumPath, videoMetadata.Duration); err != nil {
		return nil, wrapMediaError(ctx, "failed to extract thumbnail", err)
	}

	if err := TranscodeHLS(ctx, rawPath, outputDir, videoMetadata, audioMetadata); err != nil {
		return nil, wrapMediaError(ctx, "failed to transcode hls", err)
	}

	s3Prefix := fmt.Sprintf("hls/%s/%s", videoId, executionToken)
	if err := m.storage.UploadDirectory(ctx, outputDir, s3Prefix); err != nil {
		return nil, fmt.Errorf("failed to upload hls: %w: %w", types.ErrTransientMedia, err)
	}

	return videoMetadata, nil
}
