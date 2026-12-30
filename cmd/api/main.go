package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/rs/cors"
	"github.com/stillroom-cinema/stillroom-engine/internal/cache/redis"
	"github.com/stillroom-cinema/stillroom-engine/internal/config"
	"github.com/stillroom-cinema/stillroom-engine/internal/db"
	"github.com/stillroom-cinema/stillroom-engine/internal/dispatcher/lambda"
	"github.com/stillroom-cinema/stillroom-engine/internal/handlers"
	"github.com/stillroom-cinema/stillroom-engine/internal/logger"
	"github.com/stillroom-cinema/stillroom-engine/internal/middleware"
	"github.com/stillroom-cinema/stillroom-engine/internal/repository/postgres"
	"github.com/stillroom-cinema/stillroom-engine/internal/service"
	"github.com/stillroom-cinema/stillroom-engine/internal/storage/s3"
)

func main() {
	cfg := config.MustLoad()
	logger := logger.NewLogger(cfg.Env)

	slog.SetDefault(logger)
	db, err := db.Connect(cfg.DbUrl)

	if err != nil {
		logger.Error("failed to connect to db", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	s3Client, err := s3.NewS3Client(context.Background(), cfg.Aws)
	if err != nil {
		logger.Error("Failed to create s3 client:", "error", err)
		os.Exit(1)
	}
	storageRepo := s3.NewStorageRepository(s3Client, cfg.Aws.Bucket)

	// Creete lambda client
	lambda, err := lambda.NewLambdaDispatcher(context.Background(), cfg.Aws.DefaultRegion, cfg.Env, cfg.LambdaFunctionName)
	if err != nil {
		logger.Error("Failed to create lambda dispatcher", "error", err)
		return
	}

	// Create the redis client
	redisClient, err := redis.CreateNewRedisClient(cfg.RedisUrl)
	if err != nil {
		logger.Error("Failed to connec to redis", "error", err)
		return
	}
	defer redisClient.Close()

	status, err := redisClient.Ping(context.Background()).Result()
	if err != nil {
		logger.Error("Failed to ping redis", "error", err)
		os.Exit(1)
	}
	logger.Info("Redis connection created", "status", status)

	redisCache := redis.NewRedisCache(redisClient)

	logger.Debug("Storage created")
	logger.Debug("Queue created")
	logger.Debug("DB connected")

	c := cors.New(cors.Options{
		AllowedOrigins:   []string{"*"},
		AllowedMethods:   []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Content-Type", "Authorization"},
		AllowCredentials: true,
	})

	mux := http.NewServeMux()

	handler := c.Handler(mux)

	// Job repo
	jobRepo := postgres.NewJobRepository(db)

	// Middlewares
	userRepo := postgres.NewUserRepository(db)
	authMiddleware := middleware.NewAuthMiddleware(cfg.JwtSecret, userRepo)

	// Health
	healthService := service.NewHealthService(db, redisClient)
	healthHandler := handlers.NewHealthHandler(healthService)
	healthHandler.RegisterRoutes(mux)

	// Authentication
	sessionRepo := postgres.NewSessionRepository(db)
	authService := service.NewAuthService(userRepo, sessionRepo, cfg.JwtSecret)
	authHandler := handlers.NewAuthHandler(authService)
	authHandler.RegisterRoutes(mux, authMiddleware)

	// Videos
	videoRepo := postgres.NewVideoRepository(db)
	videoService := service.NewVideoService(videoRepo, jobRepo, storageRepo, lambda, cfg.Aws.CdnBaseUrl, redisCache, logger)
	videoHandler := handlers.NewVideoHandler(videoService)
	videoHandler.RegisterRoutes(mux, authMiddleware)

	// Tv Shows
	tvRepo := postgres.NewTvRepository(db)
	tvService := service.NewTvService(tvRepo, logger, redisCache, cfg.Aws.CdnBaseUrl)
	tvHandler := handlers.NewTvHandler(tvService)
	tvHandler.RegisterRoutes(mux, authMiddleware)

	// Jobs
	jobService := service.NewJobService(jobRepo, logger)
	jobHandler := handlers.NewJobHandler(jobService)
	jobHandler.RegisterRoutes(mux, authMiddleware)

	port := cfg.PORT

	server := &http.Server{
		Addr:         ":" + port,
		Handler:      handler,
		ReadTimeout:  time.Second * 10,
		WriteTimeout: time.Second * 30,
		IdleTimeout:  time.Second * 60,
	}

	// channel for shutdown signals
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	// start server in separate go routine
	go func() {
		logger.Info("Server started", "port", port)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("Server error", "error", err)
			os.Exit(1)
		}
	}()

	<-stop
	logger.Info("Shutdown signal received")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// graceful shutdown
	if err := server.Shutdown(ctx); err != nil {
		logger.Error("Server shutdown error", "error", err)
	}

	logger.Info("Server stopped")
}
