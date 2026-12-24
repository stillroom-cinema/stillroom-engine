package prepare

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"os"
	"path/filepath"

	"github.com/stillroom-cinema/stillroom-engine/internal/media"
	"github.com/stillroom-cinema/stillroom-engine/internal/worker"
)

const (
	targetChunkDurationSeconds = 9 * 60.0 // 9 minutes (midpoint of 8-10 min sweet spot)
	maxTargetChunks            = 35
	maxCutDistanceSeconds      = 60.0
)

func calculateTargetChunks(durationSeconds float64) int {
	if durationSeconds <= 0 {
		return 1
	}
	chunks := int(math.Round(durationSeconds / targetChunkDurationSeconds))
	if chunks < 1 {
		return 1
	}
	if chunks > maxTargetChunks {
		return maxTargetChunks
	}
	return chunks
}

func Run(ctx context.Context, inputPath, workDir, runId string) (*worker.Manifest, error) {
	chunksDir := filepath.Join(workDir, "chunks")
	if err := os.MkdirAll(chunksDir, 0755); err != nil {
		return nil, err
	}

	audioDir := filepath.Join(workDir, "hls", "audio")
	if err := os.MkdirAll(audioDir, 0755); err != nil {
		return nil, err
	}

	videoMetadata, audioMetadata, err := media.Probe(ctx, inputPath)
	if err != nil {
		return nil, err
	}

	targetChunks := calculateTargetChunks(videoMetadata.Duration)

	keyframes, err := media.ProbeKeyFrames(ctx, inputPath)
	if err != nil {
		return nil, err
	}

	var cuts []float64
	for i := 1; i < targetChunks; i++ {
		cut := videoMetadata.Duration * float64(i) / float64(targetChunks)
		cuts = append(cuts, cut)
	}

	var splitTimes []float64
	for _, cut := range cuts {
		bestDiff := math.MaxFloat64
		bestKf := 0.0
		for _, keyframe := range keyframes {
			if keyframe <= 0 || keyframe >= videoMetadata.Duration {
				continue
			}
			if len(splitTimes) > 0 && keyframe <= splitTimes[len(splitTimes)-1] {
				continue
			}
			if diff := math.Abs(cut - keyframe); diff < bestDiff {
				bestDiff = diff
				bestKf = keyframe
			}
		}
		if bestKf > 0 && bestDiff <= maxCutDistanceSeconds {
			splitTimes = append(splitTimes, bestKf)
		}
	}

	chunkPaths, err := media.SplitVideoChunks(ctx, inputPath, chunksDir, splitTimes)
	if err != nil {
		return nil, err
	}

	chunks := make([]worker.ChunkSpec, 0, len(chunkPaths))
	for i, chunkPath := range chunkPaths {
		startTime, duration, err := media.ProbeChunk(ctx, chunkPath)
		if err != nil {
			return nil, err
		}
		chunks = append(chunks, worker.ChunkSpec{
			ChunkIndex: i,
			InputPath:  chunkPath,
			StartTime:  startTime,
			EndTime:    startTime + duration,
			Duration:   duration,
		})
	}

	if err := media.TranscodeAudioHLS(ctx, inputPath, audioDir, audioMetadata); err != nil {
		return nil, err
	}

	audioTracks := make([]worker.AudioOutput, 0, len(audioMetadata))
	for i, track := range audioMetadata {
		name := media.SanitizeTrackName(i, track)
		audioTracks = append(audioTracks, worker.AudioOutput{
			Index:        track.Index,
			Name:         name,
			Language:     track.Language,
			IsDefault:    i == 0,
			PlaylistPath: filepath.Join("audio", fmt.Sprintf("playlist-%s.m3u8", name)),
		})
	}

	profiles := media.GetProfilesForVideo(videoMetadata.Height)
	expectedRenditions := make([]string, 0, len(profiles))
	hasher := sha256.New()
	for _, p := range profiles {
		expectedRenditions = append(expectedRenditions, p.Name)
		fmt.Fprintf(hasher, "%s:%dx%d:%s:%s:%s;", p.Name, p.Width, p.Height, p.VideoBitrate, p.MaxRate, p.BufSize)
	}
	fmt.Fprintf(hasher,
		"hls_time=5;copyts=1;offset=1;audio=192k;"+
			"initial_discontinuity=1;split_strategy=pts_safe_v1")

	manifest := &worker.Manifest{
		RunID:              runId,
		SettingsHash:       hex.EncodeToString(hasher.Sum(nil))[:16],
		TimeBase:           videoMetadata.TimeBase,
		Video:              *videoMetadata,
		ExpectedRenditions: expectedRenditions,
		AudioTracks:        audioTracks,
		Chunks:             chunks,
	}

	manifestPath := filepath.Join(workDir, "manifest.json")
	if err := worker.WriteManifest(manifestPath, manifest); err != nil {
		return nil, err
	}
	if _, err := worker.ReadManifest(manifestPath); err != nil {
		return nil, fmt.Errorf("validate prepared manifest: %w", err)
	}
	return manifest, nil
}
