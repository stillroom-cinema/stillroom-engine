package main

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"

	"github.com/stillroom-cinema/stillroom-engine/internal/media"
	"github.com/stillroom-cinema/stillroom-engine/internal/repository/postgres"
	"github.com/stillroom-cinema/stillroom-engine/internal/storage"
	"github.com/stillroom-cinema/stillroom-engine/internal/types"
	"github.com/stillroom-cinema/stillroom-engine/internal/worker"
	"github.com/stillroom-cinema/stillroom-engine/internal/worker/prepare"
)

func newPrepareHandler(
	storageRepo storage.StorageRepository,
	jobRepo *postgres.JobRepository,
) stageHandler {
	return func(ctx context.Context, job *types.TranscodingJob, task *types.TranscodingTask) error {
		if task.ExecutionToken == nil || *task.ExecutionToken == "" {
			return fmt.Errorf("prepare task %s is missing it's execution token", task.ID)
		}

		token := *task.ExecutionToken

		workDir, err := os.MkdirTemp("", "stilroom-prepare-")
		if err != nil {
			return fmt.Errorf("create prepare workspace: %w", err)
		}
		defer os.RemoveAll(workDir)

		localSourcePath := filepath.Join(workDir, "source.mp4")
		if err := storageRepo.DownloadObject(ctx, job.SourceObjectKey, localSourcePath); err != nil {
			return fmt.Errorf("download source: %w: %w", types.ErrTransientMedia, err)
		}

		outputDir := filepath.Join(workDir, "output")
		manifest, err := prepare.Run(ctx, localSourcePath, outputDir, token)
		if err != nil {
			return fmt.Errorf("prepare media: %w", err)
		}

		thumbnail := filepath.Join(outputDir, "thumbnail.jpg")
		if err := media.ExtractThumbnail(ctx, localSourcePath, thumbnail, manifest.Video.Duration); err != nil {
			return fmt.Errorf("create thumbnail: %w", err)
		}

		stagedAudioDir := filepath.Join(outputDir, "hls", "audio")
		localAudioDir := filepath.Join(workDir, "audio")
		if err := os.Rename(stagedAudioDir, localAudioDir); err != nil {
			return fmt.Errorf("stage audio directory: %w", err)
		}

		if err := os.RemoveAll(filepath.Join(outputDir, "hls")); err != nil {
			return fmt.Errorf("remove empty hls directory: %w", err)
		}

		prefix := path.Join("intermediate", job.ID, "prepare", token)
		audioPrefix := path.Join("hls", job.VideoId, job.ID, "prepare", token, "audio")

		manifest.SourceGeneration = job.SourceGeneration
		for i := range manifest.Chunks {
			name := filepath.Base(manifest.Chunks[i].InputPath)
			manifest.Chunks[i].InputPath = path.Join(prefix, "chunks", name)
		}
		for i := range manifest.AudioTracks {
			name := filepath.Base(manifest.AudioTracks[i].PlaylistPath)
			manifest.AudioTracks[i].ObjectKey = path.Join(audioPrefix, name)
		}

		manifestPath := filepath.Join(outputDir, "manifest.json")
		if err := worker.WriteManifest(manifestPath, manifest); err != nil {
			return fmt.Errorf("write portable manifest: %w", err)
		}

		if err := storageRepo.UploadDirectory(ctx, outputDir, prefix); err != nil {
			return fmt.Errorf("upload prepare outputs: %w: %w", types.ErrTransientMedia, err)
		}

		if len(manifest.AudioTracks) > 0 {
			if err := storageRepo.UploadDirectory(ctx, localAudioDir, audioPrefix); err != nil {
				return fmt.Errorf("upload prepare audio: %w: %w", types.ErrTransientMedia, err)
			}
		}

		return jobRepo.CompletePrepare(ctx, &types.CompleteParentInput{
			JobID:          job.ID,
			TaskID:         task.ID,
			ExecutionToken: token,
			ManifestKey:    path.Join(prefix, "manifest.json"),
			TotalChunks:    len(manifest.Chunks),
		})
	}
}
