package types

import (
	"time"
)

type Genre struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Slug      string    `json:"slug"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type VideoUploadStatus string

const (
	UploadInitiated VideoUploadStatus = "initiated"
	UploadQueued    VideoUploadStatus = "queued"
	UploadCompleted VideoUploadStatus = "completed"
	UploadAborted   VideoUploadStatus = "aborted"
	UploadExpired   VideoUploadStatus = "expired"
)

type VideoType string

const (
	VideoTypeMovie VideoType = "movie"
	VideoTypeTV    VideoType = "tv"
)

type Status string

const (
	StatusDraft     Status = "draft"
	StatusPublished Status = "published"
	StatusQueued    Status = "queued"
)

type Video struct {
	ID              string    `json:"id"`
	Title           string    `json:"title"`
	Description     string    `json:"description"`
	ReleaseYear     int       `json:"release_year"`
	DurationSeconds int       `json:"duration_seconds"`
	VideoType       VideoType `json:"video_type"`
	Status          Status    `json:"status"`
	ThumbnailUrl    string    `json:"thumbnail_url"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

type CreateGenre struct {
	Name string `json:"name" validate:"required"`
	Slug string `json:"slug" validate:"required"`
}

type UpdateGenre struct {
	Name string `json:"name" validate:"required"`
}

type CreateVideoRequest struct {
	Title           string    `json:"title" validate:"required"`
	Description     string    `json:"description" validate:"required"`
	ReleaseYear     int       `json:"release_year" validate:"required"`
	DurationSeconds int       `json:"duration_seconds" validate:"required"`
	VideoType       VideoType `json:"video_type"`
	Status          Status    `json:"status" validate:"required"`
	Genre_IDs       []string  `json:"genre_ids" validate:"required"`
	SeasonId        *string   `json:"season_id"`
}

type VideoResponse struct {
	ID              string    `json:"id"`
	Title           string    `json:"title"`
	Description     string    `json:"description"`
	ReleaseYear     int       `json:"release_year"`
	DurationSeconds int       `json:"duration_seconds"`
	VideoType       VideoType `json:"video_type"`
	Status          Status    `json:"status"`
	ThumbnailUrl    string    `json:"thumbnail_url"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
	Genres          []Genre   `json:"genres"`
	SeasonId        *string   `json:"season_id"`
}

type StreamResponse struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	Status          Status `json:"status"`
	DurationSeconds int    `json:"duration_seconds"`
	StreamUrl       string `json:"stream_url"`
	ThumbnailUrl    string `json:"thumbnail_url"`
	ProgressSeconds int    `json:"progress_seconds"`
	VideoType       string `json:"video_type"`
}

type InitiateVideoUpload struct {
	FileSizeBytes int `json:"file_size_bytes" validate:"required"`
}

type InitiateVideoUploadRes struct {
	UploadId      string `json:"upload_id"`
	Key           string `json:"key"`
	PartSizeBytes int64  `json:"part_size_bytes"`
	TotalParts    int    `json:"total_parts"`
}

type GetPartUrlsReq struct {
	UploadId    string `json:"upload_id" validate:"required"`
	PartNumbers []int  `json:"part_numbers" validate:"required,min=1,dive,min=1,max=1000"`
}

type FileMultiPart struct {
	PartNumber int    `json:"part_number"`
	Url        string `json:"url"`
}

type GetPartUrlsRes struct {
	Parts []FileMultiPart `json:"parts"`
}

type CompletePart struct {
	Etag       string `json:"etag" validate:"required"`
	PartNumber int    `json:"part_number" validate:"required"`
}

type CompleteMultiPartUploadReq struct {
	UploadId string         `json:"upload_id" validate:"required"`
	Parts    []CompletePart `json:"parts" validate:"required"`
}
