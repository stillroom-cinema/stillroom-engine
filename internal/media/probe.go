package media

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

type AudioMetadata struct {
	Index         int
	Language      string
	Title         string
	CodecName     string
	Profile       string
	SampleRate    string
	Channels      int
	ChannelLayout string
}

type VideoMetadata struct {
	Duration  float64
	Width     int
	Height    int
	MediaType string
	TimeBase  string
}

type ffprobeOutput struct {
	Streams []struct {
		Width     int    `json:"width"`
		Height    int    `json:"height"`
		CodecType string `json:"codec_type"`
		TimeBase  string `json:"time_base"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
}

type ffprobeAudioOutput struct {
	Streams []struct {
		Index         int    `json:"index"`
		CodecName     string `json:"codec_name"`
		Profile       string `json:"profile"`
		SampleRate    string `json:"sample_rate"`
		Channels      int    `json:"channels"`
		ChannelLayout string `json:"channel_layout"`
		Tags          struct {
			Language string `json:"language"`
			Title    string `json:"title"`
		} `json:"tags"`
	} `json:"streams"`
}

/* Gets video and audio metadata */
func Probe(ctx context.Context, inputPath string) (*VideoMetadata, []AudioMetadata, error) {
	cmd := exec.CommandContext(ctx, "ffprobe",
		"-v", "error",
		"-show_entries", "format=duration:stream=width,height,codec_type,time_base",
		"-select_streams", "v:0",
		"-of", "json",
		inputPath,
	)
	output, err := cmd.Output()
	if err != nil {
		return nil, nil, err
	}

	var data ffprobeOutput

	if err := json.Unmarshal(output, &data); err != nil {
		return nil, nil, fmt.Errorf("failed to unmarshal ffprobe output: %v", err)
	}

	if len(data.Streams) == 0 {
		return nil, nil, fmt.Errorf("no video stream found for %s", inputPath)
	}

	stream := data.Streams[0]
	if stream.Width <= 0 || stream.Height <= 0 {
		return nil, nil, fmt.Errorf("invalid video dimensions in %s", inputPath)
	}

	duration, err := strconv.ParseFloat(data.Format.Duration, 64)

	if err != nil {
		return nil, nil, fmt.Errorf("failed to parse duration: %v", err)
	}

	// Get Audio metadata
	cmd = exec.CommandContext(ctx, "ffprobe",
		"-v", "error",
		"-select_streams", "a",
		"-show_entries", "stream=index,codec_name,profile,sample_rate,channels,channel_layout:stream_tags=language,title",
		"-of", "json",
		inputPath,
	)

	output, err = cmd.Output()

	if err != nil {
		return nil, nil, fmt.Errorf("failed to probe audio streams: %v", err)
	}

	var audioOutput ffprobeAudioOutput

	if err = json.Unmarshal(output, &audioOutput); err != nil {
		return nil, nil, fmt.Errorf("failed to unmarshal ffprobe audio output: %v", err)
	}

	var audioMetadata []AudioMetadata

	for _, stream := range audioOutput.Streams {
		audioMetadata = append(audioMetadata, AudioMetadata{
			Index:         stream.Index,
			Title:         stream.Tags.Title,
			Language:      stream.Tags.Language,
			CodecName:     stream.CodecName,
			Profile:       stream.Profile,
			SampleRate:    stream.SampleRate,
			Channels:      stream.Channels,
			ChannelLayout: stream.ChannelLayout,
		})
	}

	return &VideoMetadata{
		Duration:  float64(duration),
		Width:     stream.Width,
		Height:    stream.Height,
		MediaType: stream.CodecType,
		TimeBase:  stream.TimeBase,
	}, audioMetadata, nil
}

type videoPacket struct {
	PTS   string `json:"pts_time"`
	Flags string `json:"flags"`
}

type probePacketsOutput struct {
	Packets []videoPacket `json:"packets"`
}

func ProbeKeyFrames(ctx context.Context, inputPath string) ([]float64, error) {
	start := time.Now()
	cmd := exec.CommandContext(ctx, "ffprobe",
		"-v", "error",
		"-select_streams", "v:0",
		"-show_packets",
		"-show_entries", "packet=pts_time,flags",
		"-of", "json",
		inputPath,
	)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("probe video packets: %w", err)
	}

	var decoded probePacketsOutput
	if err := json.Unmarshal(out, &decoded); err != nil {
		return nil, fmt.Errorf("decode video packets: %w", err)
	}

	frames, err := filterSplitKeyframes(decoded.Packets)
	if err != nil {
		return nil, err
	}
	slog.Info("Completed ProbeKeyFrames",
		"packets", len(decoded.Packets),
		"eligible_keyframes", len(frames),
		"duration", time.Since(start))
	return frames, nil
}

func filterSplitKeyframes(packets []videoPacket) ([]float64, error) {
	if len(packets) == 0 {
		return nil, fmt.Errorf("no video packets found")
	}

	var candidates []float64
	maxPTS := math.Inf(-1)
	totalKeyframes := 0

	for i, packet := range packets {
		pts, err := strconv.ParseFloat(packet.PTS, 64)
		if err != nil || math.IsNaN(pts) || math.IsInf(pts, 0) {
			return nil, fmt.Errorf("invalid video packet timestamp at index %d: %q", i, packet.PTS)
		}

		// A later packet would need to appear before or at this cut.
		for len(candidates) > 0 && pts <= candidates[len(candidates)-1] {
			candidates = candidates[:len(candidates)-1]
		}

		if strings.Contains(packet.Flags, "K") {
			totalKeyframes++
			if i > 0 && pts > maxPTS && !strings.Contains(packet.Flags, "D") {
				candidates = append(candidates, pts)
			}
		}
		maxPTS = math.Max(maxPTS, pts)
	}

	slog.Info("Filtered split keyframes",
		"total_keyframes", totalKeyframes,
		"eligible_keyframes", len(candidates))
	return candidates, nil
}

type probeChunkOutput struct {
	Format struct {
		StartTime string `json:"start_time"`
		Duration  string `json:"duration"`
	} `json:"format"`
}

func ProbeChunk(ctx context.Context, chunkPath string) (float64, float64, error) {
	cmd := exec.CommandContext(ctx, "ffprobe",
		"-v", "error",
		"-show_entries", "format=start_time,duration",
		"-of", "json",
		chunkPath,
	)
	out, err := cmd.Output()
	if err != nil {
		return 0, 0, err
	}

	var decodedOutput probeChunkOutput
	err = json.Unmarshal(out, &decodedOutput)
	if err != nil {
		return 0, 0, err
	}

	var startTime, duration float64
	startTime, err = strconv.ParseFloat(decodedOutput.Format.StartTime, 64)
	if err != nil {
		return 0, 0, err
	}

	duration, err = strconv.ParseFloat(decodedOutput.Format.Duration, 64)
	if err != nil {
		return 0, 0, err
	}

	return startTime, duration, nil
}
