package config

import (
	"os"
	"strings"

	"github.com/joho/godotenv"
)

type Provider string

const (
	S3  Provider = "s3"
	GCS Provider = "gcs"
)

type WorkerConfig struct {
	Env             string
	DbUrl           string
	RedisUrl        string
	Aws             AwsConfig
	StorageProvider Provider
}

func MustLoadWorkerConfig() WorkerConfig {
	godotenv.Load()

	env := os.Getenv("ENV")
	if env == "" {
		panic("ENV is required")
	}

	dbUrl := os.Getenv("DB_URL")
	if dbUrl == "" {
		panic("DB_URL is required")
	}

	storageProvider := Provider(strings.ToLower(strings.TrimSpace(os.Getenv("STORAGE_PROVIDER"))))
	if storageProvider == "" {
		storageProvider = S3
	}
	if storageProvider != S3 && storageProvider != GCS {
		panic("STORAGE_PROVIDER must be 's3' or 'gcs'")
	}

	awsAccessKey := os.Getenv("AWS_ACCESS_KEY_ID")

	awsSecretKey := os.Getenv("AWS_SECRET_ACCESS_KEY")

	awsDefaultRegion := os.Getenv("AWS_DEFAULT_REGION")
	if awsDefaultRegion == "" {
		awsDefaultRegion = "us-east-1"
	}

	awsBucket := os.Getenv("AWS_BUCKET")
	if awsBucket == "" {
		panic("AWS_BUCKET is required")
	}

	cdnUrl := os.Getenv("AWS_CDN_BASE_URL")

	redisUrl := os.Getenv("REDIS_URL")
	if redisUrl == "" {
		panic("REDIS_URL is required")
	}

	s3AccessKey := os.Getenv("AWS_S3_ACCESS_KEY_ID")
	if s3AccessKey == "" && storageProvider == S3 {
		panic("AWS_S3_ACCESS_KEY_ID is required")
	}

	s3SecretKey := os.Getenv("AWS_S3_SECRET_ACCESS_KEY")
	if s3SecretKey == "" && storageProvider == S3 {
		panic("AWS_S3_SECRET_ACCESS_KEY is required")
	}

	s3Endpoint := os.Getenv("AWS_S3_ENDPOINT")
	if s3Endpoint == "" && storageProvider == S3 {
		panic("AWS_S3_ENDPOINT is required")
	}

	return WorkerConfig{
		Env:      env,
		DbUrl:    dbUrl,
		RedisUrl: redisUrl,
		Aws: AwsConfig{
			DefaultRegion: awsDefaultRegion,
			Bucket:        awsBucket,
			AccessKey:     awsAccessKey,
			SecretKey:     awsSecretKey,
			S3Config: S3Config{
				CdnBaseUrl: cdnUrl,
				AccessKey:  s3AccessKey,
				SecretKey:  s3SecretKey,
				Endpoint:   s3Endpoint,
			},
		},
		StorageProvider: storageProvider,
	}
}
