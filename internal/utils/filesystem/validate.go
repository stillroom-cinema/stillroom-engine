package filesystem

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type VideoSegment struct {
	Duration float64
	Filename string
}

// ReadVideoPlaylist reads a chunk's VOD playlist and returns its segments in playback order.
func ReadVideoPlaylist(ctx context.Context, dir, rendition string) ([]VideoSegment, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if rendition == "" || strings.ContainsAny(rendition, `/\`) {
		return nil, errors.New("invalid rendition name")
	}
	playlistName := fmt.Sprintf("playlist-%s.m3u8", rendition)
	playlistPath := filepath.Join(dir, playlistName)

	if err := CheckFile(playlistPath); err != nil {
		return nil, err
	}

	file, err := os.Open(playlistPath)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return nil, err
		}
		return nil, errors.New("empty playlist")
	}

	if scanner.Text() != "#EXTM3U" {
		return nil, errors.New("playlist must start with #EXTM3U")
	}

	var vodFound, endListFound bool
	var pendingDuration float64
	var segments []VideoSegment
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if endListFound {
			return nil, errors.New("unexpected content after #EXT-X-ENDLIST")
		}

		switch {
		case line == "#EXTM3U":
			return nil, errors.New("duplicate playlist header")
		case strings.HasPrefix(line, "#EXT-X-PLAYLIST-TYPE:"):
			if vodFound || line != "#EXT-X-PLAYLIST-TYPE:VOD" {
				return nil, errors.New("expected a single VOD playlist type")
			}
			vodFound = true
		case strings.HasPrefix(line, "#EXTINF:"):
			if pendingDuration != 0 {
				return nil, errors.New("missing segment before next #EXTINF")
			}

			raw, _, found := strings.Cut(strings.TrimPrefix(line, "#EXTINF:"), ",")
			duration, err := strconv.ParseFloat(raw, 64)

			if !found || err != nil || duration <= 0 || math.IsNaN(duration) || math.IsInf(duration, 0) {
				return nil, fmt.Errorf("invalid segment duration in %q", line)
			}
			pendingDuration = duration
		case line == "#EXT-X-ENDLIST":
			endListFound = true
		case strings.HasPrefix(line, "#EXT-X-VERSION:"),
			strings.HasPrefix(line, "#EXT-X-TARGETDURATION:"),
			strings.HasPrefix(line, "#EXT-X-MEDIA-SEQUENCE:"),
			line == "#EXT-X-INDEPENDENT-SEGMENTS":
			continue
		case strings.HasPrefix(line, "#EXT"):
			return nil, fmt.Errorf("unsupported playlist tag %q", line)
		case strings.HasPrefix(line, "#"):
			continue
		default:
			if pendingDuration == 0 {
				return nil, fmt.Errorf("missing #EXTINF before %q", line)
			}
			expected := fmt.Sprintf("segment-%s-%03d.ts", rendition, len(segments))
			if line != expected {
				return nil, fmt.Errorf("expected segment filename %q, got %q", expected, line)
			}
			segments = append(segments, VideoSegment{Duration: pendingDuration, Filename: line})
			pendingDuration = 0
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if !vodFound {
		return nil, errors.New("missing VOD playlist type")
	}
	if pendingDuration != 0 {
		return nil, errors.New("missing segment after final #EXTINF")
	}
	if len(segments) == 0 {
		return nil, errors.New("playlist contains no segments")
	}
	if !endListFound {
		return nil, errors.New("missing #EXT-X-ENDLIST")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return segments, nil
}
