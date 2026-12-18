package finalize

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/stillroom-cinema/stillroom-engine/internal/media"
	"github.com/stillroom-cinema/stillroom-engine/internal/worker"
)

type segmentEntry struct {
	extinf string
	uri    string
}

// Run validates all chunk and audio outputs, rewrites MPEG-TS continuity counters,
// stitches per-rendition playlists, and writes master.m3u8 last.
func Run(_ context.Context, workDir string) error {
	manifest, err := worker.ReadManifest(filepath.Join(workDir, "manifest.json"))
	if err != nil {
		return fmt.Errorf("failed to read manifest: %w", err)
	}

	hlsDir := filepath.Join(workDir, "hls")
	if err := os.MkdirAll(hlsDir, 0755); err != nil {
		return fmt.Errorf("failed to create hls directory: %w", err)
	}

	if err := verifyAudioTracks(hlsDir, manifest.AudioTracks); err != nil {
		return err
	}

	for _, rendition := range manifest.ExpectedRenditions {
		if err := stitchRendition(hlsDir, rendition, len(manifest.Chunks)); err != nil {
			return fmt.Errorf("failed to finalize rendition %s: %w", rendition, err)
		}
	}

	return writeMasterPlaylist(hlsDir, manifest)
}

func verifyAudioTracks(hlsDir string, tracks []worker.AudioOutput) error {
	for _, track := range tracks {
		playlistPath := filepath.Join(hlsDir, filepath.FromSlash(track.PlaylistPath))
		if err := verifyPlaylistFiles(playlistPath, filepath.Dir(playlistPath)); err != nil {
			return fmt.Errorf("audio track %s verification failed: %w", track.Name, err)
		}
	}
	return nil
}

func verifyPlaylistFiles(playlistPath, baseDir string) error {
	data, err := os.ReadFile(playlistPath)
	if err != nil {
		return fmt.Errorf("missing playlist %s: %w", playlistPath, err)
	}
	count := 0
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		info, err := os.Stat(filepath.Join(baseDir, line))
		if err != nil || info.Size() == 0 {
			return fmt.Errorf("missing or empty segment %s", filepath.Join(baseDir, line))
		}
		count++
	}
	if count == 0 {
		return fmt.Errorf("playlist %s has no segments", playlistPath)
	}
	return nil
}

func stitchRendition(hlsDir, rendition string, chunkCount int) error {
	var entries []segmentEntry
	maxDur := 0.0
	ccMap := make(map[int]byte)

	for i := range chunkCount {
		chunkDirName := fmt.Sprintf("chunk_%03d", i)
		chunkDir := filepath.Join(hlsDir, chunkDirName)
		playlistPath := filepath.Join(chunkDir, fmt.Sprintf("playlist-%s.m3u8", rendition))

		data, err := os.ReadFile(playlistPath)
		if err != nil {
			return fmt.Errorf("missing chunk playlist %s: %w", playlistPath, err)
		}

		var pendingExtinf string
		for _, raw := range strings.Split(string(data), "\n") {
			line := strings.TrimSpace(raw)
			if line == "" {
				continue
			}
			if strings.HasPrefix(line, "#EXTINF:") {
				pendingExtinf = line
				durStr := strings.Split(strings.TrimPrefix(line, "#EXTINF:"), ",")[0]
				if dur, err := strconv.ParseFloat(durStr, 64); err == nil && dur > maxDur {
					maxDur = dur
				}
				continue
			}
			if strings.HasPrefix(line, "#") {
				continue
			}
			if pendingExtinf == "" {
				return fmt.Errorf("segment %s in %s missing #EXTINF", line, playlistPath)
			}

			segPath := filepath.Join(chunkDir, line)
			if err := rewriteTSContinuity(segPath, ccMap); err != nil {
				return err
			}

			entries = append(entries, segmentEntry{
				extinf: pendingExtinf,
				uri:    fmt.Sprintf("%s/%s", chunkDirName, line),
			})
			pendingExtinf = ""
		}
	}

	if len(entries) == 0 {
		return fmt.Errorf("no segments found for rendition %s", rendition)
	}

	targetDur := max(1, int(math.Ceil(maxDur)))
	lines := []string{
		"#EXTM3U",
		"#EXT-X-VERSION:3",
		fmt.Sprintf("#EXT-X-TARGETDURATION:%d", targetDur),
		"#EXT-X-MEDIA-SEQUENCE:0",
		"#EXT-X-PLAYLIST-TYPE:VOD",
		"#EXT-X-INDEPENDENT-SEGMENTS",
	}
	for _, e := range entries {
		lines = append(lines, e.extinf, e.uri)
	}
	lines = append(lines, "#EXT-X-ENDLIST")

	outPath := filepath.Join(hlsDir, fmt.Sprintf("%s.m3u8", rendition))
	return os.WriteFile(outPath, []byte(strings.Join(lines, "\n")+"\n"), 0644)
}

