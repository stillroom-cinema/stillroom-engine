package media

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

func ExtractThumbnail(ctx context.Context, inputPath string, outputPath string, duration float64) error {
	if err := os.MkdirAll(filepath.Dir(outputPath), 0755); err != nil {
		return fmt.Errorf("failed to create thumbnail directory: %w", err)
	}

	var percentage = 50.0
	seconds := duration * percentage / 100
	seek := strconv.FormatFloat(seconds, 'f', 3, 64)
	cmd := exec.CommandContext(ctx, "ffmpeg", "-y", "-loglevel", "error", "-ss", seek, "-i", inputPath, "-frames:v", "1", outputPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ffmpeg thumbnail failed: %w (output: %s)", err, string(out))
	}
	return nil
}

type HLSProfile struct {
	Name         string //  "720p", "1080p"
	Width        int
	Height       int
	VideoBitrate string // "800k", "2500k"
	MaxRate      string // Must be >= VideoBitrate
	BufSize      string // Typically 2x MaxRate
}

var DefaultProfiles = []HLSProfile{
	{Name: "720p", Width: 1280, Height: 720, VideoBitrate: "2500k", MaxRate: "2800k", BufSize: "5600k"},
	{Name: "1080p", Width: 1920, Height: 1080, VideoBitrate: "5000k", MaxRate: "5500k", BufSize: "11000k"},
}

// ResolveProfiles returns the requested HLS profiles in rendition order.
func ResolveProfiles(renditions []string) ([]HLSProfile, error) {
	if len(renditions) == 0 {
		return nil, errors.New("renditions are empty")
	}

	available := make(map[string]HLSProfile, len(DefaultProfiles))
	for _, profile := range DefaultProfiles {
		available[profile.Name] = profile
	}

	profiles := make([]HLSProfile, 0, len(renditions))
	for _, rendition := range renditions {
		profile, ok := available[rendition]
		if !ok {
			return nil, fmt.Errorf("unknown or duplicate rendition %q", rendition)
		}
		profiles = append(profiles, profile)
		delete(available, rendition)
	}
	return profiles, nil
}

func GetProfilesForVideo(videoHeight int) []HLSProfile {
	return getProfilesForVideo(videoHeight)
}

func getProfilesForVideo(videoHeight int) []HLSProfile {
	var profiles []HLSProfile
	for _, profile := range DefaultProfiles {
		if videoHeight >= profile.Height {
			profiles = append(profiles, profile)
			return profiles
		}
	}
	if len(profiles) == 0 {
		profiles = append(profiles, DefaultProfiles[0]) // Fallback to 720p
	}
	return profiles
}

func detectVideoEncoder() string {
	if runtime.GOOS == "darwin" {
		return "h264_videotoolbox"
	}
	return "libx264"
}

func buildVideoProfilerArgs(profiles []HLSProfile, hasAudio bool) ([]string, []string) {
	var args []string
	var streamMaps []string

	for i, p := range profiles {
		args = append(args,
			fmt.Sprintf("-filter:v:%d", i), fmt.Sprintf("scale=w=%d:h=%d:force_original_aspect_ratio=decrease,pad=ceil(iw/2)*2:ceil(ih/2)*2", p.Width, p.Height),
			fmt.Sprintf("-b:v:%d", i), p.VideoBitrate,
			fmt.Sprintf("-maxrate:v:%d", i), p.MaxRate,
			fmt.Sprintf("-bufsize:v:%d", i), p.BufSize,
		)
		videoMap := fmt.Sprintf("v:%d,name:%s", i, p.Name)

		if hasAudio {
			videoMap = fmt.Sprintf("v:%d,agroup:audio,name:%s", i, p.Name)
		}

		streamMaps = append(streamMaps, videoMap)
	}
	return args, streamMaps
}

func SanitizeTrackName(index int, track AudioMetadata) string {
	name := track.Title
	if name == "" {
		name = track.Language
	}
	if name == "" {
		name = fmt.Sprintf("Track_%d", index+1)
	}

	return strings.NewReplacer(
		" ", "_",
		",", "_",
		":", "_",
		"'", "",
		"\"", "",
	).Replace(name)
}

func buildAudioMapper(audioMetadata []AudioMetadata, audioOnly bool) []string {
	var streamMaps []string

	// Build audio stream mappings
	for i, track := range audioMetadata {
		name := SanitizeTrackName(i, track)

		var audioMap string
		if audioOnly {
			audioMap = fmt.Sprintf("a:%d,name:%s", i, name)
		} else {
			audioMap = fmt.Sprintf("a:%d,agroup:audio,name:%s", i, name)
		}

		if track.Language != "" {
			audioMap += ",language:" + track.Language
		}

		if i == 0 {
			audioMap += ",default:yes"
		}

		streamMaps = append(streamMaps, audioMap)
	}
	return streamMaps
}

