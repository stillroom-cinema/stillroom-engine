package repository

import (
	"context"
	"time"

	"github.com/stillroom-cinema/stillroom-engine/internal/types"
)

type UserRepository interface {
	CreateUser(ctx context.Context, user *types.User) error
	GetUserByEmailOrUsername(ctx context.Context, identifier string) (*types.User, error)
	GetUserById(ctx context.Context, id string) (*types.UserReponse, error)
	DeleteUserById(ctx context.Context, id string) error
	CreateInitialAdmin(ctx context.Context, admin *types.RegisterRequest) error
}

type SessionRepository interface {
	CreateSession(ctx context.Context, userId string, tokenHash string, expiresAt time.Time, ipAddress string, userAgent string) (*types.Session, error)
	RotateSession(ctx context.Context, oldTokenHash, newToken string, newExpiresAt time.Time) (*types.Session, error)
	DeleteSessionByToken(ctx context.Context, tokenHash string) error
	DeleteSessionsByUserID(ctx context.Context, userId string) error
}

type VideoRepository interface {
	GetGenres(ctx context.Context) ([]*types.Genre, error)
	CreateGenre(ctx context.Context, newGenre *types.CreateGenre) (*types.Genre, error)
	UpdateGenre(ctx context.Context, id string, req *types.UpdateGenre) (*types.Genre, error)
	DeleteGenre(ctx context.Context, id string) error
	CreateVideo(ctx context.Context, newVideo *types.CreateVideoRequest) (*types.VideoResponse, error)
	GetVideos(ctx context.Context) ([]*types.VideoResponse, error)
	GetVideoByID(ctx context.Context, id string) (*types.VideoResponse, error)
	GetUploadUrl(ctx context.Context, videoId string) (string, error)
	UpdateVideoStatus(ctx context.Context, videoID string, raw_file_key string, file_size int64) error
	UpdateVideoPublished(ctx context.Context, videoId string, durationSeconds int, thumbnailUrl string, streamUrl string) (*string, error)
	GetStreamInfo(ctx context.Context, videoId string, userId string) (*types.StreamResponse, error)
	UpdateVideoProgress(ctx context.Context, videoId string, userId string, progress_seconds int) (*types.UpdateProgressResponse, error)
	CreateUploadEntry(ctx context.Context, videoId string, uploadRes *types.InitiateVideoUploadRes, fileSize int) error
	CheckUploadEntry(ctx context.Context, uploadId string) (string, int, error)
	UpdateVideoUploadStatus(ctx context.Context, uploadId string, status types.VideoUploadStatus) error
	DeleteVideo(ctx context.Context, id string) (*string, error)
}

type TvRepository interface {
	CreateTvShow(ctx context.Context, newTvSeries *types.CreateSeriesRequest) (*types.CreateSeriesResponse, error)
	GetTvShows(ctx context.Context) ([]*types.TvShow, error)
	CreateTvSeason(ctx context.Context, seriesId string, newTvSeason *types.CreateSeasonRequest) (*types.CreateSeasonResponse, error)
	GetSeason(ctx context.Context, seasonId string) (*types.TvSeason, error)
	GetSeries(ctx context.Context, seriesId string) (*types.TvShowWithSeasons, error)
}

type JobRepository interface {
	CreateJob(ctx context.Context, input *types.CreateJobInput) (*types.TranscodingJob, bool, error)
	GetJob(ctx context.Context, jobId string) (*types.TranscodingJob, error)
	ClaimNextJob(ctx context.Context, workerId string, executionToken string, leaseDuration time.Duration) (*types.TranscodingJob, error)
	CompleteJob(ctx context.Context, input *types.CompleteJobInput) (*string, error)
	FailAttempt(ctx context.Context, jobId string, retryable bool, retryDelay time.Duration, errMsg string, executionToken string) error
	RenewLease(ctx context.Context, input *types.RenewJobInput) error
	RecoverExpiredJobs(ctx context.Context, batchSize int, baseBackOff time.Duration) (int64, error)
	CountEligibleJobs(ctx context.Context) (int64, time.Duration, error)
	CompletePrepare(ctx context.Context, input *types.CompleteParentInput) error
	CompleteTranscode(ctx context.Context, input *types.CompleteTranscodeInput) error
	MarkJobDispatched(ctx context.Context, jobID string, stage types.JobStage) error
	GetJobs(ctx context.Context) ([]*types.TranscodingJob, error)
	GetJobWithTasks(ctx context.Context, jobId string) (*types.JobWithTasks, error)
}

type TaskRepository interface {
	CreateTask(ctx context.Context, input *types.CreateTaskInput) (*types.TranscodingTask, bool, error)
	GetTask(ctx context.Context, taskId string) (*types.TranscodingTask, error)
	ListTasksByJob(ctx context.Context, jobId string) ([]*types.TranscodingTask, error)
	ClaimNextTask(ctx context.Context, input *types.ClaimTaskInput) (*types.TranscodingTask, error)
	RenewTaskLease(ctx context.Context, input *types.RenewTaskInput) error
	CompleteTask(ctx context.Context, input *types.CompleteTaskInput) error
	FailTaskAttempt(ctx context.Context, input *types.FailTaskAttemptInput) error
	RecoverExpiredTasks(ctx context.Context, batchSize int, baseBackOff time.Duration) (int64, error)
	ClaimEligibleTaskGroups(ctx context.Context, limit int, dispatchCooldown time.Duration) ([]types.EligibleTaskGroup, error)
	ClearJobDispatch(ctx context.Context, jobID string, stage types.JobStage) error
}