func rewriteTSContinuity(tsPath string, ccMap map[int]byte) error {
	const packetSize = 188
	data, err := os.ReadFile(tsPath)
	if err != nil {
		return fmt.Errorf("failed to read segment %s: %w", tsPath, err)
	}
	if len(data) == 0 || len(data)%packetSize != 0 {
		return fmt.Errorf("invalid MPEG-TS size (%d bytes) in %s", len(data), tsPath)
	}

	for off := 0; off < len(data); off += packetSize {
		if data[off] != 0x47 {
			return fmt.Errorf("invalid MPEG-TS sync byte at offset %d in %s", off, tsPath)
		}
		pid := (int(data[off+1]&0x1F) << 8) | int(data[off+2])
		if pid == 0x1FFF {
			continue
		}
		afc := (data[off+3] >> 4) & 0x03
		var cc byte
		if afc == 1 || afc == 3 {
			if prev, ok := ccMap[pid]; ok {
				cc = (prev + 1) & 0x0F
			}
			ccMap[pid] = cc
		} else {
			cc = ccMap[pid]
		}
		data[off+3] = (data[off+3] & 0xF0) | cc
	}

	return os.WriteFile(tsPath, data, 0644)
}

func writeMasterPlaylist(hlsDir string, manifest *worker.Manifest) error {
	lines := []string{
		"#EXTM3U",
		"#EXT-X-VERSION:3",
		"#EXT-X-INDEPENDENT-SEGMENTS",
	}

	hasAudio := len(manifest.AudioTracks) > 0
	for _, track := range manifest.AudioTracks {
		def := "NO"
		if track.IsDefault {
			def = "YES"
		}
		entry := fmt.Sprintf(
			`#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="audio",NAME="%s",DEFAULT=%s,AUTOSELECT=YES,URI="%s"`,
			track.Name, def, filepath.ToSlash(track.PlaylistPath),
		)
		if track.Language != "" {
			entry += fmt.Sprintf(`,LANGUAGE="%s"`, track.Language)
		}
		lines = append(lines, entry)
	}

	profileByName := make(map[string]media.HLSProfile, len(media.DefaultProfiles))
	for _, p := range media.DefaultProfiles {
		profileByName[p.Name] = p
	}

	for _, rendition := range manifest.ExpectedRenditions {
		p, ok := profileByName[rendition]
		if !ok {
			return fmt.Errorf("unknown rendition %s", rendition)
		}
		bw := parseBitrate(p.VideoBitrate)
		if hasAudio {
			bw += 192000
		}
		streamInf := fmt.Sprintf(`#EXT-X-STREAM-INF:BANDWIDTH=%d,RESOLUTION=%dx%d`, bw, p.Width, p.Height)
		if hasAudio {
			streamInf += `,AUDIO="audio"`
		}
		lines = append(lines, streamInf, fmt.Sprintf("%s.m3u8", rendition))
	}

	return os.WriteFile(filepath.Join(hlsDir, "master.m3u8"), []byte(strings.Join(lines, "\n")+"\n"), 0644)
}

/* Converts 250k -> 250000 */
func parseBitrate(s string) int {
	s = strings.TrimSpace(strings.ToLower(s))
	if strings.HasSuffix(s, "k") {
		if n, err := strconv.Atoi(strings.TrimSuffix(s, "k")); err == nil {
			return n * 1000
		}
	}
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	return 2500000
}
