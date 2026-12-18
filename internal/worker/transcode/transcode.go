package transcode

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/stillroom-cinema/stillroom-engine/internal/media"
	"github.com/stillroom-cinema/stillroom-engine/internal/worker"
)

// Run transcodes a single video chunk from manifest.json into HLS segments and playlists.
func Run(ctx context.Context, workDir string, chunkIndex int) error {
	manifest, err := worker.ReadManifest(filepath.Join(workDir, "manifest.json"))
	if err != nil {
		return fmt.Errorf("failed to read manifest: %w", err)
	}

	if chunkIndex < 0 || chunkIndex >= len(manifest.Chunks) {
		return fmt.Errorf("chunk index %d out of range (0..%d)", chunkIndex, len(manifest.Chunks)-1)
	}

	chunk := manifest.Chunks[chunkIndex]
	profiles := media.GetProfilesForVideo(manifest.Video.Height)
	chunkOutDir := filepath.Join(workDir, "hls", fmt.Sprintf("chunk_%03d", chunkIndex))

	if err := media.TranscodeVideoChunkHLS(ctx, chunk.InputPath, chunkOutDir, profiles); err != nil {
		return err
	}

	for _, rendition := range manifest.ExpectedRenditions {
		playlistPath := filepath.Join(chunkOutDir, fmt.Sprintf("playlist-%s.m3u8", rendition))
		if err := verifyPlaylistSegments(playlistPath, chunkOutDir); err != nil {
			return fmt.Errorf("chunk %d rendition %s verification failed: %w", chunkIndex, rendition, err)
		}
	}

	return nil
}

func verifyPlaylistSegments(playlistPath, chunkOutDir string) error {
	data, err := os.ReadFile(playlistPath)
	if err != nil {
		return fmt.Errorf("missing playlist %s: %w", playlistPath, err)
	}

	segmentCount := 0
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		segPath := filepath.Join(chunkOutDir, line)
		info, err := os.Stat(segPath)
		if err != nil {
			return fmt.Errorf("missing segment %s: %w", segPath, err)
		}
		if info.Size() == 0 {
			return fmt.Errorf("empty segment %s", segPath)
		}
		segmentCount++
	}

	if segmentCount == 0 {
		return fmt.Errorf("playlist %s references zero segments", playlistPath)
	}

	return nil
}
