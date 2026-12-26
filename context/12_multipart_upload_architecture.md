# Step 12: Resilient S3 Multipart Upload Architecture

> Original multipart design. Current storage and dispatch changes are in [Step 16](16_api_durable_job_creation_and_dispatcher.md) and [Step 22](22_gcs_terraform_and_hardening_roadmap.md).

## 1. Overview & Objective

In **Step 04**, we implemented single-PUT presigned URL uploads (`POST /v1/videos/{id}/upload-url`). While this works for short clips and test files (< 100MB), it breaks down severely for full-length movies (1GB – 50GB+):

1. **Network Fragility**: If a 10GB single-PUT upload disconnects at 99%, the client must restart from byte 0.
2. **S3 Single PUT Limit**: S3 limits a single standard PUT request to 5GB max.
3. **No Parallelism**: Single-PUT transfers cannot saturate client bandwidth using concurrent connections.
4. **Browser Memory Exhaustion**: Loading multi-gigabyte files into a single streaming buffer in the browser can cause browser tab crashes.

To support high-throughput, fault-tolerant movie uploads, we implement **S3 Multipart Uploads** with direct client-to-storage transfer (Control Plane vs. Data Plane separation).

```text
Control Plane (Go API):
- Coordinates upload lifecycle (Initiate, Generate Part URLs, Complete, Abort).
- Stores session metadata & part ETags in a dedicated `video_uploads` table.
- Does NOT touch or proxy raw video payload bytes.

Data Plane (Client ──► FloCI / S3):
- Chunks video into 5MB – 25MB parts in the browser/client.
- Uploads multiple parts in parallel directly to S3 via presigned UploadPart URLs.
- Re-transmits only failed parts on transient connection drops.
```

### Objectives

1. [x] Create a new PostgreSQL migration adding the `video_uploads` table (keeping the `videos` catalog table clean).
2. [ ] Extend `internal/storage` with S3 Multipart operations:
   - `InitiateMultipartUpload(ctx, key, contentType) (uploadID, error)`
   - `GetPresignedUploadPartURL(ctx, key, uploadID, partNumber, expiry) (url, error)`
   - `CompleteMultipartUpload(ctx, key, uploadID, parts []CompletedPart) error`
   - `AbortMultipartUpload(ctx, key, uploadID) error`
3. [ ] Define data models and types for multipart upload initiation, parts signing, and completion.
4. [ ] Implement multipart upload repository & service layers with state validation.
5. [ ] Expose REST API routes under `/v1/videos/{id}/upload/*`.
6. [ ] Ensure idempotency, timeout handling, and abort cleanup for abandoned uploads.

---

## 2. Architectural Decision: Dedicated `video_uploads` Table vs. Extending `videos`

### Decision: **Dedicated `video_uploads` Table**

| Consideration             | Dedicated `video_uploads` Table (Selected)                                                                                         | Extending `videos` Table                                                |
| ------------------------- | ---------------------------------------------------------------------------------------------------------------------------------- | ----------------------------------------------------------------------- |
| **Domain Lifecycle**      | Separates transient operational state from persistent catalog metadata.                                                            | Pollutes catalog table with columns useless after upload finishes.      |
| **Retries & Re-uploads**  | Failed or aborted sessions are archived/marked failed; new attempt creates a clean row.                                            | Overwrites or nullifies fields on retry; risks wiping valid metadata.   |
| **Status Collision**      | Upload status (`initiated`, `uploading`, `completed`, `aborted`) is distinct from catalog status (`draft`, `queued`, `published`). | Forces clunky multi-status columns or ambiguous state machines.         |
| **Schema Cleanliness**    | Keeps `videos` lean. Once uploaded, no zombie columns (`part_size`, `total_parts`, `upload_id`).                                   | Adds 6+ nullable columns to high-frequency catalog queries.             |
| **Concurrency & Locking** | Part confirmations and state transitions don't row-lock catalog reads.                                                             | Catalog edits and upload webhooks/checks contend for the same row lock. |

---

## 3. End-to-End Multipart Upload Flow

