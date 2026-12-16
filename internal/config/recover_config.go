package config

import (
	"os"
	"strconv"

	"github.com/joho/godotenv"
)

type RecoverConfig struct {
	Env           string
	DBUrl         string
	BatchSize     int
	MaxDispatches int
	GcpEndpoint   string
	GcpRegion     string
	GcpJobName    string
	GcpProjectId  string
}

func (c RecoverConfig) IsLocal() bool {
	return c.Env == "development" || c.Env == "dev"
}

func MustLoadRecoverConfig() RecoverConfig {
	godotenv.Load()

	env := os.Getenv("ENV")
	if env == "" {
		env = "development"
	}

	dbUrl := os.Getenv("DB_URL")
	if dbUrl == "" {
		panic("DB_URL is required")
	}

	batchSize, err := strconv.Atoi(os.Getenv("BATCH_SIZE"))
	if err != nil || batchSize <= 0 {
		batchSize = 20
	}

	maxDispatches, err := strconv.Atoi(os.Getenv("MAX_DISPATCHES"))
	if err != nil || maxDispatches <= 0 {
		maxDispatches = 2
	}

	gcpEndpoint := os.Getenv("GCP_ENDPOINT")
	isLocal := env == "development" || env == "dev"
	if isLocal && gcpEndpoint == "" {
		panic("GCP_ENDPOINT is required in development")
	}

	if !isLocal && gcpEndpoint != "" {
		panic("GCP_ENDPOINT must not be set outside development")
	}

	gcpJobName := os.Getenv("GCP_JOB_NAME")
	if gcpJobName == "" {
		panic("GCP_JOB_NAME is required")
	}

	gcpRegion := os.Getenv("GCP_REGION")
	if gcpRegion == "" {
		panic("GCP_REGION is required")
	}

	gcpProjectId := os.Getenv("GCP_PROJECT_ID")
	if gcpProjectId == "" {
		panic("GCP_PROJECT_ID is required")
	}

	return RecoverConfig{
		Env:           env,
		DBUrl:         dbUrl,
		BatchSize:     batchSize,
		MaxDispatches: maxDispatches,
		GcpEndpoint:   gcpEndpoint,
		GcpJobName:    gcpJobName,
		GcpRegion:     gcpRegion,
		GcpProjectId:  gcpProjectId,
	}
}
