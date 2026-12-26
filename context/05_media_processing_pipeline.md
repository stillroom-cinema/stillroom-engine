# Step 05: Media Processing Pipeline & HLS Transcoding (FFmpeg + FloCI SQS)

> Historical SQS processing pipeline. The current worker was redesigned in [Steps 14–19](README.md#2-durable-queue-and-launch-architecture), [Step 23](23_distributed_transcoding.md), and [Step 25](25_direct_hls_uploads_and_finalize_hardening.md).

## Important commands from SQS

- To delete any message from sqs use
  ```
      aws sqs delete-message --queue-url http://localhost:4566/000000000000/video-queue --receipt-handle <Recipient-handle>
  ```

## 1. Overview & Objective

You now have a **production-ready direct media upload service**:

- Control plane (Go API) and data plane (FloCI / S3) are completely decoupled.
- Multi-gigabyte videos stream straight to object storage without touching your Go server's RAM or CPU.
- Uploads are cryptographically authorized and verified with `HeadObject`.

Now we enter **Phase 5 — Media Processing Pipeline** and **Phase 10 — Asynchronous Processing** from [`idea.md`](../idea.md#L444-L535).

---

### Why Can't We Just Stream the Raw `.mp4`?

A raw `.mp4` file is **not how Netflix or YouTube streams video**:

1. **No Bandwidth Adaptation**: A user on a subway with a weak 4G connection will buffer constantly trying to download a 4GB 1080p file.
2. **Buffering Latency**: Standard MP4 requires downloading the entire file header (`moov` atom) before playback can even start.
3. **No Dynamic Switching**: If network conditions drop from WiFi to 3G, MP4 cannot switch to a lower bitrate on the fly.

### The Solution: Apple HLS (HTTP Live Streaming) & ABR

We transcode the single raw `.mp4` file into **Adaptive Bitrate (ABR)** streams packaged with **HLS**:

- The video is cut into tiny **6-second segments** (`segment_000.ts`, `segment_001.ts`, etc.).
- Multiple resolutions are generated: **360p**, **720p**, and **1080p**.
- A **`master.m3u8`** playlist directs the video player to dynamically switch resolutions depending on the user's current internet speed.

---

### Why Decouple with FloCI AWS SQS instead of In-Process Goroutines?

Transcoding video with FFmpeg is one of the most CPU- and memory-intensive operations in computing:

| Concern                       | In-Process Goroutine (Anti-Pattern)                                                                                     | FloCI SQS + Dedicated Worker (Production-Grade)                                                                                                                       |
| :---------------------------- | :---------------------------------------------------------------------------------------------------------------------- | :-------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **API Server Health**         | FFmpeg easily consumes 100% of all CPU cores. HTTP requests stall, health checks fail, and user API calls time out.     | The API server handles fast control-plane requests and stays light. Heavy transcoding runs on dedicated worker processes.                                             |
| **Fault Tolerance & Crashes** | If the API process restarts or crashes during a deployment, all in-progress goroutines are terminated and lost forever. | Jobs stay durable in FloCI SQS. Visibility timeouts ensure that if a worker crashes, another worker will retry the job. Dead-letter queues (DLQ) catch poisoned jobs. |
| **Scalability**               | You cannot scale the API and transcoder independently.                                                                  | You can run 2 API servers and scale up 5, 10, or 20 transcode workers horizontally based on queue depth.                                                              |

FloCI natively provides **AWS SQS** on port `4566`, so we can build a genuine production-grade message-driven architecture without needing external cloud accounts.

---

## 2. Storage Hierarchy in FloCI / S3

After processing, each video in your S3 bucket will have this clean layout:

```text
videos (Bucket)
│
├── raw/
│   └── {video_id}.mp4                   <-- Original raw upload
│
└── hls/{video_id}/
    ├── master.m3u8                      <-- Master playlist (links 360p, 720p, 1080p)
    ├── thumbnails/
    │   └── thumbnail.jpg                <-- Video preview image
    ├── 360p/
    │   ├── playlist.m3u8                <-- 360p resolution playlist
    │   ├── segment_000.ts               <-- 6-second video chunks
    │   ├── segment_001.ts
    │   └── ...
    ├── 720p/
    │   ├── playlist.m3u8
    │   └── segment_000.ts ...
    └── 1080p/
        ├── playlist.m3u8
        └── segment_000.ts ...
```

---

## 3. End-to-End Asynchronous Media Processing Flow

```mermaid
sequenceDiagram
    autonumber
    actor Client
    participant API as Go API<br/>(cmd/api)
    participant FloCI_SQS as FloCI SQS<br/>(Message Queue)
    participant Worker as Transcode Worker<br/>(cmd/worker)
    participant FloCI_S3 as FloCI S3<br/>(Object Storage)
    participant DB as PostgreSQL<br/>(Database)

    Client->>API: POST /v1/videos/{id}/upload-complete
    activate API
    API->>FloCI_S3: HeadObject(raw/{video_id}.mp4)
    FloCI_S3-->>API: 200 OK (File Exists)
    API->>DB: UPDATE videos SET status = 'queued'
    API->>FloCI_SQS: SendMessage({video_id, raw_key})
    API-->>Client: 202 Accepted {"status": "queued", "message": "upload confirmed, processing queued"}
    deactivate API

    Note over Worker,FloCI_SQS: Dedicated worker constantly polls SQS
    activate Worker
    Worker->>FloCI_SQS: ReceiveMessage()
    FloCI_SQS-->>Worker: Job payload {video_id, raw_key}
    Worker->>DB: UPDATE videos SET status = 'processing'
    Worker->>FloCI_S3: Download raw/{video_id}.mp4 to temp directory
    FloCI_S3-->>Worker: Raw MP4 bytes

    Worker->>Worker: 1. ffprobe: extract duration, resolution, codecs
    Worker->>Worker: 2. ffmpeg: generate thumbnail at 00:00:05
    Worker->>Worker: 3. ffmpeg: transcode & segment into 360p, 720p, 1080p HLS
    Worker->>Worker: 4. Generate master.m3u8 manifest

    Worker->>FloCI_S3: Upload all HLS files & thumbnails to hls/{video_id}/...
    FloCI_S3-->>Worker: Uploads complete

    Worker->>DB: UPDATE videos SET status = 'published', duration_seconds = D, thumbnail_url = T
    Worker->>FloCI_SQS: DeleteMessage(receipt_handle)
    Worker->>Worker: Cleanup local temp directory (os.RemoveAll)
    deactivate Worker
```

---

## 4. Key Media Engineering Concepts to Learn

### 1. Codecs (H.264 & AAC)

- **Video Codec**: `libx264` (H.264). Universally supported on all browsers, mobile devices, Smart TVs, and Safari/Chrome.
- **Audio Codec**: `aac`. Standard high-fidelity stereo compression.

### 2. Group of Pictures (GOP) & Keyframes

In adaptive streaming, switching between 360p and 720p must be seamless without screen tearing. To do this, **every rendition must have keyframes at the exact same second** (e.g. keyframe every 2 seconds: `-g 48 -keyint_min 48` for 24fps).

### 3. Segment Duration (`-hls_time 6`)

Each chunk is 6 seconds. Small chunks allow fast quality switching, while avoiding too many HTTP requests.

---

## 5. Local Setup: Installing FFmpeg

Verify that `ffmpeg` and `ffprobe` are available on your system:

```bash
# On macOS:
brew install ffmpeg

# Verify:
ffmpeg -version
ffprobe -version
```

---

## 6. Target Directory & File Plan

```text
cmd/
├── api/
│   └── main.go             # API entrypoint (producer: sends transcode jobs to SQS)
└── worker/
    └── main.go             # Dedicated worker entrypoint (consumer: pulls from SQS and transcodes)

internal/
├── media/
│   ├── ffmpeg.go           # Executes ffmpeg commands via exec.CommandContext
│   ├── probe.go            # Uses ffprobe to read metadata (duration, width, height)
│   └── hls.go              # Transcoding profiles (360p, 720p, 1080p) & manifest builder
├── queue/
│   ├── queue.go            # Queue interface (Producer & Consumer contracts)
│   └── sqs/
│       └── sqs.go          # AWS SQS implementation targeting FloCI (:4566)
├── storage/
│   ├── storage.go          # Storage interface
│   └── s3/
│       └── s3.go           # Add DownloadObject & UploadDirectory helpers
└── service/
    ├── media.go            # Media processing orchestrator: Download -> Probe -> Transcode -> Upload -> DB Update
    └── video.go            # Updated upload-complete: HeadObject -> Queue in SQS -> Return 202
```

---

## 7. Developer Implementation Checklist

1. [x] Install `ffmpeg` & `ffprobe` via Homebrew (`brew install ffmpeg`).
2. [x] Add `DownloadObject(ctx, key, localPath)` to `StorageRepository` in `internal/storage/s3/s3.go`.
3. [x] Add `UploadDirectory(ctx, localDir, s3Prefix)` to `StorageRepository` to recursively upload generated HLS files and thumbnails to FloCI S3.
4. [x] Build the Queue service (`internal/queue/sqs`) with `SendMessage`, `ReceiveMessages`, and `DeleteMessage` connecting to FloCI SQS (`http://localhost:4566`).
5. [x] Build `ffprobe` wrapper in `internal/media/probe.go` to extract video duration and dimensions.
6. [x] Build `ffmpeg` HLS transcoding & thumbnail commands in `internal/media/hls.go` and `internal/media/ffmpeg.go`.
7. [x] Build media transcode orchestrator in `internal/service/media.go`.
8. [x] Build the standalone worker binary in `cmd/worker/main.go` that loops over FloCI SQS messages and processes transcoding tasks.
9. [x] Update `POST /v1/videos/{id}/upload-complete` in the API to verify `HeadObject`, set status to `queued`, and enqueue the message into FloCI SQS.
10. [x] Verify end-to-end pipeline:
    - Upload video using presigned URL
    - Confirm upload via API
    - Watch worker pick up job from FloCI SQS
    - Inspect HLS directory structure in FloCI S3
    - Verify database status transitions (`queued` → `processing` → `published`)
    - Test HLS playback in browser / VLC player

---

## 8. Status: Complete ✅

The entire media processing pipeline, SQS worker, and multi-rendition HLS transcoding are fully functional and verified in FloCI S3 and VLC player!
