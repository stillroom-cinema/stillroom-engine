package s3

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	awsTypes "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go/middleware"
	cfgPkg "github.com/stillroom-cinema/stillroom-engine/internal/config"
	"github.com/stillroom-cinema/stillroom-engine/internal/storage"
	"github.com/stillroom-cinema/stillroom-engine/internal/types"
)

type StorageRepository struct {
	client          *s3.Client
	presignedClient *s3.PresignClient
	bucketName      string
}

func NewStorageRepository(client *s3.Client, bucketName string) *StorageRepository {
	return &StorageRepository{
		client:          client,
		presignedClient: s3.NewPresignClient(client),
		bucketName:      bucketName,
	}
}

func NewS3Client(ctx context.Context, awsCfg cfgPkg.AwsConfig) (*s3.Client, error) {
	sdkConfig, err := config.LoadDefaultConfig(ctx,
		config.WithRegion(awsCfg.DefaultRegion),
		config.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(
			awsCfg.S3Config.AccessKey,
			awsCfg.S3Config.SecretKey,
			"",
		)),
	)
	if err != nil {
		return nil, err
	}
	client := s3.NewFromConfig(sdkConfig, func(o *s3.Options) {
		o.BaseEndpoint = aws.String(awsCfg.S3Config.Endpoint)
		o.UsePathStyle = true
		// Remove middleware that adds Accept-Encoding to SigV4 SignedHeaders
		o.APIOptions = append(o.APIOptions, func(stack *middleware.Stack) error {
			stack.Finalize.Remove("DisableAcceptEncodingGzip")
			return nil
		})
	})
	return client, nil
}

// Returns (pre-signed-url, error)
func (r *StorageRepository) GetPreSignedUrl(ctx context.Context, key string, contentType string, expiry time.Duration) (string, error) {
	input := &s3.PutObjectInput{
		Bucket:      aws.String(r.bucketName),
		Key:         aws.String(key),
		ContentType: aws.String(contentType),
	}
	req, err := r.presignedClient.PresignPutObject(ctx, input, s3.WithPresignExpires(expiry))
	if err != nil {
		return "", err
	}
	return req.URL, nil
}

func (r *StorageRepository) CheckObjectExists(ctx context.Context, key string) (bool, int64, error) {
	head, err := r.client.HeadObject(ctx, &s3.HeadObjectInput{
		Bucket: aws.String(r.bucketName),
		Key:    aws.String(key),
	})
	if err != nil {
		return false, 0, err
	}
	return true, *head.ContentLength, nil
}

func (r *StorageRepository) DownloadObject(ctx context.Context, key string, localPath string) error {
	if err := os.MkdirAll(filepath.Dir(localPath), 0755); err != nil {
		return err
	}

	file, err := os.Create(localPath)
	if err != nil {
		return err
	}
	defer file.Close()

	// Initialize the transfermanager client
	tmClient := transfermanager.New(r.client, func(o *transfermanager.Options) {
		o.PartSizeBytes = 100 * 1024 * 1024
		o.Concurrency = 20
	})

	_, err = tmClient.DownloadObject(ctx, &transfermanager.DownloadObjectInput{
		Bucket:   aws.String(r.bucketName),
		Key:      aws.String(key),
		WriterAt: file,
	})

	if err != nil {
		_ = os.Remove(localPath)
		return err
	}
	return nil
}

/* Gets the file content type and cache control and uploads to storage */
func (r *StorageRepository) uploadFile(ctx context.Context, localDir string, path string, s3Prefix string) error {
	// Get file content type and cache control
	contentType, cacheControl := storage.GetFileTypeAndCacheControl(path)

	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()

	relPath, err := filepath.Rel(localDir, path)

	if err != nil {
		return err
	}
	// If s3Prefix is "hls/123" and relPath is "360p/segment_000.ts",
	// s3Key becomes "hls/123/360p/segment_000.ts"
	s3Key := filepath.ToSlash(filepath.Join(s3Prefix, relPath))

	_, err = r.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:       &r.bucketName,
		Key:          aws.String(s3Key),
		Body:         file,
		ContentType:  aws.String(contentType),
		CacheControl: aws.String(cacheControl),
	})
	return err
}

