package types

import (
	"time"
)

type JobStatus string

const (
	JobPending      JobStatus = "PENDING"
	JobProcessing   JobStatus = "PROCESSING"
	JobRetryPending JobStatus = "RETRY_PENDING"
	JobComplete     JobStatus = "COMPLETED"
	JobFailed       JobStatus = "FAILED"
)

type JobStage string

const (
	Prepare   JobStage = "PREPARE"
	Transcode JobStage = "TRANSCODE"
	Finalize  JobStage = "FINALIZE"
)

type TranscodingJob struct {
	ID                 string     `json:"id"`
	VideoId            string     `json:"video_id"`
	SourceGeneration   string     `json:"source_generation"`
	SourceObjectKey    string     `json:"source_object_key"`
	Status             JobStatus  `json:"status"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
	ResultManifestKey  *string    `json:"result_manifest_key"`
	ResultThumbnailKey *string    `json:"result_thumbnail_key"`
	StartedAt          *time.Time `json:"started_at"`
	FinishedAt         *time.Time `json:"finished_at"`
	Stage              JobStage   `json:"stage"`
	ManifestKey        *string    `json:"manifest_key"`
	TotalChunks        *int       `json:"total_chunks"`
	LastDispatchedAt   *time.Time `json:"last_dispatched_at"`
}

type GroupedJobTasks struct {
	Prepare   []*TranscodingTask `json:"prepare"`
	Transcode []*TranscodingTask `json:"transcode"`
	Finalize  []*TranscodingTask `json:"finalize"`
}

type JobWithTasks struct {
	TranscodingJob
	Tasks GroupedJobTasks `json:"tasks"`
}

type CreateJobInput struct {
	VideoId          string `json:"video_id" validate:"required"`
	SourceGeneration string `json:"source_generation" validate:"required"`
	SourceObjectKey  string `json:"source_object_key" validate:"required"`
}

type CompleteJobInput struct {
	JobId           string
	DurationSeconds int
	ManifestKey     string
	ThumbnailKey    string
	TaskID          string
	ExecutionToken  string
}

type RenewJobInput struct {
	JobId          string
	ExecutionToken string
	LeaseDuration  time.Duration
}

type CompleteParentInput struct {
	JobID          string
	TaskID         string
	ExecutionToken string
	ManifestKey    string
	TotalChunks    int
}

type CompleteTranscodeInput struct {
	JobID          string
	TaskID         string
	ExecutionToken string
	OutputKey      string
}
