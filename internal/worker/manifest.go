package worker

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"

	"github.com/stillroom-cinema/stillroom-engine/internal/media"
)

type Manifest struct {
	RunID              string              `json:"run_id"`
	SourceGeneration   string              `json:"source_generation"`
	SettingsHash       string              `json:"settings_hash"`
	TimeBase           string              `json:"time_base"`
	Video              media.VideoMetadata `json:"video"`
	ExpectedRenditions []string            `json:"expected_renditions"`
	AudioTracks        []AudioOutput       `json:"audio_tracks"`
	Chunks             []ChunkSpec         `json:"chunks"`
}

type ChunkSpec struct {
	ChunkIndex int     `json:"chunk_index"`
	InputPath  string  `json:"input_path"`
	StartTime  float64 `json:"start_time"`
	EndTime    float64 `json:"end_time"`
	Duration   float64 `json:"duration"`
}

type AudioOutput struct {
	Index        int    `json:"index"`
	Name         string `json:"name"`
	Language     string `json:"language"`
	IsDefault    bool   `json:"is_default"`
	PlaylistPath string `json:"playlist_path"`
	/*
		Holds the object key path of the generate audio playlist. Eg: hls/{video}/{job}/prepare/{prepareToken}/audio/playlist-{track}.m3u8
	*/
	ObjectKey string `json:"object_key"`
}

func WriteManifest(path string, m *Manifest) error {
	if m == nil {
		return fmt.Errorf("manifest cannot be nil")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}

	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(path, data, 0644)
}

func ReadManifest(path string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var manifest Manifest
	err = json.Unmarshal(data, &manifest)
	if err != nil {
		return nil, err
	}

	// Validations
	if len(manifest.Chunks) == 0 {
		return nil, fmt.Errorf("chunks not present")
	}

	if len(manifest.ExpectedRenditions) == 0 {
		return nil, fmt.Errorf("renditions not provided")
	}

	for i, chunk := range manifest.Chunks {
		if chunk.ChunkIndex != i {
			return nil, fmt.Errorf("expected chunk index %d, got %d", i, chunk.ChunkIndex)
		}
		if chunk.Duration <= 0 || chunk.EndTime <= chunk.StartTime {
			return nil, fmt.Errorf("invalid duration or timestamps for chunk %d", i)
		}
		if i > 0 {
			const maxBoundaryDiffUs = 5_000

			prevEnd := manifest.Chunks[i-1].EndTime
			startUS := math.Round(manifest.Chunks[i].StartTime * 1e6)
			endUS := math.Round(prevEnd * 1e6)

			if math.Abs(startUS-endUS) > maxBoundaryDiffUs {
				return nil, fmt.Errorf("gap or overlap between chunk %d (end=%.6f) and chunk %d (start=%.6f)", i-1, prevEnd, i, chunk.StartTime)
			}
		}
	}

	return &manifest, nil
}
