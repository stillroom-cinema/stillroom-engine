package gcs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"cloud.google.com/go/storage"
	stg "github.com/stillroom-cinema/stillroom-engine/internal/storage"
	"github.com/stillroom-cinema/stillroom-engine/internal/types"
	"google.golang.org/api/iterator"
)

type StorageRepository struct {
	client     *storage.Client
	bucketName string
	logger     *slog.Logger
}

func NewStorageRepository(client *storage.Client, bucketName string, logger *slog.Logger) *StorageRepository {
	return &StorageRepository{
		client:     client,
		bucketName: bucketName,
		logger:     logger,
	}
}

func NewGcsClient(ctx context.Context) (*storage.Client, error) {
	client, err := storage.NewClient(ctx)
	if err != nil {
		return nil, err
	}
	return client, nil
}

func (r *StorageRepository) GetPreSignedUrl(ctx context.Context, key string, contentType string, expiry time.Duration) (string, error) {
	res, err := r.client.Bucket(r.bucketName).SignedURL(key, &storage.SignedURLOptions{
		Scheme:      storage.SigningSchemeV4,
		Method:      "PUT",
		Expires:     time.Now().Add(expiry),
		ContentType: contentType,
	})
	if err != nil {
		r.logger.Error("failed to get presigned url", "error", err)
		return "", err
	}
	return res, nil
}

func (r *StorageRepository) CheckObjectExists(ctx context.Context, key string) (bool, int64, error) {
	attr, err := r.client.Bucket(r.bucketName).Object(key).Attrs(ctx)
	if err != nil {
		if errors.Is(err, storage.ErrObjectNotExist) {
			r.logger.Error("object not found")
			return false, 0, nil
		}
		r.logger.Error("failed to get object", "error", err)
		return false, 0, err
	}
	return true, attr.Size, nil
}

func (r *StorageRepository) DownloadObject(ctx context.Context, key string, localPath string) error {
	// Create local path
	if err := os.MkdirAll(filepath.Dir(localPath), 0755); err != nil {
		r.logger.Error("failed to create directory", "key", key, "locaPath", localPath, "error", err)
		return err
	}

	file, err := os.Create(localPath)
	if err != nil {
		r.logger.Error("failed to create file", "key", key, "locaPath", localPath, "error", err)
		return err
	}
	defer file.Close()

	reader, err := r.client.Bucket(r.bucketName).Object(key).NewReader(ctx)
	if err != nil {
		r.logger.Error("failed to read object", "key", key, "error", err)
		return err
	}
	defer reader.Close()

	if _, err := io.Copy(file, reader); err != nil {
		r.logger.Error("failed to copy object", "key", key, "locaPath", localPath, "error", err)
		return err
	}

	if err := file.Sync(); err != nil {
		r.logger.Error("failed to do file sync", "key", key, "locaPath", localPath, "error", err)
		return err
	}
	return nil
}

func (r *StorageRepository) uploadFile(ctx context.Context, localDir string, path string, prefix string) error {
	contentType, cacheControl := stg.GetFileTypeAndCacheControl(path)

	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()

	relPath, err := filepath.Rel(localDir, path)
	if err != nil {
		return err
	}

	key := filepath.ToSlash(filepath.Join(prefix, relPath))

	objectHandle := r.client.Bucket(r.bucketName).Object(key)

	objectHandle = objectHandle.If(storage.Conditions{DoesNotExist: true})

	wc := objectHandle.NewWriter(ctx)
	wc.ContentType = contentType
	wc.CacheControl = cacheControl

	if _, err := io.Copy(wc, file); err != nil {
		_ = wc.Close()
		return err
	}

	if err := wc.Close(); err != nil {
		return err
	}
	return nil
}

func (r *StorageRepository) UploadDirectory(ctx context.Context, localDir string, prefix string) error {
	r.logger.Info("started uploading directory", "gcsPrefix", prefix, "localDir", localDir)

	filePaths, err := stg.GetFilePaths(localDir)
	if err != nil {
		r.logger.Error("failed to file paths", "localDir", localDir, "error", err)
		return err
	}

	var wg sync.WaitGroup
	var jobs = make(chan string, len(filePaths)) // File paths uploaded to this channel
	var errChan = make(chan error, len(filePaths))
	var numWorkers = 20

	for range numWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for filePath := range jobs {
				err := r.uploadFile(ctx, localDir, filePath, prefix)
				if err != nil {
					r.logger.Error("failed to upload file", "file", filePath, "error", err)
					errChan <- err
				}
			}
		}()
	}

	for _, path := range filePaths {
		jobs <- path
	}
	close(jobs)

	wg.Wait()
	close(errChan)

	r.logger.Info("Uploading finished", "dir", localDir)
	return <-errChan
}

func (r *StorageRepository) DeleteObject(ctx context.Context, key string) error {
	err := r.client.Bucket(r.bucketName).Object(key).Delete(ctx)
	if errors.Is(err, storage.ErrObjectNotExist) {
		return nil
	}
	return err
}

func (r *StorageRepository) DeleteObjects(ctx context.Context, prefix string) error {
	it := r.client.Bucket(r.bucketName).Objects(ctx, &storage.Query{
		Prefix: prefix,
	})

	for {
		attrs, err := it.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			r.logger.Error("list objects error", "prefix", prefix, "error", err)
			return fmt.Errorf("list objects: %w", err)
		}

		if err := r.client.Bucket(r.bucketName).Object(attrs.Name).Delete(ctx); err != nil {
			r.logger.Error("failed to delete object", "object", attrs.Name, "error", err)
			return fmt.Errorf("failed to delete object: %w", err)
		}
	}
	return nil
}

func (r *StorageRepository) InitiateMultiPartUpload(ctx context.Context, key string, contentType string) (string, error) {
	return "", errors.ErrUnsupported
}

func (r *StorageRepository) GetPresignedUploadPartUrls(ctx context.Context, key string, uploadId string, parts []int) (*types.GetPartUrlsRes, error) {
	return nil, errors.ErrUnsupported
}

func (r *StorageRepository) CompleteMultiPartUpload(ctx context.Context, uploadId string, key string, parts []types.CompletePart) error {
	return errors.ErrUnsupported
}

func (r *StorageRepository) ListObjects(ctx context.Context, prefix string) ([]string, error) {
	if prefix != "" {
		prefix = strings.TrimRight(prefix, "/") + "/"
	}

	it := r.client.Bucket(r.bucketName).Objects(ctx, &storage.Query{
		Prefix: prefix,
	})

	var keys []string
	for {
		attrs, err := it.Next()
		if err == iterator.Done {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("list objects: %w", err)
		}
		if attrs.Name == "" || strings.HasSuffix(attrs.Name, "/") {
			continue
		}
		keys = append(keys, attrs.Name)
	}
	return keys, nil
}

func (r *StorageRepository) CopyObject(ctx context.Context, srcKey, dstKey string) error {
	src := r.client.Bucket(r.bucketName).Object(srcKey)
	dst := r.client.Bucket(r.bucketName).Object(dstKey)

	if _, err := dst.CopierFrom(src).Run(ctx); err != nil {
		return fmt.Errorf("copy object %s to %s: %w", srcKey, dstKey, err)
	}
	return nil
}