func buildHLSArgs(profiles []HLSProfile, inputPath string, outputDir string, videoEncoder string, audioMetadata []AudioMetadata) []string {
	args := []string{"-y"}

	args = append(args, "-loglevel", "error")

	if videoEncoder == "h264_videotoolbox" {
		args = append(args, "-hwaccel", "videotoolbox")
	}

	args = append(args, "-i", inputPath)

	// 1. Map all audio tracks using their GLOBAL stream indexes
	for _, track := range audioMetadata {
		args = append(args,
			"-map", fmt.Sprintf("0:%d", track.Index),
		)
	}

	// Map video streams once per profile
	for range profiles {
		args = append(args, "-map", "0:v:0")
	}

	// Shared codec & pixel format settings
	args = append(args,
		"-c:v", videoEncoder,
		"-profile:v", "high",
		"-pix_fmt", "yuv420p",
		"-force_key_frames", "expr:gte(t,n_forced*5)",
		"-c:a", "aac",
		"-b:a", "192k",
		"-ac", "2", // Forces 2 channel audio stream
		"-ar", "48000", // Standardize sample rate across all audio tracks
	)

	if videoEncoder == "libx264" {
		args = append(args, "-preset", "medium", "-sc_threshold", "0")
	}

	var streamMaps = buildAudioMapper(audioMetadata, false)

	// Per-profile scaling, bitrates, and var_stream_map entries
	arguments, videoMaps := buildVideoProfilerArgs(profiles, len(audioMetadata) > 0)

	args = append(args, arguments...)
	streamMaps = append(streamMaps, videoMaps...)

	// HLS packaging flags (automatically generates master.m3u8 + per-variant playlists/segments)
	args = append(args,
		"-var_stream_map", strings.Join(streamMaps, " "),
		"-hls_list_size", "0",
		"-threads", "0",
		"-f", "hls",
		"-hls_playlist_type", "vod",
		"-hls_time", "5",
		"-hls_flags", "independent_segments",
		"-hls_segment_filename", filepath.Join(outputDir, "segment-%v-%03d.ts"),
		"-master_pl_name", "master.m3u8",
		filepath.Join(outputDir, "playlist-%v.m3u8"),
	)

	return args
}

func TranscodeHLS(ctx context.Context, inputPath string, outputDir string, videoMetadata *VideoMetadata, audioMetadata []AudioMetadata) error {
	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return fmt.Errorf("failed to create output directory: %w", err)
	}

	profiles := getProfilesForVideo(videoMetadata.Height)
	encoder := detectVideoEncoder()
	args := buildHLSArgs(profiles, inputPath, outputDir, encoder, audioMetadata)

	slog.Info("Starting HLS transcode", "input", inputPath, "encoder", encoder, "profiles", len(profiles))

	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ffmpeg transcode failed: %w (output: %s)", err, string(out))
	}

	slog.Info("Completed HLS transcode", "output_dir", outputDir)
	return nil
}

func SplitVideoChunks(ctx context.Context, inputPath string, outputDir string, splitTimes []float64) ([]string, error) {
	start := time.Now()
	slog.Info("Starting SplitVideoChunks", "input", inputPath, "split_times", len(splitTimes))

	if err := os.MkdirAll(outputDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create chunk output directory: %w", err)
	}

	args := []string{
		"-y",
		"-loglevel", "error",
		"-i", inputPath,
		"-map", "0:v:0",
		"-c:v", "copy",
		"-copyts",
	}

	if len(splitTimes) > 0 {
		times := make([]string, 0, len(splitTimes))
		for _, splitTime := range splitTimes {
			adjusted := math.Max(0, splitTime-0.001)
			times = append(times, strconv.FormatFloat(adjusted, 'f', 6, 64))
		}
		args = append(args,
			"-f", "segment",
			"-avoid_negative_ts", "disabled",
			"-segment_times", strings.Join(times, ","),
			filepath.Join(outputDir, "parts_%03d.mp4"),
		)
	} else {
		args = append(args, filepath.Join(outputDir, "parts_000.mp4"))
	}

	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("ffmpeg split chunks failed: %w (output: %s)", err, string(out))
	}

	chunks, err := filepath.Glob(filepath.Join(outputDir, "parts_*.mp4"))
	if err != nil {
		return nil, fmt.Errorf("failed to list split chunks: %w", err)
	}

	slices.Sort(chunks)
	if len(chunks) == 0 {
		return nil, fmt.Errorf("no video chunks produced in %s", outputDir)
	}

	for _, chunkPath := range chunks {
		verifyCmd := exec.CommandContext(
			ctx, "ffmpeg",
			"-v", "error",
			"-xerror",
			"-i", chunkPath,
			"-map", "0:v:0",
			"-frames:v", "10",
			"-f", "null", "-",
		)
		if out, err := verifyCmd.CombinedOutput(); err != nil || len(out) > 0 {
			return nil, fmt.Errorf("chunk decode verification failed for %s: %w (output: %s)", chunkPath, err, string(out))
		}
	}

	slog.Info("Completed SplitVideoChunks", "input", inputPath, "chunks", len(chunks), "duration", time.Since(start))
	return chunks, nil
}
func canCopyAudio(track AudioMetadata) bool {
	return track.CodecName == "aac" &&
		track.Profile == "LC" &&
		track.Channels == 2 &&
		track.ChannelLayout == "stereo" &&
		(track.SampleRate == "44100" || track.SampleRate == "48000")
}

