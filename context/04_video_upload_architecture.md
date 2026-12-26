# Step 04: Video Upload Architecture & S3 Storage Abstraction (FloCI)

> Original single-upload design. [Step 12](12_multipart_upload_architecture.md) added multipart uploads; [Step 16](16_api_durable_job_creation_and_dispatcher.md) changed post-upload dispatch.

## 1. Overview & Objective

Now that the video catalog metadata is functioning, we have implemented **Phase 3 — Video Upload Architecture** from [`idea.md`](../idea.md#L401-L442).

### The Golden Rule of Media Uploads: Control Plane vs. Data Plane
> Large video files (500MB – 10GB+) must **never** be routed through the Go application server.

```text
❌ BAD ARCHITECTURE (Go Proxy):
Browser ──(Upload 4GB video)──► Go API ──(Stream 4GB)──► S3 / FloCI
(Ties up Go memory, worker threads, and connection pool for minutes)

✅ PRODUCTION ARCHITECTURE (Presigned URLs):
1. Browser ──(Request upload URL)──► Go API (Control Plane)
2. Browser ◄──(Returns Presigned URL)── Go API
3. Browser ──(Direct PUT 4GB)───────────────────────────► FloCI / S3 (Data Plane)
4. Browser ──(Notify upload complete)─► Go API (Control Plane)
```

### Objectives
1. [x] Add **FloCI** (`floci/floci:latest`) to `docker-compose.yml` as our local AWS emulator (drop-in S3-compatible service on port `4566`).
2. [x] Build a storage abstraction interface ([`internal/storage`](../internal/storage)) using the official AWS Go SDK v2 (`aws-sdk-go-v2`).
3. [x] Implement `POST /v1/videos/{id}/upload-url` to generate secure, time-limited presigned PUT URLs.
4. [x] Implement `POST /v1/videos/{id}/upload-complete` to verify the object exists in FloCI S3 via `HeadObject` and transition video metadata.

---

## 2. End-to-End Architectural Flow

```mermaid
sequenceDiagram
    autonumber
    actor Client
    participant API as Go API<br/>(internal/handlers)
    participant Storage as StorageService<br/>(internal/storage/s3)
    participant DB as PostgreSQL<br/>(Database)
    participant FloCI as FloCI S3<br/>(Local AWS Emulator)

    Client->>API: POST /v1/videos/{id}/upload-url (Auth Bearer)
    activate API
    API->>DB: Verify video exists & status is not published
    API->>Storage: GetPreSignedUrl(key, expiry=1h)
    Storage-->>API: Presigned PUT URL (http://localhost:4566/videos/{id}?X-Amz-Signature=...)
    API-->>Client: 200 OK {"url": "..."}
    deactivate API

    Note over Client,FloCI: Client uploads file directly to FloCI
    Client->>FloCI: PUT /videos/{id} (Raw Video Stream)
    activate FloCI
    FloCI-->>Client: 200 OK
    deactivate FloCI

    Client->>API: POST /v1/videos/{id}/upload-complete
    activate API
    API->>Storage: CheckObjectExists(key)
    Storage->>FloCI: HeadObject(key)
    FloCI-->>Storage: 200 OK (ContentLength, ContentType)
    API->>DB: UPDATE videos SET status='queued', raw_file_key=key, file_size_bytes=size
    API->>FloCI: SendMessage(video_id) to FloCI SQS
    API-->>Client: 202 Accepted {"message": "upload confirmed, processing queued"}
    deactivate API
```

---

## 3. Key Engineering Learnings & Gotchas

### 1. S3 Keys Never Use Leading Slashes
In object storage:
- `path := fmt.Sprintf("/%s", id)` creates key `"/e79bdee6..."` (literal leading slash).
- `key := fmt.Sprintf("%s", id)` creates key `"e79bdee6..."`.
- S3 treats these as **two completely different files**. Always use clean keys without leading slashes in both the upload presigner and the existence checker.

### 2. AWS SDK v2 Path-Style Addressing
By default, AWS SDK assumes virtual-hosted style: `http://<bucket>.localhost:4566/<key>`.
For local emulators (FloCI / LocalStack / MinIO), **`UsePathStyle: true`** is mandatory so URLs resolve cleanly to `http://localhost:4566/<bucket>/<key>`.

### 3. Presign PutObject vs GetObject
- Uploads use `PresignPutObject` (client sends HTTP `PUT`).
- Downloads/streaming use `PresignGetObject` (client sends HTTP `GET`).
- If signed headers include `content-type`, clients **must** provide the matching `Content-Type` header on upload, or S3 rejects it with `SignatureDoesNotMatch`.

---

## 4. Developer Implementation Checklist

1. [x] Add `floci` service to `docker-compose.yml` and run `docker compose up -d floci`.
2. [x] Create bucket `videos` in FloCI.
3. [x] Create migration `000004_add_video_upload_fields` (`raw_file_key`, `file_size_bytes`) and run `make migrate-up`.
4. [x] Install AWS Go SDK v2 packages.
5. [x] Update [`internal/config/config.go`](../internal/config/config.go) to load S3 environment variables.
6. [x] Define storage repository interface in `internal/storage/storage.go`.
7. [x] Implement S3 storage in `internal/storage/s3/s3.go` (with `PresignClient` and `HeadObject`).
8. [x] Update `VideoRepository` with `GetUploadUrl` and `UpdateVideoStatus`.
9. [x] Implement service and handlers for `POST /v1/videos/{id}/upload-url` and `POST /v1/videos/{id}/upload-complete`.
10. [x] Verify direct file upload and database update end-to-end.

---

## 5. Status: Complete ✅
Direct S3 upload architecture and metadata persistence verified. The system is ready for **Phase 4: Media Processing Pipeline (FFmpeg & HLS Transcoding)**.
