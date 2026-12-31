package service

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"time"

	"github.com/stillroom-cinema/stillroom-engine/internal/cache"
	"github.com/stillroom-cinema/stillroom-engine/internal/constants"
	"github.com/stillroom-cinema/stillroom-engine/internal/dispatcher"
	"github.com/stillroom-cinema/stillroom-engine/internal/middleware"
	"github.com/stillroom-cinema/stillroom-engine/internal/repository"
	"github.com/stillroom-cinema/stillroom-engine/internal/storage"
	"github.com/stillroom-cinema/stillroom-engine/internal/types"
)

type VideoService struct {
	videoRepo  repository.VideoRepository
	jobRepo    repository.JobRepository
	storage    storage.StorageRepository
	dispatcher dispatcher.Dispatcher
	cdnBaseUrl string
	cache      cache.Cache
	logger     *slog.Logger
}

func NewVideoService(videoRepo repository.VideoRepository, jobRepo repository.JobRepository, storage storage.StorageRepository, lambda dispatcher.Dispatcher, cdnBaseUrl string, cache cache.Cache, logger *slog.Logger) *VideoService {
	return &VideoService{
		videoRepo:  videoRepo,
		jobRepo:    jobRepo,
		storage:    storage,
		dispatcher: lambda,
		cdnBaseUrl: cdnBaseUrl,
		cache:      cache,
		logger:     logger,
	}
}

func (vs *VideoService) GetGenres(ctx context.Context) ([]*types.Genre, error) {
	key := string(constants.GenresCacheKey)
	return cache.GetOrSet(ctx, vs.cache, key, time.Hour*24, func(ctx context.Context) ([]*types.Genre, error) {
		return vs.videoRepo.GetGenres(ctx)
	})
}

func (vs *VideoService) CreateGenre(ctx context.Context, newGenre *types.CreateGenre) (*types.Genre, error) {
	genre, err := vs.videoRepo.CreateGenre(ctx, newGenre)

	if err != nil {
		return nil, err
	}

	// Invalidate the cache
	err = vs.cache.Delete(ctx, string(constants.GenresCacheKey))

	// If cache invalidation fails, we log the error but do not return it to the client, as the genre creation was successful.
	if err != nil {
		slog.Error("Failed to invalidate genres cache", "err", err)
	}

	return genre, nil
}

func (vs *VideoService) UpdateGenre(ctx context.Context, id string, req *types.UpdateGenre) (*types.Genre, error) {
	genre, err := vs.videoRepo.UpdateGenre(ctx, id, req)
	if err != nil {
		return nil, err
	}

	if err := vs.cache.Delete(ctx, string(constants.GenresCacheKey)); err != nil {
		slog.Error("Failed to invalidate genres cache", "err", err)
	}

	if err := vs.cache.Delete(ctx, string(constants.VideosCacheKey)); err != nil {
		slog.Error("Failed to invalidate videos cache", "err", err)
	}

	return genre, nil
}

func (vs *VideoService) DeleteGenre(ctx context.Context, id string) error {
	if err := vs.videoRepo.DeleteGenre(ctx, id); err != nil {
		return err
	}

	if err := vs.cache.Delete(ctx, string(constants.GenresCacheKey)); err != nil {
		slog.Error("Failed to invalidate genres cache", "err", err)
	}

	if err := vs.cache.Delete(ctx, string(constants.VideosCacheKey)); err != nil {
		slog.Error("Failed to invalidate videos cache", "err", err)
	}

	return nil
}

func (vs *VideoService) CreateVideo(ctx context.Context, newVideo *types.CreateVideoRequest) (*types.VideoResponse, error) {
	if newVideo.VideoType == "" && newVideo.SeasonId == nil {
		newVideo.VideoType = "movie"
	}

	if newVideo.SeasonId != nil {
		newVideo.VideoType = "tv"
	}

	video, err := vs.videoRepo.CreateVideo(ctx, newVideo)

	if err != nil {
		return nil, err
	}

	// Invalidate the cache
	err = vs.cache.Delete(ctx, string(constants.VideosCacheKey))

	// If cache invalidation fails, we log the error but do not return it to the client, as the video creation was successful.
	if err != nil {
		slog.Error("Failed to invalidate videos cache", "error", err)
	}

	// Invalidate cache for tv shows and seasons
	if newVideo.SeasonId != nil {
		err = vs.cache.Delete(ctx, constants.SeasonKey(*newVideo.SeasonId))
		if err != nil {
			slog.Error("Failed to invalidate season cache", "error", err)
		}

		err = vs.cache.Delete(ctx, string(constants.SeriesCacheKey))

		if err != nil {
			slog.Error("failed to invalidate tv show cache", "error", err)
		}
	}

	return video, nil
}

