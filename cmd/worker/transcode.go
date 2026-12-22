package main

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"

	"github.com/stillroom-cinema/stillroom-engine/internal/repository/postgres"
	"github.com/stillroom-cinema/stillroom-engine/internal/storage"
	"github.com/stillroom-cinema/stillroom-engine/internal/types"
	"github.com/stillroom-cinema/stillroom-engine/internal/worker"
	"github.com/stillroom-cinema/stillroom-engine/internal/worker/transcode"
)

func newTranscode(storageRepo storage.StorageRepository, jobRepo *postgres.JobRepository) stageHandler {
	return func(ctx context.Context, job *types.TranscodingJob, task *types.TranscodingTask) error {
		if job.ManifestKey == nil || *job.ManifestKey == "" {
			return fmt.Errorf("job %s is missing its prepare manifest", job.ID)
		}
		if task.ChunkIndex == nil {
			return fmt.Errorf("transcode task %s is missing its chunk index", task.ID)
		}
		if task.ExecutionToken == nil || *task.ExecutionToken == "" {
			return fmt.Errorf("transcode task %s is missing its execution token", task.ID)
		}

		token := *task.ExecutionToken

		workDir, err := os.MkdirTemp("", "stillroom-transcode-")
		if err != nil {
			return fmt.Errorf("create transcode workspace: %w", err)
		}
		defer os.RemoveAll(workDir)

		manifestPath := filepath.Join(workDir, "manifest.json")
		if err := storageRepo.DownloadObject(ctx, *job.ManifestKey, manifestPath); err != nil {
			return fmt.Errorf("download prepare manifest: %w: %w", types.ErrTransientMedia, err)
		}

		manifest, err := worker.ReadManifest(manifestPath)
		if err != nil {
			return fmt.Errorf("read prepare manifest: %w", err)
		}

		index := *task.ChunkIndex
		if index < 0 || index >= len(manifest.Chunks) {
			return fmt.Errorf("chunk index %d is outside the manifest", index)
		}

		chunkPath := filepath.Join(workDir, "chunk.mp4")
		if err := storageRepo.DownloadObject(ctx, manifest.Chunks[index].InputPath, chunkPath); err != nil {
			return fmt.Errorf("download chunk %d: %w: %w", index, types.ErrTransientMedia, err)
		}

		result, err := transcode.Run(ctx, &transcode.Input{
			Manifest:   manifest,
			ChunkIndex: index,
			InputPath:  chunkPath,
			OutputDir:  filepath.Join(workDir, "output"),
		})

		if err != nil {
			return fmt.Errorf("transcode chunk %d: %w", index, err)
		}
		prefix := path.Join("hls", job.VideoId, job.ID, "transcode", token, fmt.Sprintf("chunk_%03d", index))
		if err := storageRepo.UploadDirectory(ctx, result.OutputDir, prefix); err != nil {
			return fmt.Errorf("upload chunk %d: %w: %w", index, types.ErrTransientMedia, err)
		}
		return jobRepo.CompleteTranscode(ctx, &types.CompleteTranscodeInput{
			JobID:          job.ID,
			TaskID:         task.ID,
			ExecutionToken: token,
			OutputKey:      prefix,
		})
	}
}
