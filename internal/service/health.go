package service

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/stillroom-cinema/stillroom-engine/internal/types"
)

type HealthService struct {
	db    *sql.DB
	redis *redis.Client
}

func NewHealthService(db *sql.DB, redis *redis.Client) *HealthService {
	return &HealthService{
		db:    db,
		redis: redis,
	}
}

func (hs *HealthService) GetHealth(ctx context.Context) *types.HealthResponse {
	dbCtx, dbCtxCancel := context.WithTimeout(ctx, 2*time.Second)

	defer dbCtxCancel()

	var response types.HealthResponse

	err := hs.db.PingContext(dbCtx)

	if err != nil {
		slog.Error("db error", "err", err)
		response.Db = "down"
	} else {
		response.Db = "up"
	}

	redisCtx, redisCtxCancel := context.WithTimeout(ctx, 2*time.Second)

	defer redisCtxCancel()

	err = hs.redis.Ping(redisCtx).Err()

	if err != nil {
		slog.Error("redis error", "err", err)
		response.Redis = "down"
	} else {
		response.Redis = "up"
	}

	if response.Redis == "down" || response.Db == "down" {
		response.Status = "down"
	} else {
		response.Status = "ok"
	}

	return &response
}
