package main

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/stillroom-cinema/stillroom-engine/internal/cache"
	"github.com/stillroom-cinema/stillroom-engine/internal/constants"
	"github.com/stillroom-cinema/stillroom-engine/internal/media"
	"github.com/stillroom-cinema/stillroom-engine/internal/repository/postgres"
	"github.com/stillroom-cinema/stillroom-engine/internal/storage"
	"github.com/stillroom-cinema/stillroom-engine/internal/types"
	"github.com/stillroom-cinema/stillroom-engine/internal/utils/filesystem"
	"github.com/stillroom-cinema/stillroom-engine/internal/worker"
	"github.com/stillroom-cinema/stillroom-engine/internal/worker/finalize"
)

func resolveChunkOutputPrefixes(ctx context.Context, taskRepo *postgres.TaskRepository, job *types.TranscodingJob, chunkCount int) ([]string, error) {
	if job.TotalChunks != nil && *job.TotalChunks != chunkCount {
		return nil, fmt.Errorf("job %s total_chunks %d does not match manifest chunk count %d", job.ID, *job.TotalChunks, chunkCount)
	}

	tasks, err := taskRepo.ListTasksByJob(ctx, job.ID)
	if err != nil {
		return nil, fmt.Errorf("list tasks for job %s: %w", job.ID, err)
	}
	var prefixes = make([]string, chunkCount)

	for _, task := range tasks {
		if task.TaskType != types.Transcode {
			continue
		}
		if task.Status != types.JobComplete {
			return nil, fmt.Errorf("transcode task %s is not completed (status %s)", task.ID, task.Status)
		}

		if task.ChunkIndex == nil {
			return nil, fmt.Errorf("transcode task %s is missing chunk index", task.ID)
		}

		idx := *task.ChunkIndex
		if idx < 0 || idx >= chunkCount {
			return nil, fmt.Errorf("transcode task %s has invalid chunk index %d", task.ID, idx)
		}

		if task.OutputKey == nil {
			return nil, fmt.Errorf("transcode task %s is missing output key", task.ID)
		}

		outputKey := path.Clean(strings.TrimRight(strings.TrimSpace(*task.OutputKey), "/"))
		transcodeBase := path.Join("hls", job.VideoId, job.ID, "transcode") + "/"
		expectedChunkDir := fmt.Sprintf("chunk_%03d", idx)
		rest, ok := strings.CutPrefix(outputKey, transcodeBase)
		parts := strings.Split(rest, "/")

		if !ok || len(parts) != 2 || parts[0] == "" || parts[0] == "." || parts[0] == ".." || parts[1] != expectedChunkDir {
			return nil, fmt.Errorf("transcode task %s output key %q does not match expected layout %s<token>/%s", task.ID, *task.OutputKey, transcodeBase, expectedChunkDir)
		}

		if prefixes[idx] != "" {
			return nil, fmt.Errorf("invalid or duplicate prefix %d %s", idx, outputKey)
		}
		prefixes[idx] = outputKey
	}

	for i := range len(prefixes) {
		if prefixes[i] == "" {
			return nil, fmt.Errorf("empty output key for chunk %d", i)
		}
	}

	return prefixes, nil
}

func resolveAudioPrefix(videoID, jobID string, manifest *worker.Manifest) (string, error) {
	if len(manifest.AudioTracks) == 0 {
		return "", nil
	}

	prepareBase := path.Join("hls", videoID, jobID, "prepare") + "/"
	var audioPrefix string

	for _, track := range manifest.AudioTracks {
		name, ok := strings.CutPrefix(filepath.ToSlash(track.PlaylistPath), "audio/")
		if !ok || !filesystem.LocalFilename(name, ".m3u8") {
			return "", fmt.Errorf("invalid audio playlist path %q", track.PlaylistPath)
		}

		cleanKey := path.Clean(strings.TrimSpace(track.ObjectKey))
		rest, ok := strings.CutPrefix(cleanKey, prepareBase)
		if !ok {
			return "", fmt.Errorf("audio object key %q is outside expected prefix %q", track.ObjectKey, prepareBase)
		}

		parts := strings.Split(rest, "/")
		if len(parts) != 3 || parts[0] == "" || parts[0] == "." || parts[0] == ".." || parts[1] != "audio" || parts[2] != name {
			return "", fmt.Errorf("audio object key %q does not match expected layout for %q", track.ObjectKey, name)
		}

		trackPrefix := path.Dir(cleanKey)
		if audioPrefix == "" {
			audioPrefix = trackPrefix
		} else if trackPrefix != audioPrefix {
			return "", fmt.Errorf("audio tracks reference different prefixes %q and %q", audioPrefix, trackPrefix)
		}
	}
	return audioPrefix, nil
}

