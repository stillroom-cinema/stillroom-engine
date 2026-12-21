package storage

import (
	"context"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/stillroom-cinema/stillroom-engine/internal/types"
)

type StorageRepository interface {
	// Get presigned url for a video id allowing client to do PUT operation later
	GetPreSignedUrl(ctx context.Context, key string, contentType string, expiry time.Duration) (string, error)
	// Returns (exists, size, error)
	CheckObjectExists(ctx context.Context, key string) (bool, int64, error)
	// Download an object from the storage repository to a local path
	DownloadObject(ctx context.Context, key string, localPath string) error

	/* Uploads directory to s3 */
	UploadDirectory(ctx context.Context, localDir string, s3Prefix string) error

	InitiateMultiPartUpload(ctx context.Context, key string, contentType string) (string, error)
	GetPresignedUploadPartUrls(ctx context.Context, key string, uploadId string, parts []int) (*types.GetPartUrlsRes, error)
	CompleteMultiPartUpload(ctx context.Context, uploadId string, key string, parts []types.CompletePart) error
	DeleteObject(ctx context.Context, key string) error
	DeleteObjects(ctx context.Context, prefix string) error
	ListObjects(ctx context.Context, prefix string) ([]string, error)
	CopyObject(ctx context.Context, srcKey, dstKey string) error
}

func GetFilePaths(localDir string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(localDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}

		files = append(files, path)
		return err
	})

	if err != nil {
		return nil, err
	}
	return files, nil
}

/*
Gets file content type,cache control
*/
func GetFileTypeAndCacheControl(path string) (string, string) {
	contentType := "video/mp4"
	switch filepath.Ext(path) {
	case ".m3u8":
		contentType = "text/plain"
	case ".ts":
		contentType = "video/mp4"
	case ".jpg", ".jpeg":
		contentType = "image/jpeg"
	}

	var cacheControl string
	switch filepath.Ext(path) {
	case ".ts":
		cacheControl = "public, max-age=604800, immutable" // 7 days (immutable segments)
	case ".m3u8":
		cacheControl = "public, max-age=3600" // 1 hour (VOD playlists)
	case ".jpg", ".jpeg":
		cacheControl = "public, max-age=86400" // 1 day (posters)
	}
	return contentType, cacheControl
}
