# Step 06: Playback & Streaming APIs (`GET /v1/videos/{id}/stream`) & Web Player

## 1. Overview & Objective

Now that the media worker transcodes raw videos into Adaptive Bitrate (ABR) HLS streams in FloCI S3, we enter **Phase 11 — Streaming Architecture** from [`idea.md`](../idea.md#L574-L617).

---

### The Fundamental Rule of Video Streaming Architecture

> **The application server must NEVER stream video chunks directly.**

```text
❌ ANTI-PATTERN (Go as Video Proxy):
Browser ──(Fetch 1080p chunks)──► Go Server ──(Fetch from S3)──► S3 / FloCI
(Each viewer consumes 5–10 Mbps of Go server bandwidth, exhausting TCP connections and memory)

✅ PRODUCTION ARCHITECTURE (Decoupled Playback):
1. Browser ──(GET /v1/videos/{id}/stream)──► Go API (Control Plane: Auth & Entitlement Check)
2. Browser ◄──(Returns master.m3u8 URL)────── Go API
3. Browser ──(Streams HLS chunks directly)──────────────────────────► Storage / CDN (Data Plane)
```

In this architecture:

- **Go API (Control Plane)** handles authentication, authorization, video status checks, and returns the playback manifest endpoint.
- **S3 / CDN (Data Plane)** directly serves the `master.m3u8` playlist and `.ts` media segments with zero load on the Go API.

---

## 2. The Playback Flow & Sequence Diagram

```mermaid
sequenceDiagram
    autonumber
    actor User as User / Web Player
    participant API as Go API (cmd/api)
    participant DB as PostgreSQL
    participant FloCI as FloCI S3 (:4566)

    User->>API: GET /v1/videos/{id}/stream (Bearer Token)
    activate API
    API->>API: Auth Middleware validates JWT & user ID
    API->>DB: Query video by ID
    DB-->>API: Video record (status, duration, title)

    alt Video not published
        API-->>User: 409 Conflict {"error": "video is still processing"}
    else Video published
        API->>API: Construct stream URL & metadata payload
        API-->>User: 200 OK (stream_url, thumbnail_url, duration, title)
    end
    deactivate API

    Note over User,FloCI: Web player streams directly from object storage
    User->>FloCI: GET /videos/hls/{id}/master.m3u8
    FloCI-->>User: master.m3u8 (links 360p, 720p, 1080p)
    User->>FloCI: GET /videos/hls/{id}/720p/playlist.m3u8
    FloCI-->>User: 720p playlist
    User->>FloCI: GET /videos/hls/{id}/720p/segment_000.ts
    FloCI-->>User: Video chunk bytes (playback begins!)
```

---

## 3. Storage CORS (Cross-Origin Resource Sharing)

When a web player running in a browser (e.g., `http://localhost:3000` or a local HTML page) fetches `.m3u8` playlists and `.ts` segments from FloCI (`http://localhost:4566`), the browser enforces **CORS**:

- If FloCI S3 does not send `Access-Control-Allow-Origin: *`, the browser blocks playback!
- We must configure CORS on the FloCI `videos` bucket allowing `GET` and `HEAD` requests.

---

## 4. Target API Design

### `GET /v1/videos/{id}/stream`

- **Authentication**: Required (`Authorization: Bearer <token>`)
- **Status Checks**:
  - If video not found $\rightarrow$ `404 Not Found`
  - If video status is `uploading` or `queued` or `processing` $\rightarrow$ `409 Conflict` (or `202 Accepted` with `"processing"`)
  - If status is `published` $\rightarrow$ `200 OK`

#### Response Payload:

```json
{
  "id": "24f0e45d-5005-4ac0-b001-44906bc27f77",
  "title": "Inception",
  "status": "published",
  "duration_seconds": 10,
  "stream_url": "http://localhost:4566/videos/hls/24f0e45d-5005-4ac0-b001-44906bc27f77/master.m3u8",
  "thumbnail_url": "http://localhost:4566/videos/hls/24f0e45d-5005-4ac0-b001-44906bc27f77/thumbnail.jpg"
}
```

---

## 5. Web Player Integration (Testing in Browser)

To truly experience Adaptive Bitrate streaming in Chrome / Firefox, standard HTML5 `<video>` tags require **`hls.js`** (since only Safari natively plays HLS):

A minimal, beautiful web player demo (`web/player.html`):

- Connects to your `GET /v1/videos/{id}/stream` API using the JWT token.
- Attaches the `stream_url` to `hls.js`.
- Shows a quality selector dropdown (Auto, 360p, 720p, 1080p).
- Displays live bitrate, buffer health, and current resolution.

---

## 6. Developer Implementation Checklist

1. [x] Configure CORS on FloCI S3 bucket for `GET` and `HEAD` requests.
2. [x] Define response types in `internal/types/video.go` (e.g. `StreamResponse`).
3. [x] Implement `GetStreamInfo(ctx, videoID)` in `internal/service/video.go`:
   - Fetch video record from repository.
   - Verify video status is `published`.
   - Construct absolute stream URL and thumbnail URL from AWS config / endpoint.
4. [x] Implement HTTP handler `GetStream` in `internal/handlers/video.go`.
5. [x] Register route `GET /v1/videos/{id}/stream` in `mux` with `authMiddleware`.
6. [x] Create a lightweight test HTML player (`web/index.html`) using `hls.js`.
7. [x] Verify live playback, adaptive resolution switching, and seek performance in Google Chrome / Safari!

---

## 7. What Comes After This?

- **Step 07 — Playback Tracking & Resume Progress (`watch_history` / `watch_progress`)**:
  - Heartbeat progress tracking API (`POST /v1/videos/{id}/progress`)
  - Resume playback timestamp on stream fetch
- **Step 08 — Redis Caching (Phase 7 in idea.md)**:
  - Cache catalog and hot stream metadata to protect PostgreSQL under high viewer concurrency.

---

## 8. Status: Complete ✅
The streaming endpoint `GET /v1/videos/{id}/stream` and HLS video playback in browser have been successfully implemented and verified!
