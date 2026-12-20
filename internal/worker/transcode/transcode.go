package transcode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/stillroom-cinema/stillroom-engine/internal/media"
	"github.com/stillroom-cinema/stillroom-engine/internal/utils/filesystem"
	"github.com/stillroom-cinema/stillroom-engine/internal/worker"
)

type Input struct {
	Manifest   *worker.Manifest
	ChunkIndex int
	InputPath  string
	OutputDir  string
}

type Result struct {
	ChunkIndex int
	OutputDir  string
	Playlists  []string
}

func validateInput(input *Input) error {
	if input == nil {
		return errors.New("input can't be empty")
	}

	if input.Manifest == nil {
		return errors.New("manifest can't be empty")
	}

	if input.ChunkIndex < 0 || input.ChunkIndex >= len(input.Manifest.Chunks) {
		return errors.New("chunk index out of range")
	}

	if input.Manifest.Chunks[input.ChunkIndex].ChunkIndex != input.ChunkIndex {
		return errors.New("manifest chunk index does not match requested chunk")
	}

	if strings.TrimSpace(input.InputPath) == "" {
		return errors.New("input path can't be empty")
	}

	if strings.TrimSpace(input.OutputDir) == "" {
		return errors.New("output directory can't be empty")
	}

	info, err := os.Stat(input.InputPath)
	if err != nil {
		return err
	}

	if !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("input must be a nonempty regular file")
	}

	entries, err := os.ReadDir(input.OutputDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}

	if len(entries) != 0 {
		return errors.New("output directory must be empty")
	}
	return nil
}

func Run(ctx context.Context, input *Input) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateInput(input); err != nil {
		return nil, err
	}

	hlsProfiles, err := media.ResolveProfiles(input.Manifest.ExpectedRenditions)
	if err != nil {
		return nil, err
	}

	err = media.TranscodeVideoChunkHLS(ctx, input.InputPath, input.OutputDir, hlsProfiles)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil {
		return nil, fmt.Errorf("transcode chunk %d: %w", input.ChunkIndex, err)
	}

	playlists := make([]string, 0, len(hlsProfiles))

	for _, profile := range hlsProfiles {
		segments, err := filesystem.ReadVideoPlaylist(ctx, input.OutputDir, profile.Name)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, fmt.Errorf("verify chunk %d rendition %s: %w", input.ChunkIndex, profile.Name, err)
		}
		for _, segment := range segments {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if err := filesystem.CheckFile(filepath.Join(input.OutputDir, segment.Filename)); err != nil {
				return nil, fmt.Errorf("verify chunk %d rendition %s segment %q: %w", input.ChunkIndex, profile.Name, segment.Filename, err)
			}
		}
		playlists = append(playlists, fmt.Sprintf("playlist-%s.m3u8", profile.Name))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	return &Result{
		ChunkIndex: input.ChunkIndex,
		OutputDir:  input.OutputDir,
		Playlists:  playlists,
	}, nil
}