func (vs *VideoService) GetVideos(ctx context.Context) ([]*types.VideoResponse, error) {
	key := string(constants.VideosCacheKey)
	return cache.GetOrSet(ctx, vs.cache, key, time.Hour*24, func(ctx context.Context) ([]*types.VideoResponse, error) {
		videos, err := vs.videoRepo.GetVideos(ctx)
		if err != nil {
			return nil, err
		}
		for _, video := range videos {
			if video.ThumbnailUrl != "" {
				video.ThumbnailUrl = fmt.Sprintf("%s/%s", vs.cdnBaseUrl, video.ThumbnailUrl)
			}
		}
		return videos, err
	})
}

func (vs *VideoService) GetVideoByID(ctx context.Context, id string) (*types.VideoResponse, error) {
	key := constants.VideoKey(id)
	return cache.GetOrSet(ctx, vs.cache, key, time.Hour, func(ctx context.Context) (*types.VideoResponse, error) {
		// Prepend with cdn url from config
		video, error := vs.videoRepo.GetVideoByID(ctx, id)
		if error != nil {
			return nil, error
		}
		if video.ThumbnailUrl != "" {
			video.ThumbnailUrl = fmt.Sprintf("%s/%s", vs.cdnBaseUrl, video.ThumbnailUrl)
		}

		return video, nil
	})
}

func (vs *VideoService) GetUploadUrl(ctx context.Context, videoId string) (string, error) {
	path, err := vs.videoRepo.GetUploadUrl(ctx, videoId)

	if err != nil {
		return "", err
	}

	url, err := vs.storage.GetPreSignedUrl(ctx, path, "video/mp4", time.Hour)

	if err != nil {
		return "", err
	}
	return url, nil
}

func (vs *VideoService) dispatchPrepare(ctx context.Context, jobID string) {
	if err := vs.dispatcher.Dispatch(ctx, jobID, types.Prepare); err != nil {
		vs.logger.Error("failed to trigger prepare", "job_id", jobID, "error", err)
		return
	}
	if err := vs.jobRepo.MarkJobDispatched(ctx, jobID, types.Prepare); err != nil {
		vs.logger.Warn("failed to mark prepare dispatched", "job_id", jobID, "error", err)
	}
}

func (vs *VideoService) UpdateVideoStatus(ctx context.Context, videoId string) error {
	key := fmt.Sprintf("%s", videoId)
	exists, size, err := vs.storage.CheckObjectExists(ctx, key)

	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("video not found")
	}
	err = vs.videoRepo.UpdateVideoStatus(ctx, videoId, key, size)

	if err != nil {
		return err
	}

	// Create job for the uploaded video
	job, created, err := vs.jobRepo.CreateJob(ctx, &types.CreateJobInput{
		VideoId:          videoId,
		SourceGeneration: videoId,
		SourceObjectKey:  key,
	})

	if err != nil {
		return err
	}

	// Send video id to queue
	if created {
		vs.dispatchPrepare(ctx, job.ID)
	}

	return nil
}

func (vs *VideoService) GetStreamInfo(ctx context.Context, videoId string) (*types.StreamResponse, error) {
	userId, ok := middleware.GetUserID(ctx)

	if !ok {
		return nil, fmt.Errorf("user id not found in context")
	}

	streamInfo, err := vs.videoRepo.GetStreamInfo(ctx, videoId, userId)
	if err != nil {
		return nil, err
	}
	// Prepend stream url and thumbnail with cdn
	streamInfo.ThumbnailUrl = fmt.Sprintf("%s/%s", vs.cdnBaseUrl, streamInfo.ThumbnailUrl)
	streamInfo.StreamUrl = fmt.Sprintf("%s/%s", vs.cdnBaseUrl, streamInfo.StreamUrl)

	return streamInfo, nil
}

func (vs *VideoService) UpdateVideoProgress(ctx context.Context, videoId string, progress_seconds int) (*types.UpdateProgressResponse, error) {
	userId, ok := middleware.GetUserID(ctx)

	if !ok {
		return nil, fmt.Errorf("user id not found in context")
	}

	res, err := vs.videoRepo.UpdateVideoProgress(ctx, videoId, userId, progress_seconds)
	if err != nil {
		return nil, err
	}

	return res, nil
}

type partPlan struct {
	PartSize   int64
	TotalParts int
}