func (r *StorageRepository) UploadDirectory(ctx context.Context, localDir string, s3Prefix string) error {
	slog.Info("Started uploading...")
	filePaths, err := storage.GetFilePaths(localDir)

	if err != nil {
		return err
	}

	var wg sync.WaitGroup
	var jobs = make(chan string, len(filePaths)) // File paths uploaded to this channel
	var errChan = make(chan error, len(filePaths))
	var numWorkers = 20

	for range numWorkers {
		// A worker is starting now
		wg.Add(1)
		go func() {
			defer wg.Done()
			for filePath := range jobs {
				err := r.uploadFile(ctx, localDir, filePath, s3Prefix)
				if err != nil {
					slog.Error("failed to upload file", "file", filePath, "error", err)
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

	slog.Info("Uploading finished...")
	return <-errChan
}

func (r *StorageRepository) InitiateMultiPartUpload(ctx context.Context, key string, contentType string) (string, error) {
	res, err := r.client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{
		Bucket:      aws.String(r.bucketName),
		Key:         aws.String(key),
		ContentType: aws.String(contentType),
	})
	if err != nil {
		return "", err
	}
	return *res.UploadId, nil
}

func (r *StorageRepository) GetPresignedUploadPartUrls(ctx context.Context, key string, uploadId string, parts []int) (*types.GetPartUrlsRes, error) {
	var fileParts []types.FileMultiPart

	for _, part := range parts {
		result, err := r.presignedClient.PresignUploadPart(ctx, &s3.UploadPartInput{
			Bucket:     aws.String(r.bucketName),
			Key:        aws.String(key),
			UploadId:   aws.String(uploadId),
			PartNumber: aws.Int32(int32(part)),
		}, func(opts *s3.PresignOptions) {
			opts.Expires = 30 * time.Minute
		})

		if err != nil {
			return nil, err
		}
		fileParts = append(fileParts, types.FileMultiPart{
			PartNumber: part,
			Url:        result.URL,
		})
	}

	res := &types.GetPartUrlsRes{
		Parts: fileParts,
	}

	return res, nil
}

func (r *StorageRepository) CompleteMultiPartUpload(ctx context.Context, uploadId string, key string, parts []types.CompletePart) error {
	// convert the custom parts to awstypes
	var multiParts []awsTypes.CompletedPart

	for _, part := range parts {
		multiParts = append(multiParts, awsTypes.CompletedPart{
			ETag:       aws.String(part.Etag),
			PartNumber: aws.Int32(int32(part.PartNumber)),
		})
	}

	_, err := r.client.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket:   aws.String(r.bucketName),
		Key:      aws.String(key),
		UploadId: aws.String(uploadId),
		MultipartUpload: &awsTypes.CompletedMultipartUpload{
			Parts: multiParts,
		},
	})
	return err
}

func (r *StorageRepository) DeleteObject(ctx context.Context, key string) error {
	_, err := r.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Key:    aws.String(key),
		Bucket: aws.String(r.bucketName),
	})
	return err
}

func (r *StorageRepository) DeleteObjects(ctx context.Context, prefix string) error {
	paginator := s3.NewListObjectsV2Paginator(r.client, &s3.ListObjectsV2Input{
		Bucket: aws.String(r.bucketName),
		Prefix: aws.String(prefix),
	})

	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("list objects: %w", err)
		}
		if len(page.Contents) == 0 {
			continue
		}
		objects := make([]awsTypes.ObjectIdentifier, 0, len(page.Contents))

		for _, obj := range page.Contents {
			objects = append(objects, awsTypes.ObjectIdentifier{
				Key: obj.Key,
			})
		}
		_, err = r.client.DeleteObjects(ctx, &s3.DeleteObjectsInput{
			Bucket: aws.String(r.bucketName),
			Delete: &awsTypes.Delete{
				Objects: objects,
				Quiet:   aws.Bool(true),
			},
		})
		if err != nil {
			return fmt.Errorf("failed to delete objects: %w", err)
		}
	}
	return nil
}

func (r *StorageRepository) ListObjects(ctx context.Context, prefix string) ([]string, error) {
	if prefix != "" {
		prefix = strings.TrimRight(prefix, "/") + "/"
	}

	paginator := s3.NewListObjectsV2Paginator(r.client, &s3.ListObjectsV2Input{
		Bucket: aws.String(r.bucketName),
		Prefix: aws.String(prefix),
	})

	var keys []string
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("list objects: %w", err)
		}
		for _, obj := range page.Contents {
			key := aws.ToString(obj.Key)
			if key == "" || strings.HasSuffix(key, "/") {
				continue
			}
			keys = append(keys, key)
		}
	}
	return keys, nil
}

func (r *StorageRepository) CopyObject(ctx context.Context, srcKey, dstKey string) error {
	copySource := (&url.URL{Path: r.bucketName + "/" + strings.TrimPrefix(srcKey, "/")}).EscapedPath()

	_, err := r.client.CopyObject(ctx, &s3.CopyObjectInput{
		Bucket:     aws.String(r.bucketName),
		CopySource: aws.String(copySource),
		Key:        aws.String(dstKey),
	})
	if err != nil {
		return fmt.Errorf("copy object %s to %s: %w", srcKey, dstKey, err)
	}
	return nil
}