func downloadFinalizeOutputs(ctx context.Context, storageRepo storage.StorageRepository, hlsDir string, manifest *worker.Manifest, chunksPrefixes []string, audioPrefix string) error {
	profiles, err := media.ResolveProfiles(manifest.ExpectedRenditions)
	if err != nil {
		return err
	}

	for i, prefix := range chunksPrefixes {
		chunkDir := fmt.Sprintf("chunk_%03d", i)

		for _, profile := range profiles {
			playlistName := fmt.Sprintf("playlist-%s.m3u8", profile.Name)
			remoteKey := path.Join(prefix, playlistName)
			localPath := filepath.Join(hlsDir, chunkDir, playlistName)

			if err := storageRepo.DownloadObject(ctx, remoteKey, localPath); err != nil {
				return fmt.Errorf("download chunk %d playlist %s: %w: %w", i, playlistName, types.ErrTransientMedia, err)
			}
		}
	}

	for _, track := range manifest.AudioTracks {
		name, ok := strings.CutPrefix(filepath.ToSlash(track.PlaylistPath), "audio/")
		if !ok || !filesystem.LocalFilename(name, ".m3u8") {
			return fmt.Errorf("invalid audio playlist path %q", track.PlaylistPath)
		}

		remoteKey := path.Clean(strings.TrimSpace(track.ObjectKey))
		if !strings.HasPrefix(remoteKey, audioPrefix+"/") {
			return fmt.Errorf("audio object key %q is outside audio prefix %q", track.ObjectKey, audioPrefix)
		}
		localPath := filepath.Join(hlsDir, "audio", name)

		if err := storageRepo.DownloadObject(ctx, remoteKey, localPath); err != nil {
			return fmt.Errorf("download audio playlist %s: %w: %w", name, types.ErrTransientMedia, err)
		}
	}
	return nil
}

func listChunkOutputs(ctx context.Context, storageRepo storage.StorageRepository, prefixes []string) ([]map[string]bool, error) {
	chunkFiles := make([]map[string]bool, len(prefixes))

	for i, prefix := range prefixes {
		keys, err := storageRepo.ListObjects(ctx, prefix)
		if err != nil {
			return nil, fmt.Errorf("list chunk %d outputs: %w: %w", i, types.ErrTransientMedia, err)
		}
		files := make(map[string]bool, len(keys))
		for _, key := range keys {
			files[path.Base(key)] = true
		}
		chunkFiles[i] = files
	}
	return chunkFiles, nil
}

func listAudioOutputs(ctx context.Context, storageRepo storage.StorageRepository, audioPrefix string) (map[string]bool, error) {
	if audioPrefix == "" {
		return nil, nil
	}
	keys, err := storageRepo.ListObjects(ctx, audioPrefix)
	if err != nil {
		return nil, fmt.Errorf("list audio outputs: %w: %w", types.ErrTransientMedia, err)
	}

	if len(keys) == 0 {
		return nil, fmt.Errorf("no audio objects found under %s", audioPrefix)
	}

	files := make(map[string]bool, len(keys))
	for _, key := range keys {
		files[path.Base(key)] = true
	}
	return files, nil
}

func copyThumbnail(ctx context.Context, storageRepo storage.StorageRepository, manifestKey, publishPrefix string) error {
	srcThumb := path.Join(path.Dir(manifestKey), "thumbnail.jpg")
	dstThumb := path.Join(publishPrefix, "thumbnail.jpg")
	if err := storageRepo.CopyObject(ctx, srcThumb, dstThumb); err != nil {
		return fmt.Errorf("copy thumbnail: %w: %w", types.ErrTransientMedia, err)
	}
	return nil
}

func uploadStitchedPlaylists(ctx context.Context, storageRepo storage.StorageRepository, workDir string, result *finalize.Result, publishPrefix string) error {
	masterDir := filepath.Join(workDir, "master")
	if err := os.MkdirAll(masterDir, 0755); err != nil {
		return fmt.Errorf("create master staging dir: %w", err)
	}

	srcMaster := filepath.Join(result.HLSDir, result.MasterPlaylist)
	dstMaster := filepath.Join(masterDir, result.MasterPlaylist)
	if err := os.Rename(srcMaster, dstMaster); err != nil {
		return fmt.Errorf("stage master playlist: %w", err)
	}

	if err := storageRepo.UploadDirectory(ctx, result.HLSDir, publishPrefix); err != nil {
		return fmt.Errorf("upload rendition playlists: %w: %w", types.ErrTransientMedia, err)
	}

	if err := storageRepo.UploadDirectory(ctx, masterDir, publishPrefix); err != nil {
		return fmt.Errorf("upload master playlist: %w: %w", types.ErrTransientMedia, err)
	}

	return nil
}

