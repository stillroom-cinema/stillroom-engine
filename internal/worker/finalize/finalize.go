package finalize

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/stillroom-cinema/stillroom-engine/internal/media"
	"github.com/stillroom-cinema/stillroom-engine/internal/utils/filesystem"
	"github.com/stillroom-cinema/stillroom-engine/internal/worker"
)

type Input struct {
	Manifest      *worker.Manifest
	HLSDir        string
	ChunkFiles    []map[string]bool
	ChunkPrefixes []string
	AudioFiles    map[string]bool
	PublishPrefix string
	JobHLSRoot    string
}

type Result struct {
	HLSDir         string
	MasterPlaylist string
	Playlists      []string
}

func validateObjectPrefix(prefix string) (string, error) {
	cleaned := path.Clean(strings.TrimSpace(prefix))
	if cleaned == "" || cleaned == "." || cleaned == "/" || strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "..") {
		return "", fmt.Errorf("invalid object prefix %q", prefix)
	}
	return cleaned, nil
}

func relativeHLSURI(jobRoot, publishPrefix, targetKey string) (string, error) {
	cleanRoot, err := validateObjectPrefix(jobRoot)
	if err != nil {
		return "", fmt.Errorf("job root: %w", err)
	}

	cleanPublish, err := validateObjectPrefix(publishPrefix)
	if err != nil {
		return "", fmt.Errorf("publish prefix: %w", err)
	}

	cleanTarget, err := validateObjectPrefix(targetKey)
	if err != nil {
		return "", fmt.Errorf("target key: %w", err)
	}

	rootWithSlash := cleanRoot + "/"
	if !strings.HasPrefix(cleanPublish, rootWithSlash) {
		return "", fmt.Errorf("publish prefix %q is outside job root %q", cleanPublish, cleanRoot)
	}

	if !strings.HasPrefix(cleanTarget, rootWithSlash) {
		return "", fmt.Errorf("target key %q is outside job root %q", cleanTarget, cleanRoot)
	}

	rel, err := filepath.Rel(filepath.FromSlash(cleanPublish), filepath.FromSlash(cleanTarget))
	if err != nil {
		return "", fmt.Errorf("compute relative URI from %q to %q: %w", cleanPublish, cleanTarget, err)
	}
	return filepath.ToSlash(rel), nil
}

func validateInput(ctx context.Context, input *Input) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if input == nil {
		return errors.New("input is empty")
	}

	if input.Manifest == nil {
		return errors.New("manifest is required")
	}

	if strings.TrimSpace(input.HLSDir) == "" {
		return errors.New("empty HLSDir")
	}

	if err := filesystem.CheckDirectory(filepath.Clean(input.HLSDir)); err != nil {
		return err
	}

	if len(input.ChunkFiles) > 0 && len(input.ChunkFiles) != len(input.Manifest.Chunks) {
		return fmt.Errorf("expected %d chunk listings, got %d", len(input.Manifest.Chunks), len(input.ChunkFiles))
	}

	if len(input.Manifest.Chunks) == 0 {
		return errors.New("empty chunks")
	}

	if len(input.ChunkPrefixes) != len(input.Manifest.Chunks) {
		return fmt.Errorf("expected %d chunk prefixes, got %d", len(input.Manifest.Chunks), len(input.ChunkPrefixes))
	}

	if _, err := validateObjectPrefix(input.JobHLSRoot); err != nil {
		return fmt.Errorf("invalid job HLS root: %w", err)
	}

	if _, err := validateObjectPrefix(input.PublishPrefix); err != nil {
		return fmt.Errorf("invalid publish prefix: %w", err)
	}

	for i, chunk := range input.Manifest.Chunks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if chunk.ChunkIndex != i {
			return fmt.Errorf("expected chunk index %d, got %d", i, chunk.ChunkIndex)
		}
		if _, err := validateObjectPrefix(input.ChunkPrefixes[i]); err != nil {
			return fmt.Errorf("invalid chunk %d prefix: %w", i, err)
		}
	}
	return nil
}