```mermaid
sequenceDiagram
    autonumber
    actor Client
    participant API as Go API Server<br/>(Control Plane)
    participant DB as PostgreSQL<br/>(video_uploads)
    participant S3 as S3 / FloCI<br/>(Data Plane)

    %% 1. Initiate
    Note over Client,S3: 1. Initiate Session
    Client->>API: POST /v1/videos/{id}/upload/initiate {file_size, part_size}
    activate API
    API->>API: Calculate total_parts (e.g. 10GB / 10MB = 1000 parts)
    API->>S3: CreateMultipartUpload(Bucket, Key)
    S3-->>API: upload_id ("abc123xyz")
    API->>DB: INSERT INTO video_uploads (video_id, upload_id, part_size, total_parts, status='initiated')
    API-->>Client: 201 Created {upload_id, part_size, total_parts}
    deactivate API

    %% 2. Fetch Part URLs & Upload
    Note over Client,S3: 2. Parallel Part Uploads
    Client->>API: POST /v1/videos/{id}/upload/part-urls {upload_id, parts: [1, 2, 3...]}
    activate API
    API->>S3: PresignUploadPart(partNumber, upload_id) for each part
    API-->>Client: 200 OK {parts: [{part_number: 1, url: "..."}, ...]}
    deactivate API

    par Uploading Parts Directly to S3
        Client->>S3: PUT part 1 (Binary Chunk)
        S3-->>Client: 200 OK (ETag: "etag-1")
    and
        Client->>S3: PUT part 2 (Binary Chunk)
        S3-->>Client: 200 OK (ETag: "etag-2")
    end

    %% 3. Complete
    Note over Client,S3: 3. Complete Multipart Upload
    Client->>API: POST /v1/videos/{id}/upload/complete {upload_id, parts: [{part_number: 1, etag: "..."}, ...]}
    activate API
    API->>DB: Validate upload_id matches video_id and status='initiated'
    API->>S3: CompleteMultipartUpload(Bucket, Key, upload_id, completedParts)
    S3-->>API: 200 OK (S3 assembles final object)
    API->>DB: UPDATE video_uploads SET status='completed'
    API->>DB: UPDATE videos SET raw_file_key=key, file_size_bytes=size, status='queued'
    API->>API: Enqueue video_id to SQS for transcoding worker
    API-->>Client: 200 OK {message: "upload completed and queued for processing"}
    deactivate API

    %% 4. Abort (Optional on Failure)
    opt Client cancels or upload fails permanently
        Client->>API: POST /v1/videos/{id}/upload/abort {upload_id}
        activate API
        API->>S3: AbortMultipartUpload(Bucket, Key, upload_id)
        API->>DB: UPDATE video_uploads SET status='aborted'
        API-->>Client: 200 OK {message: "upload aborted"}
        deactivate API
    end
```

---

## 4. Database Schema Migration

### `migrations/000007_create_video_uploads.up.sql`

```sql
CREATE TYPE upload_session_status AS ENUM (
    'initiated',
    'completed',
    'aborted',
    'expired'
);

CREATE TABLE video_uploads (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    video_id UUID NOT NULL REFERENCES videos(id) ON DELETE CASCADE,
    upload_id VARCHAR(255) NOT NULL UNIQUE,
    storage_key VARCHAR(255) NOT NULL,
    file_size_bytes BIGINT NOT NULL,
    part_size_bytes BIGINT NOT NULL,
    total_parts INT NOT NULL,
    status upload_session_status NOT NULL DEFAULT 'initiated',
    parts_data JSONB DEFAULT '[]'::jsonb,
    expires_at TIMESTAMP WITH TIME ZONE NOT NULL,
    created_at TIMESTAMP WITH TIME ZONE DEFAULT NOW(),
    updated_at TIMESTAMP WITH TIME ZONE DEFAULT NOW()
);

CREATE INDEX idx_video_uploads_video_id ON video_uploads(video_id);
CREATE INDEX idx_video_uploads_upload_id ON video_uploads(upload_id);
CREATE INDEX idx_video_uploads_status ON video_uploads(status);
```

### `migrations/000007_create_video_uploads.down.sql`

```sql
DROP TABLE IF EXISTS video_uploads;
DROP TYPE IF EXISTS upload_session_status;
```

---

## 5. REST API Specifications

### 1. Initiate Multipart Upload

- **Route**: `POST /v1/videos/{id}/upload/initiate`
- **Auth**: Protected (Bearer Token)
- **Request Body**:
  ```json
  {
    "file_size_bytes": 5242880000,
    "part_size_bytes": 10485760
  }
  ```
  _(Note: Part size must be ≥ 5MB per S3 specifications, except for the final part)_
- **Response** (`201 Created`):
  ```json
  {
    "upload_id": "abc123-s3-upload-id",
    "key": "raw/videos/3fa85f64-5717-4562-b3fc-2c963f66afa6/movie.mp4",
    "part_size_bytes": 10485760,
    "total_parts": 500,
    "expires_at": "2026-11-04T20:00:00Z"
  }
  ```

### 2. Batch Get Presigned Part URLs

- **Route**: `POST /v1/videos/{id}/upload/part-urls`
- **Auth**: Protected (Bearer Token)
- **Request Body**:
  ```json
  {
    "upload_id": "abc123-s3-upload-id",
    "part_numbers": [1, 2, 3, 4, 5]
  }
  ```
