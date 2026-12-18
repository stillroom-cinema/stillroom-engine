package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/stillroom-cinema/stillroom-engine/internal/worker/finalize"
	"github.com/stillroom-cinema/stillroom-engine/internal/worker/prepare"
	"github.com/stillroom-cinema/stillroom-engine/internal/worker/transcode"
)

func main() {
	input := flag.String("input", "test1.mp4", "Path to input video file")
	workDir := flag.String("workdir", "output/localrun", "Working directory for intermediate and HLS outputs")
	chunks := flag.Int("chunks", 3, "Target number of chunks")
	concurrency := flag.Int("concurrency", 2, "Number of concurrent transcode workers")
	cleanStart := flag.Bool("clean", true, "Remove existing workdir before starting")
	keepChunks := flag.Bool("keep-chunks", false, "Keep intermediate split MP4 chunks after transcode")
	flag.Parse()

	if *chunks < 1 {
		slog.Error("chunks must be >= 1")
		os.Exit(1)
	}
	if *concurrency < 1 {
		slog.Error("concurrency must be >= 1")
		os.Exit(1)
	}

	if *cleanStart {
		if err := os.RemoveAll(*workDir); err != nil {
			slog.Error("failed to clean workdir", "workdir", *workDir, "error", err)
			os.Exit(1)
		}
	}

	ctx := context.Background()
	runID := uuid.NewString()
	totalStart := time.Now()

	slog.Info("Starting prepare", "input", *input, "workdir", *workDir, "target_chunks", *chunks)
	prepStart := time.Now()
	manifest, err := prepare.Run(ctx, *input, *workDir, runID, *chunks)
	if err != nil {
		slog.Error("prepare failed", "error", err)
		os.Exit(1)
	}
	slog.Info("Prepare complete", "actual_chunks", len(manifest.Chunks), "elapsed", time.Since(prepStart))

	slog.Info("Starting transcode", "chunks", len(manifest.Chunks), "concurrency", *concurrency)
	transStart := time.Now()
	if err := runTranscodePool(ctx, *workDir, len(manifest.Chunks), *concurrency); err != nil {
		slog.Error("transcode failed", "error", err)
		os.Exit(1)
	}
	slog.Info("Transcode complete", "elapsed", time.Since(transStart))

	if !*keepChunks {
		chunksDir := filepath.Join(*workDir, "chunks")
		if err := os.RemoveAll(chunksDir); err != nil {
			slog.Warn("failed to remove intermediate chunks", "dir", chunksDir, "error", err)
		}
	}

	slog.Info("Starting finalize")
	finStart := time.Now()
	if err := finalize.Run(ctx, *workDir); err != nil {
		slog.Error("finalize failed", "error", err)
		os.Exit(1)
	}
	slog.Info("Finalize complete", "elapsed", time.Since(finStart))

	masterPath := filepath.Join(*workDir, "hls", "master.m3u8")
	slog.Info("Pipeline complete", "total_elapsed", time.Since(totalStart), "master", masterPath)
	fmt.Printf("\nPlay with:\n  ffplay -autoexit %s\n", masterPath)
}

func runTranscodePool(ctx context.Context, workDir string, chunkCount, concurrency int) error {
	poolCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	jobs := make(chan int, chunkCount)
	for i := range chunkCount {
		jobs <- i
	}
	close(jobs)

	var (
		wg       sync.WaitGroup
		firstErr error
		errOnce  sync.Once
	)

	workers := min(concurrency, chunkCount)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if poolCtx.Err() != nil {
					return
				}
				start := time.Now()
				if err := transcode.Run(poolCtx, workDir, idx); err != nil {
					errOnce.Do(func() {
						firstErr = fmt.Errorf("chunk %d: %w", idx, err)
						cancel()
					})
					return
				}
				slog.Info("Chunk transcoded", "chunk", idx, "elapsed", time.Since(start))
			}
		}()
	}

	wg.Wait()
	return firstErr
}
