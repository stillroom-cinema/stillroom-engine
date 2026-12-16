package media

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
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

func getProfilesForVideo(videoHeight int) []HLSProfile {
	var profiles []HLSProfile
	for _, profile := range slices.Backward(DefaultProfiles) {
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

	var streamMaps []string

	// Build audio stream mappings
	for i, track := range audioMetadata {
		name := track.Title
		if name == "" {
			name = track.Language
		}
		if name == "" {
			name = fmt.Sprintf("Track_%d", i+1)
		}

		name = strings.NewReplacer(
			" ", "_",
			",", "_",
			":", "_",
			"'", "",
			"\"", "",
		).Replace(name)

		audioMap := fmt.Sprintf("a:%d,agroup:audio,name:%s", i, name)

		if track.Language != "" {
			audioMap += ",language:" + track.Language
		}

		if i == 0 {
			audioMap += ",default:yes"
		}

		streamMaps = append(streamMaps, audioMap)
	}

	// Per-profile scaling, bitrates, and var_stream_map entries
	for i, p := range profiles {
		args = append(args,
			fmt.Sprintf("-filter:v:%d", i), fmt.Sprintf("scale=w=%d:h=%d:force_original_aspect_ratio=decrease,pad=ceil(iw/2)*2:ceil(ih/2)*2", p.Width, p.Height),
			fmt.Sprintf("-b:v:%d", i), p.VideoBitrate,
			fmt.Sprintf("-maxrate:v:%d", i), p.MaxRate,
			fmt.Sprintf("-bufsize:v:%d", i), p.BufSize,
		)
		videoMap := fmt.Sprintf("v:%d,name:%s", i, p.Name)

		if len(audioMetadata) > 0 {
			videoMap = fmt.Sprintf("v:%d,agroup:audio,name:%s", i, p.Name)
		}

		streamMaps = append(streamMaps, videoMap)
	}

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