func TranscodeAudioHLS(ctx context.Context, inputPath, outputDir string, audioMetadata []AudioMetadata) error {
	if len(audioMetadata) == 0 {
		return nil
	}

	start := time.Now()
	slog.Info("Starting TranscodeAudioHLS", "input", inputPath, "tracks", len(audioMetadata))

	err := os.MkdirAll(outputDir, 0755)
	if err != nil {
		return err
	}

	args := []string{
		"-y",
		"-loglevel", "error",
		"-i", inputPath,
		"-vn",
		"-copyts",
	}

	for i, track := range audioMetadata {
		// Map using the original input stream index.
		args = append(args,
			"-map", fmt.Sprintf("0:%d", track.Index),
		)

		// Configure codec using the output audio stream index.
		if canCopyAudio(track) {
			args = append(args,
				fmt.Sprintf("-c:a:%d", i), "copy",
			)

			slog.Info("Copying audio track",
				"index", track.Index,
				"codec", track.CodecName,
				"language", track.Language,
			)
		} else {
			args = append(args,
				fmt.Sprintf("-c:a:%d", i), "aac",
				fmt.Sprintf("-b:a:%d", i), "192k",
				fmt.Sprintf("-ac:a:%d", i), "2",
				fmt.Sprintf("-ar:a:%d", i), "48000",
			)

			slog.Info("Transcoding audio track",
				"index", track.Index,
				"codec", track.CodecName,
				"language", track.Language,
			)
		}
	}

	streamMaps := buildAudioMapper(audioMetadata, true)

	args = append(args,
		"-var_stream_map", strings.Join(streamMaps, " "),
		"-f", "hls",
		// Keep one source clock. Leave room for negative encoder delay at the start.
		"-output_ts_offset", "1",
		"-hls_segment_options", "mpegts_copyts=1",
		"-hls_playlist_type", "vod",
		"-hls_time", "5",
		"-hls_list_size", "0",
		"-hls_flags", "independent_segments",
		"-hls_segment_filename", filepath.Join(outputDir, "segment-%v-%03d.ts"),
		filepath.Join(outputDir, "playlist-%v.m3u8"),
	)

	cmd := exec.CommandContext(ctx, "ffmpeg", args...)

	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ffmpeg audio transcode failed: %w (output: %s)", err, string(out))
	}
	slog.Info("Completed TranscodeAudioHLS", "input", inputPath, "tracks", len(audioMetadata), "duration", time.Since(start))
	return nil
}

func TranscodeVideoChunkHLS(ctx context.Context, inputPath, outputDir string, profiles []HLSProfile) error {
	if len(profiles) == 0 {
		return fmt.Errorf("profiles not provided")
	}

	err := os.MkdirAll(outputDir, 0755)
	if err != nil {
		return err
	}

	args := []string{"-y"}

	args = append(args, "-loglevel", "error")

	videoEncoder := detectVideoEncoder()
	if videoEncoder == "h264_videotoolbox" {
		args = append(args, "-hwaccel", "videotoolbox")
	}

	args = append(args, "-i", inputPath, "-copyts")

	for range profiles {
		args = append(args, "-map", "0:v:0")
	}

	args = append(args,
		"-c:v", videoEncoder,
		"-profile:v", "high",
		"-pix_fmt", "yuv420p",
		"-force_key_frames", "expr:if(isnan(prev_forced_t),1,gte(t,prev_forced_t+5))",
	)

	if videoEncoder == "libx264" {
		args = append(args, "-preset", "medium", "-sc_threshold", "0")
	}

	profArgs, videoMaps := buildVideoProfilerArgs(profiles, false)
	args = append(args, profArgs...)

	args = append(args,
		"-var_stream_map", strings.Join(videoMaps, " "),
		"-hls_list_size", "0",
		"-threads", "0",
		"-f", "hls",
		// Keep one source clock. Leave room for negative encoder delay at the start.
		"-output_ts_offset", "1",
		"-hls_segment_options", "mpegts_copyts=1:mpegts_flags=+initial_discontinuity", // Signal fresh TS counters per worker.
		"-hls_playlist_type", "vod",
		"-hls_time", "5",
		"-hls_flags", "independent_segments",
		"-hls_segment_filename", filepath.Join(outputDir, "segment-%v-%03d.ts"),
		filepath.Join(outputDir, "playlist-%v.m3u8"),
	)

	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ffmpeg video chunk transcode failed: %w (output: %s)", err, string(out))
	}
	return nil
}
