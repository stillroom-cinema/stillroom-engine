# Step 07: Playback Tracking & Resume Progress (`watch_progress`)

## 1. Overview & Objective

In **Step 06**, we enabled HLS playback through `GET /v1/videos/{id}/stream`. However, in any modern streaming platform (Netflix, Prime Video, YouTube), viewers expect:

1. **Resume Playback**: Picking up exactly where they stopped across devices and browser refreshes.
2. **Continue Watching**: A carousel on the homepage showing partially watched videos.
3. **Completion Tracking**: Marking a video finished once the viewer reaches ~90–95% duration.

This brings us to completing the remaining goals of **Phase 6 — Streaming** from [`idea.md`](../idea.md#L1151-L1166):

- **Playback tracking**
- **Resume playback**

---

## 2. Architecture & Data Flow

```mermaid
sequenceDiagram
    autonumber
    actor User as User / Web Player
    participant API as Go API (cmd/api)
    participant DB as PostgreSQL

    Note over User,API: 1. Stream start with resume position
    User->>API: GET /v1/videos/{id}/stream (Bearer Token)
    API->>DB: Query video + user's watch_progress
    DB-->>API: Video record + progress_seconds (e.g., 142s)
    API-->>User: 200 OK (stream_url, progress_seconds: 142)

    Note over User: Player seeks to 142s and begins playback

    Note over User,API: 2. Periodic Progress Heartbeats (every 5–10s or on pause)
    loop While playing
        User->>API: POST /v1/videos/{id}/progress {"progress_seconds": 152}
        API->>DB: UPSERT watch_progress (user_id, video_id, 152, updated_at)
        API-->>User: 200 OK
    end
```

---

## 3. Database Design

We need a dedicated table to track user playback state.

### `watch_progress`

```sql
CREATE TABLE watch_progress (
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    video_id UUID NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    progress_seconds INT NOT NULL DEFAULT 0,
    completed BOOLEAN NOT NULL DEFAULT FALSE,
    updated_at TIMESTAMP NOT NULL DEFAULT NOW(),
    PRIMARY KEY (user_id, video_id)
);

CREATE INDEX idx_watch_progress_user ON watch_progress(user_id, updated_at DESC);
```

### Key Considerations:

1. **Composite Primary Key `(user_id, video_id)`**: Ensures each user has at most one progress entry per video.
2. **UPSERT Pattern**: High frequency updates must use `ON CONFLICT (user_id, video_id) DO UPDATE SET ...` to avoid lock contention or duplicate rows.
3. **Completion Rule**: If `progress_seconds >= video.duration_seconds * 0.95`, set `completed = TRUE`.
4. **Index on `(user_id, updated_at DESC)`**: Optimizes fetching the user's "Continue Watching" list.

---

## 4. API Endpoints

### 1. `POST /v1/videos/{id}/progress`

- **Authentication**: Required (`Bearer <token>`).
- **Request Body**:
  ```json
  {
    "progress_seconds": 142
  }
  ```
- **Logic**:
  - Validate `progress_seconds >= 0`.
  - Fetch video duration to verify bounds and compute `completed` flag.
  - Upsert record into `watch_progress` with `last_watched_at = NOW()`.
- **Response**: `200 OK`
  ```json
  {
    "video_id": "24f0e45d-5005-4ac0-b001-44906bc27f77",
    "progress_seconds": 142,
    "completed": false
  }
  ```

---

### 2. Update `GET /v1/videos/{id}/stream`

Enhance the existing stream endpoint to return the authenticated user's saved progress:

```json
{
  "id": "24f0e45d-5005-4ac0-b001-44906bc27f77",
  "title": "Inception",
  "status": "published",
  "duration_seconds": 148,
  "progress_seconds": 142,
  "stream_url": "http://localhost:4566/videos/hls/24f0e45d-5005-4ac0-b001-44906bc27f77/master.m3u8",
  "thumbnail_url": "http://localhost:4566/videos/hls/24f0e45d-5005-4ac0-b001-44906bc27f77/thumbnail.jpg"
}
```

- If the user hasn't watched this video yet, `progress_seconds` defaults to `0`.

---

### 3. (Bonus) `GET /v1/videos/continue-watching`

- **Authentication**: Required.
- Returns list of videos where `completed = false` and `progress_seconds > 10`, sorted by `updated_at DESC LIMIT 10`.

---

## 5. Developer Implementation Checklist

1. [x] Create migration `migrations/000006_create_watch_progress.up.sql` and `down.sql`.
2. [x] Define types in `internal/types/watch.go` (e.g. `WatchProgress`, `UpdateProgressRequest`).
3. [x] Implement database repository methods in `internal/repository/postgres/watch_repo.go`:
   - `UpsertWatchProgress(ctx, userID, videoID, progressSeconds, completed)`
   - `GetWatchProgress(ctx, userID, videoID)`
4. [x] Wire up service logic in `internal/service/video.go`:
   - Update `GetStreamInfo` to accept `userID` and attach `progress_seconds`.
   - Add `UpdateProgress(ctx, userID, videoID, progressSeconds)`.
5. [x] Implement handler and register route `POST /v1/videos/{id}/progress` with `authMiddleware`.
6. [x] Verify end-to-end:
   - Play video and send progress update.
   - Refresh or call `GET /v1/videos/{id}/stream` to confirm progress is persisted and returned.

---

## 6. What Comes After This?

- **Step 08 — Redis Caching (Phase 7 in idea.md)**:
  - Add Redis container to `docker-compose.yml`
  - Implement Cache-Aside pattern for catalog APIs (`GET /v1/videos`, `GET /v1/videos/{id}`)
  - Cache TTLs, invalidation on new video published, and cache stampede protection.

---

## 7. Status: Complete ✅
Playback tracking via `POST /v1/videos/{id}/progress` and resume position injection via `GET /v1/videos/{id}/stream` are verified and fully implemented!