func invalidateVideoCaches(ctx context.Context, videoCache cache.Cache, logger *slog.Logger, videoID string, seasonID *string) {
	if videoCache == nil {
		return
	}
	if err := videoCache.Delete(ctx, constants.VideoKey(videoID)); err != nil {
		logger.Warn("failed to invalidate video cache", "video_id", videoID, "error", err)
	}
	if err := videoCache.Delete(ctx, string(constants.VideosCacheKey)); err != nil {
		logger.Warn("failed to invalidate videos list cache", "video_id", videoID, "error",
			err)
	}

	if seasonID != nil {
		if err := videoCache.Delete(ctx, constants.SeasonKey(*seasonID)); err != nil {
			logger.Warn("failed to invalidate season cache", "season_id", *seasonID, "error",
				err)
		}
	}
}

func cleanupIntermediatePrefixes(
	ctx context.Context,
	storageRepo storage.StorageRepository,
	logger *slog.Logger,
	jobID string,
) {
	for _, stageDir := range []string{"prepare", "transcode", "finalize"} {
		prefix := path.Join("intermediate", jobID, stageDir) + "/"

		if err := storageRepo.DeleteObjects(ctx, prefix); err != nil {
			logger.Warn("failed to clean up intermediate prefix", "prefix", prefix, "error", err)
		}
	}
}

func newFinalizeHandler(storageRepo storage.StorageRepository, jobRepo *postgres.JobRepository, taskRepo *postgres.TaskRepository, videoCache cache.Cache, logger *slog.Logger) stageHandler {
	return func(ctx context.Context, job *types.TranscodingJob, task *types.TranscodingTask) error {
		if job.ManifestKey == nil || *job.ManifestKey == "" {
			return fmt.Errorf("job %s is missing its prepare manifest", job.ID)
		}

		if task.ExecutionToken == nil || *task.ExecutionToken == "" {
			return fmt.Errorf("finalize task %s is missing its execution token", task.ID)
		}

		token := *task.ExecutionToken

		workDir, err := os.MkdirTemp("", "stillroom-finalize-")
		if err != nil {
			return fmt.Errorf("create finalize workspace: %w", err)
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

		durationSeconds := int(math.Round(manifest.Video.Duration))
		if durationSeconds <= 0 && manifest.Video.Duration > 0 {
			durationSeconds = 1
		}
		if durationSeconds <= 0 {
			return fmt.Errorf("invalid video duration %.3f for job %s", manifest.Video.Duration, job.ID)
		}

		prefixes, err := resolveChunkOutputPrefixes(ctx, taskRepo, job, len(manifest.Chunks))
		if err != nil {
			return err
		}

		audioPrefix, err := resolveAudioPrefix(job.VideoId, job.ID, manifest)
		if err != nil {
			return err
		}

		chunkFiles, err := listChunkOutputs(ctx, storageRepo, prefixes)
		if err != nil {
			return err
		}

		audioFiles, err := listAudioOutputs(ctx, storageRepo, audioPrefix)
		if err != nil {
			return err
		}

		hlsDir := filepath.Join(workDir, "hls")
		if err := downloadFinalizeOutputs(ctx, storageRepo, hlsDir, manifest, prefixes, audioPrefix); err != nil {
			return err
		}

		jobHLSRoot := path.Join("hls", job.VideoId, job.ID)
		publishPrefix := path.Join(jobHLSRoot, "publish", token)
		result, err := finalize.Run(ctx, &finalize.Input{
			Manifest:      manifest,
			HLSDir:        hlsDir,
			ChunkFiles:    chunkFiles,
			ChunkPrefixes: prefixes,
			AudioFiles:    audioFiles,
			PublishPrefix: publishPrefix,
			JobHLSRoot:    jobHLSRoot,
		})
		if err != nil {
			return fmt.Errorf("stitch playlists: %w", err)
		}

		if err := copyThumbnail(ctx, storageRepo, *job.ManifestKey, publishPrefix); err != nil {
			return err
		}

		if err := uploadStitchedPlaylists(ctx, storageRepo, workDir, result, publishPrefix); err != nil {
			return err
		}

		masterKey := path.Join(publishPrefix, result.MasterPlaylist)
		thumbnailKey := path.Join(publishPrefix, "thumbnail.jpg")
		seasonID, err := jobRepo.CompleteJob(ctx, &types.CompleteJobInput{
			JobId:           job.ID,
			DurationSeconds: durationSeconds,
			ManifestKey:     masterKey,
			ThumbnailKey:    thumbnailKey,
			TaskID:          task.ID,
			ExecutionToken:  token,
		})
		if err != nil {
			return fmt.Errorf("complete finalize job %s: %w", job.ID, err)
		}

		postCommitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()

		invalidateVideoCaches(postCommitCtx, videoCache, logger, job.VideoId, seasonID)
		cleanupIntermediatePrefixes(postCommitCtx, storageRepo, logger, job.ID)

		if sourceKey := strings.TrimSpace(job.SourceObjectKey); sourceKey != "" {
			if err := storageRepo.DeleteObject(postCommitCtx, sourceKey); err != nil {
				logger.Warn("failed to delete source object", "video_id", job.VideoId, "key", sourceKey, "error", err)
			}
		}
		return nil
	}
}