func verifyAudioTracks(ctx context.Context, hlsDir string, tracks []worker.AudioOutput, audioFiles map[string]bool) error {
	if len(tracks) == 0 {
		return nil
	}
	dir := filepath.Join(hlsDir, "audio")
	if err := filesystem.CheckDirectory(dir); err != nil {
		return err
	}
	for _, track := range tracks {
		if err := ctx.Err(); err != nil {
			return err
		}
		// PREPARE writes all audio playlists directly under audio/.
		name, ok := strings.CutPrefix(filepath.ToSlash(track.PlaylistPath), "audio/")
		if !ok || !filesystem.LocalFilename(name, ".m3u8") {
			return fmt.Errorf("invalid audio playlist path %q", track.PlaylistPath)
		}
		if err := verifyAudioPlaylist(ctx, dir, name, audioFiles); err != nil {
			return fmt.Errorf("audio playlist %q: %w", name, err)
		}
	}
	return nil
}

func verifyAudioPlaylist(ctx context.Context, dir, name string, audioFiles map[string]bool) error {
	playlistPath := filepath.Join(dir, name)
	if err := filesystem.CheckFile(playlistPath); err != nil {
		return err
	}
	file, err := os.Open(playlistPath)
	if err != nil {
		return err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	hasSegment := false
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !filesystem.LocalFilename(line, ".ts") {
			return fmt.Errorf("invalid audio segment path %q", line)
		}
		if audioFiles != nil && !audioFiles[line] {
			return fmt.Errorf("missing audio segment %q in audio listing", line)
		}
		hasSegment = true
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	if !hasSegment {
		return errors.New("no audio segments found")
	}
	return nil
}

type segmentEntry struct {
	Duration float64 // Ex: 5.0000 -> Duration of each segment
	URI      string  // Relative URI from publish/{finalizeToken}/ to transcode/{chunkToken}/chunk_000/segment-720p-000.ts
}

func readChunkPlaylist(ctx context.Context, input *Input, rendition string, chunkIndex int, chunkFiles map[string]bool) ([]segmentEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	chunkDir := fmt.Sprintf("chunk_%03d", chunkIndex)
	dir := filepath.Join(input.HLSDir, chunkDir)
	if err := filesystem.CheckDirectory(dir); err != nil {
		return nil, err
	}

	segments, err := filesystem.ReadVideoPlaylist(ctx, dir, rendition)
	if err != nil {
		return nil, err
	}
	entries := make([]segmentEntry, 0, len(segments))
	for _, segment := range segments {
		if chunkFiles != nil && !chunkFiles[segment.Filename] {
			return nil, fmt.Errorf("missing segment %q in chunk listing", segment.Filename)
		}

		segmentKey := path.Join(input.ChunkPrefixes[chunkIndex], segment.Filename)
		uri, err := relativeHLSURI(input.JobHLSRoot, input.PublishPrefix, segmentKey)
		if err != nil {
			return nil, fmt.Errorf("segment %q URI: %w", segment.Filename, err)
		}

		entries = append(entries, segmentEntry{
			Duration: segment.Duration,
			URI:      uri,
		})
	}
	return entries, nil
}

// Segment URIs are relative to the published master playlist's directory.
func stitchRendition(ctx context.Context, input *Input, dest, name string) (string, error) {
	var entries []segmentEntry
	var longest float64

	for i := range input.Manifest.Chunks {
		var chunkFiles map[string]bool
		if len(input.ChunkFiles) > 0 {
			chunkFiles = input.ChunkFiles[i]
		}

		part, err := readChunkPlaylist(ctx, input, name, i, chunkFiles)
		if err != nil {
			return "", fmt.Errorf("chunk %d %s: %w", i, name, err)
		}
		for _, e := range part {
			longest = max(longest, e.Duration)
		}
		entries = append(entries, part...)
	}
	if err := writeRenditionPlaylist(ctx, dest, name, entries, int(math.Ceil(longest))); err != nil {
		return "", err
	}
	return name + ".m3u8", nil
}

func writeRenditionPlaylist(ctx context.Context, hlsDir, rendition string, segments []segmentEntry, targetDuration int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(segments) == 0 || targetDuration < 1 || !filesystem.LocalFilename(rendition, "") {
		return errors.New("invalid rendition playlist parameters")
	}

	file, err := os.Create(filepath.Join(hlsDir, rendition+".m3u8"))
	if err != nil {
		return err
	}
	defer file.Close()

	w := bufio.NewWriter(file)
	fmt.Fprintln(w, "#EXTM3U")
	fmt.Fprintln(w, "#EXT-X-VERSION:3")
	fmt.Fprintf(w, "#EXT-X-TARGETDURATION:%d\n", targetDuration)
	fmt.Fprintln(w, "#EXT-X-MEDIA-SEQUENCE:0")
	fmt.Fprintln(w, "#EXT-X-PLAYLIST-TYPE:VOD")

	for _, segment := range segments {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(w, "#EXTINF:%.6f,\n%s\n", segment.Duration, segment.URI); err != nil {
			return err
		}
	}
	fmt.Fprintln(w, "#EXT-X-ENDLIST")

	if err := w.Flush(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return ctx.Err()
}

func writeMasterPlaylist(ctx context.Context, dir string, profiles []media.HLSProfile, tracks []worker.AudioOutput, jobHLSRoot, publishPrefix string) error {
	var master strings.Builder
	master.WriteString("#EXTM3U\n#EXT-X-VERSION:3\n")
	defaultIndex := 0
	for i, track := range tracks {
		if track.IsDefault {
			defaultIndex = i
			break
		}
	}

	seen := make(map[string]bool)
	for i, track := range tracks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if strings.TrimSpace(track.Name) == "" || seen[track.Name] ||
			strings.ContainsAny(track.Name+track.Language+track.ObjectKey, "\"\r\n") {
			return fmt.Errorf("invalid or duplicate audio track %q", track.Name)
		}
		audioURI, err := relativeHLSURI(jobHLSRoot, publishPrefix, track.ObjectKey)
		if err != nil {
			return fmt.Errorf("audio track %q URI: %w", track.Name, err)
		}
		seen[track.Name] = true
		def := "NO"
		if i == defaultIndex {
			def = "YES"
		}
		fmt.Fprintf(&master, `#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="audio",NAME="%s",DEFAULT=%s,AUTOSELECT=YES,URI="%s"`, track.Name, def, audioURI)
		if track.Language != "" {
			fmt.Fprintf(&master, `,LANGUAGE="%s"`, track.Language)
		}
		master.WriteByte('\n')
	}

	for _, profile := range profiles {
		if err := ctx.Err(); err != nil {
			return err
		}

		rateText, hasSuffix := strings.CutSuffix(profile.MaxRate, "k")
		rate, err := strconv.ParseInt(rateText, 10, 32)
		if !hasSuffix || err != nil || rate <= 0 {
			return fmt.Errorf("invalid max rate for %s", profile.Name)
		}

		bandwidth := rate * 1000
		audio := ""
		if len(tracks) > 0 {
			bandwidth += 192000
			audio = `,AUDIO="audio"`
		}
		fmt.Fprintf(&master, "#EXT-X-STREAM-INF:BANDWIDTH=%d,RESOLUTION=%dx%d%s\n%s.m3u8\n", bandwidth*11/10, profile.Width, profile.Height, audio, profile.Name)
	}
	return os.WriteFile(filepath.Join(dir, "master.m3u8"), []byte(master.String()), 0644)
}

func Run(ctx context.Context, input *Input) (*Result, error) {
	if err := validateInput(ctx, input); err != nil {
		return nil, err
	}
	profiles, err := media.ResolveProfiles(input.Manifest.ExpectedRenditions)
	if err != nil {
		return nil, err
	}
	if err := verifyAudioTracks(ctx, input.HLSDir, input.Manifest.AudioTracks, input.AudioFiles); err != nil {
		return nil, err
	}

	// Upload these playlists at the publish prefix; sibling chunk/audio prefixes are referenced relatively.
	root, err := filepath.Abs(input.HLSDir)
	if err != nil {
		return nil, err
	}
	dest, err := os.MkdirTemp(root, "publish-")
	if err != nil {
		return nil, err
	}
	success := false
	defer func() {
		if !success {
			os.RemoveAll(dest)
		}
	}()

	result := &Result{HLSDir: dest, MasterPlaylist: "master.m3u8"}
	for _, profile := range profiles {
		playlist, err := stitchRendition(ctx, input, dest, profile.Name)
		if err != nil {
			return nil, err
		}
		result.Playlists = append(result.Playlists, playlist)
	}
	if err := writeMasterPlaylist(ctx, dest, profiles, input.Manifest.AudioTracks, input.JobHLSRoot, input.PublishPrefix); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	success = true
	return result, nil
}