func planParts(fileSize int) (partPlan, error) {
	const (
		mib      = 1 << 20
		minPart  = 5 * mib
		maxParts = 10000
		maxFile  = 8 << 30
	)
	if fileSize <= 0 || fileSize > maxFile {
		return partPlan{}, types.ErrInvalidFileSize
	}

	// 1. Start with a 20 MiB default
	partSize := int64(10 * mib)

	// 2. Smallest part size that keeps us at or under 10,000 parts
	need := int64(math.Ceil(float64(fileSize) / maxParts))

	// 3. If the default is too small, use a bigger one, rounded up to whole MiB
	if need > partSize {
		partSize = int64(math.Ceil(float64(need)/mib)) * mib
	}

	// 4. Number of parts needed to cover the file
	total := int(math.Ceil(float64(fileSize) / float64(partSize)))

	return partPlan{PartSize: partSize, TotalParts: total}, nil
}

func (vs *VideoService) InitiateVideoUpload(ctx context.Context, videoId string, newUpload *types.InitiateVideoUpload) (*types.InitiateVideoUploadRes, error) {
	key, err := vs.videoRepo.GetUploadUrl(ctx, videoId)

	if err != nil {
		return nil, err
	}

	parts, err := planParts(newUpload.FileSizeBytes)

	if err != nil {
		return nil, err
	}

	uploadId, err := vs.storage.InitiateMultiPartUpload(ctx, key, "video/mp4")
	if err != nil {
		return nil, err
	}

	res := types.InitiateVideoUploadRes{
		UploadId:      uploadId,
		Key:           key,
		PartSizeBytes: parts.PartSize,
		TotalParts:    parts.TotalParts,
	}

	// Store in DB
	err = vs.videoRepo.CreateUploadEntry(ctx, videoId, &res, newUpload.FileSizeBytes)

	if err != nil {
		return nil, err
	}

	return &res, nil
}

func (vs *VideoService) GetPartUrls(ctx context.Context, key string, uploadId string, parts []int) (*types.GetPartUrlsRes, error) {
	// Validate upload id with the DB first if it's not present throw
	// error immediately instead of sending it to S3
	entryId, total_parts, err := vs.videoRepo.CheckUploadEntry(ctx, uploadId)
	if err != nil {
		return nil, err
	}

	// No entry id then it means uploadId is wrong
	if entryId == "" {
		return nil, types.ErrInvalidUploadId
	}

	// validate each part now
	seen := make(map[int]struct{}, len(parts))

	for _, part := range parts {
		if part < 1 || part > total_parts {
			return nil, types.ErrInvalidPartNumber
		}

		if _, exists := seen[part]; exists {
			return nil, types.ErrDuplicatePartNumber
		}

		seen[part] = struct{}{}
	}

	// Now send the parts to storage
	res, err := vs.storage.GetPresignedUploadPartUrls(ctx, key, uploadId, parts)
	if err != nil {
		return nil, err
	}
	return res, err
}

func (vs *VideoService) CompleteMultiPartUpload(ctx context.Context, uploadId string, key string, parts []types.CompletePart) error {
	err := vs.storage.CompleteMultiPartUpload(ctx, uploadId, key, parts)
	if err != nil {
		return err
	}

	// Create job for the uploaded video
	job, created, err := vs.jobRepo.CreateJob(ctx, &types.CreateJobInput{
		VideoId:          key,
		SourceGeneration: uploadId,
		SourceObjectKey:  key,
	})

	if err != nil {
		return err
	}

	if created {
		vs.dispatchPrepare(ctx, job.ID)
		vs.logger.Info("event dispatched", "video id", key)
	}

	err = vs.videoRepo.UpdateVideoUploadStatus(ctx, uploadId, types.UploadQueued)
	if err != nil {
		vs.logger.Error(fmt.Sprintf("error %v", err))
		return err
	}

	vs.logger.Info("updated video upload status")

	return nil
}

func (vs *VideoService) DeleteVideo(ctx context.Context, id string) error {
	seasonID, err := vs.videoRepo.DeleteVideo(ctx, id)
	if err != nil {
		return err
	}

	// Clear cache
	err = vs.cache.Delete(ctx, constants.VideoKey(id))

	if err != nil {
		return err
	}

	err = vs.cache.Delete(ctx, string(constants.VideosCacheKey))

	if err != nil {
		return err
	}

	if seasonID != nil {
		if err := vs.cache.Delete(ctx, constants.SeasonKey(*seasonID)); err != nil {
			slog.Error("Failed to invalidate season cache", "error", err)
		}
	}

	dir := "hls/" + id

	err = vs.storage.DeleteObjects(ctx, dir)
	if err != nil {
		return err
	}
	return nil
}