- **Response** (`200 OK`):
  ```json
  {
    "parts": [
      {
        "part_number": 1,
        "url": "http://localhost:4566/my-bucket/raw/...?partNumber=1&uploadId=abc123..."
      },
      {
        "part_number": 2,
        "url": "http://localhost:4566/my-bucket/raw/...?partNumber=2&uploadId=abc123..."
      }
    ]
  }
  ```

### 3. Complete Multipart Upload

- **Route**: `POST /v1/videos/{id}/upload/complete`
- **Auth**: Protected (Bearer Token)
- **Request Body**:
  ```json
  {
    "upload_id": "abc123-s3-upload-id",
    "parts": [
      { "part_number": 1, "etag": "\"d8c2e...\"" },
      { "part_number": 2, "etag": "\"c3b1a...\"" }
    ]
  }
  ```
- **Response** (`200 OK`):
  ```json
  {
    "message": "Multipart upload completed successfully",
    "video_id": "3fa85f64-5717-4562-b3fc-2c963f66afa6",
    "status": "queued"
  }
  ```

### 4. Abort Multipart Upload

- **Route**: `POST /v1/videos/{id}/upload/abort`
- **Auth**: Protected (Bearer Token)
- **Request Body**:
  ```json
  {
    "upload_id": "abc123-s3-upload-id"
  }
  ```
- **Response** (`200 OK`):
  ```json
  {
    "message": "Upload session aborted and S3 parts purged"
  }
  ```

---

## 6. Implementation Checklist

### Phase A: Database & Domain Models

- [ ] Write SQL migration `000007_create_video_uploads.up.sql` and `down.sql`.
- [ ] Define Go domain types in `internal/types/upload.go`:
  - `VideoUploadSession` struct
  - `InitiateMultipartUploadReq` and `InitiateMultipartUploadRes`
  - `GetPartUrlsReq`, `PartUrlItem`, and `GetPartUrlsRes`
  - `CompleteMultipartUploadReq`, `CompletedPartItem`
  - `AbortMultipartUploadReq`
- [ ] Add constants for Min Part Size (`5MB = 5 * 1024 * 1024 bytes`) and Default Expiry.

### Phase B: S3 Storage Abstraction Extensions

- [ ] Extend `internal/storage/storage.go` with multipart methods:
  - `InitiateMultipartUpload(ctx context.Context, key string, contentType string) (string, error)`
  - `PresignUploadPart(ctx context.Context, key string, uploadID string, partNumber int32, expiry time.Duration) (string, error)`
  - `CompleteMultipartUpload(ctx context.Context, key string, uploadID string, parts []types.CompletedPartItem) error`
  - `AbortMultipartUpload(ctx context.Context, key string, uploadID string) error`
- [ ] Implement the methods in `internal/storage/s3/s3.go` using AWS SDK v2 `s3.Client` and `s3.PresignClient`.

### Phase C: Repository Layer

- [ ] Add `UploadRepository` interface in `internal/repository/repository.go`:
  - `CreateUploadSession(ctx, session *types.VideoUploadSession) error`
  - `GetUploadSessionByUploadID(ctx, uploadID string) (*types.VideoUploadSession, error)`
  - `GetActiveSessionByVideoID(ctx, videoID string) (*types.VideoUploadSession, error)`
  - `UpdateUploadSessionStatus(ctx, uploadID string, status types.UploadStatus, partsData []byte) error`
- [ ] Implement `internal/repository/postgres/upload_repo.go` with SQL queries.

### Phase D: Service Layer & Business Logic

- [ ] Implement multipart upload orchestration in `internal/service/video_upload.go`:
  - Enforce minimum 5MB part size rules.
  - Reject initiation if video does not exist or is already published.
  - Abort or mark previous pending session as aborted if re-initiated.
  - On `Complete`: verify all parts are present, trigger `storage.CompleteMultipartUpload`, update DB status to `completed`, set `videos.status = 'queued'`, and dispatch message to SQS queue.
  - On `Abort`: call S3 abort API and update DB status to `aborted`.

### Phase E: HTTP Handlers & Routes

- [ ] Create `internal/handlers/video_upload.go`.
- [ ] Register endpoints in `internal/handlers/routes.go`:
  - `POST /v1/videos/{id}/upload/initiate`
  - `POST /v1/videos/{id}/upload/part-urls`
  - `POST /v1/videos/{id}/upload/complete`
  - `POST /v1/videos/{id}/upload/abort`
- [ ] Wire authentication middleware to protect all upload routes.

### Phase F: Verification & Testing

- [ ] Run database migration: `migrate -path migrations -database ... up`.
- [ ] Test upload initiation with FloCI S3.
- [ ] Generate presigned URLs for parts and upload simulated chunks with `curl`.
- [ ] Call `complete` and verify S3 object integrity (`CheckObjectExists`) and worker queue dispatch.
- [ ] Test abort cleanup ensuring abandoned parts do not incur orphaned storage in FloCI/S3.
