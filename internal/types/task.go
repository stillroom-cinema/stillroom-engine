package types

import "time"

type TranscodingTask struct {
	ID             string     `json:"id"`
	JobID          string     `json:"job_id"`
	TaskType       JobStage   `json:"task_type"`
	ChunkIndex     *int       `json:"chunk_index"`
	Status         JobStatus  `json:"status"`
	ExecutionToken *string    `json:"execution_token"`
	AttemptCount   int        `json:"attempt_count"`
	MaxAttempts    int        `json:"max_attempts"`
	WorkerId       *string    `json:"worker_id"`
	NextRetryAt    time.Time  `json:"next_retry_at"`
	LastError      *string    `json:"last_error"`
	LeaseExpiresAt *time.Time `json:"lease_expires_at"`
	HeartBeatAt    *time.Time `json:"heartbeat_at"`
	OutputKey      *string    `json:"output_key"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
	StartedAt      *time.Time `json:"started_at"`
	FinishedAt     *time.Time `json:"finished_at"`
}

type EligibleTaskGroup struct {
	JobID     string
	Stage     JobStage
	TaskCount int32
}

type CreateTaskInput struct {
	JobID      string   `json:"job_id"`
	TaskType   JobStage `json:"task_type"`
	ChunkIndex *int     `json:"chunk_index"`
}

type ClaimTaskInput struct {
	JobID          string        `json:"job_id"`
	TaskType       JobStage      `json:"task_type"`
	WorkerID       string        `json:"worker_id"`
	ExecutionToken string        `json:"execution_token"`
	LeaseDuration  time.Duration `json:"lease_duration"`
}

type RenewTaskInput struct {
	TaskID         string        `json:"task_id"`
	ExecutionToken string        `json:"execution_token"`
	LeaseDuration  time.Duration `json:"lease_duration"`
}

type CompleteTaskInput struct {
	TaskID         string `json:"task_id"`
	ExecutionToken string `json:"execution_token"`
	OutputKey      string `json:"output_key"`
}

type FailTaskAttemptInput struct {
	TaskID         string        `json:"task_id"`
	ExecutionToken string        `json:"execution_token"`
	Retryable      bool          `json:"retryable"`
	RetryDelay     time.Duration `json:"retry_delay"`
	ErrorMessage   string        `json:"error_message"`
}
