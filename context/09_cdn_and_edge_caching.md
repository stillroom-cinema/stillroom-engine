# Step 09: CDN & Edge Delivery with CloudFront (Phase 8)

> Historical CloudFront design. The later GCS and Cloudflare delivery architecture is in [Step 22](22_gcs_terraform_and_hardening_roadmap.md).

## 1. Overview & Objective

In **Step 06** and **Step 07**, we served HLS video streams directly from our object storage (S3 / FloCI):

```text
S3 / Object Storage ──> Client (Player)
```

While direct storage access works during early development, in a production streaming system (Netflix, Prime Video, YouTube), **direct object storage streaming cannot scale**:

1. **High Latency & Geographic Distance**: An S3 bucket resides in a single AWS region (e.g., `us-east-1`). A viewer in Tokyo or Frankfurt faces hundreds of milliseconds of round-trip latency fetching every single 2-to-6 second video segment.
2. **Object Storage Throughput Limits**: S3 has request rate limits (3,500 `PUT`/`POST`/`DELETE` and 5,500 `GET` requests per second per prefix). When thousands of viewers fetch segments simultaneously, the bucket prefix throttles.
3. **Egress Bandwidth Costs**: Direct S3 egress is significantly more expensive than CDN data transfer out (DTO).
4. **Origin Overload**: The object store acts as a single point of congestion.

In this step, we implement **Phase 8 — CDN** from [`idea.md`](../idea.md#L619-L649, #L1186-L1200):

```text
S3 (Origin) ──> CloudFront (Edge PoPs) ──> Client (Player)
```

---

## 2. Architecture: Edge Caching for Video Streaming

```mermaid
sequenceDiagram
    autonumber
    actor Player as Web / Mobile Player
    participant Edge as CloudFront Edge (PoP)
    participant S3 as S3 / FloCI Storage (Origin)
    participant API as Go API

    Note over Player,API: 1. Get playback stream URL
    Player->>API: GET /v1/videos/{id}/stream
    API-->>Player: 200 OK (stream_url: "https://cdn.example.com/hls/{id}/master.m3u8")

    Note over Player,Edge: 2. Request Master Playlist
    Player->>Edge: GET /hls/{id}/master.m3u8
    alt Edge Cache Hit
        Edge-->>Player: Return cached master.m3u8 (Low latency: ~10ms)
    else Edge Cache Miss
        Edge->>S3: Fetch /hls/{id}/master.m3u8
        S3-->>Edge: master.m3u8 bytes
        Edge-->>Player: Return master.m3u8 + Cache at Edge
    end

    Note over Player,Edge: 3. Request Variant Playlists & Segments
    Player->>Edge: GET /hls/{id}/720p/index.m3u8
    Player->>Edge: GET /hls/{id}/720p/segment_000.ts
    Edge-->>Player: Segments served directly from Edge cache (Cache Hit Ratio > 98%)
```

---

## 3. HLS Caching Dynamics: Manifests vs. Segments

Not all files in an HLS stream are created equal. Caching them requires different HTTP headers (`Cache-Control`):

| File Type                   | Extension                   | Characteristics                                                            | Caching Policy                                                | Rationale                                                           |
| :-------------------------- | :-------------------------- | :------------------------------------------------------------------------- | :------------------------------------------------------------ | :------------------------------------------------------------------ |
| **Video Segments**          | `.ts`, `.m4s`               | **Immutable**. Once encoded, a segment byte payload never changes.         | `Cache-Control: public, max-age=31536000, immutable` (1 year) | Can be cached at edge PoPs and browser cache indefinitely.          |
| **Thumbnails & Posters**    | `.jpg`, `.webp`             | **Immutable**. Static imagery generated during transcoding.                | `Cache-Control: public, max-age=2592000` (30 days)            | Highly cacheable, rarely changes.                                   |
| **VOD Playlists**           | `master.m3u8`, `index.m3u8` | **Static for VOD**. Once published, resolutions and track lists are fixed. | `Cache-Control: public, max-age=86400` (24 hours)             | Cachable, but allows occasional invalidation if stream URLs change. |
| **Live Playlists (Future)** | `live.m3u8`                 | **Highly Dynamic**. Appended with new segments every target duration.      | `Cache-Control: no-cache, no-store` or `max-age=1`            | Must always be fresh.                                               |

---

## 4. Origin Security: Origin Access Control (OAC)

In a secure streaming setup, **the S3 bucket should never be publicly accessible**.

```text
[Client] ──(Allowed)──> [CloudFront Distribution] ──(Signed OAC)──> [Private S3 Bucket]
   │
   └──(Blocked: 403 Forbidden)─────────────────────────────────────────> [Private S3 Bucket]
```

- **Origin Access Control (OAC)**: CloudFront signs its requests to S3 using AWS SigV4.
- The S3 Bucket Policy only allows reads (`s3:GetObject`) where `AWS:SourceArn` matches the specific CloudFront distribution ARN.
- This prevents users or scrapers from bypassing the CDN and racking up direct S3 egress bills.

---

---

## 5. Provisioning CloudFront in FloCI (CLI & cURL)

FloCI emulates the official AWS CloudFront REST API on `http://localhost:4566`. Below are both the **AWS CLI** and the direct **cURL** methods to create, list, and manage distributions.

### Method A: Using `aws` CLI

#### 1. Create a `distribution-config.json` file:

```json
{
  "CallerReference": "video-engine-v1",
  "Comment": "HLS Video Streaming Distribution",
  "Enabled": true,
  "Origins": {
    "Quantity": 1,
    "Items": [
      {
        "Id": "S3-videos-origin",
        "DomainName": "videos.s3.localhost:4566",
        "S3OriginConfig": {
          "OriginAccessIdentity": ""
        }
      }
    ]
  },
  "DefaultCacheBehavior": {
    "TargetOriginId": "S3-videos-origin",
    "ViewerProtocolPolicy": "allow-all",
    "AllowedMethods": {
      "Quantity": 2,
      "Items": ["GET", "HEAD"]
    },
    "MinTTL": 0,
    "DefaultTTL": 86400,
    "MaxTTL": 31536000,
    "ForwardedValues": {
      "QueryString": false,
      "Cookies": {
        "Forward": "none"
      }
    }
  }
}
```

#### 2. Create the Distribution:

```bash
aws cloudfront create-distribution \
  --endpoint-url http://localhost:4566 \
  --distribution-config file://distribution-config.json
```

#### 3. List Distributions:

```bash
aws cloudfront list-distributions --endpoint-url http://localhost:4566
```

#### 4. Get Distribution Details:

```bash
aws cloudfront get-distribution \
  --endpoint-url http://localhost:4566 \
  --id <DISTRIBUTION_ID>
```

#### 5. Delete a Distribution (2-Step AWS Lifecycle):

AWS requires distributions to be **disabled** before deletion:

1. Update `distribution-config.json` setting `"Enabled": false`.
2. Get the current ETag:
   ```bash
   ETAG=$(aws cloudfront get-distribution --endpoint-url http://localhost:4566 --id <ID> --query 'ETag' --output text)
   ```
3. Update to disabled:
   ```bash
   aws cloudfront update-distribution \
     --endpoint-url http://localhost:4566 \
     --id <ID> \
     --if-match $ETAG \
     --distribution-config file://distribution-config.json
   ```
4. Delete the disabled distribution:
   ```bash
   NEW_ETAG=$(aws cloudfront get-distribution --endpoint-url http://localhost:4566 --id <ID> --query 'ETag' --output text)
   aws cloudfront delete-distribution \
     --endpoint-url http://localhost:4566 \
     --id <ID> \
     --if-match $NEW_ETAG
   ```

---

### Method B: Using `curl` (Direct REST XML API)

If the `aws` CLI is not installed locally, you can call FloCI's REST API directly with `curl`:

#### 1. Create the Distribution:

```bash
curl -X POST http://localhost:4566/2020-05-31/distribution \
  -H "Content-Type: application/xml" \
  -d '<?xml version="1.0" encoding="UTF-8"?>
<DistributionConfig xmlns="http://cloudfront.amazonaws.com/doc/2020-05-31/">
  <CallerReference>video-engine-v1</CallerReference>
  <Origins>
    <Quantity>1</Quantity>
    <Items>
      <Origin>
        <Id>S3-videos</Id>
        <DomainName>videos.s3.localhost:4566</DomainName>
        <S3OriginConfig>
          <OriginAccessIdentity></OriginAccessIdentity>
        </S3OriginConfig>
      </Origin>
    </Items>
  </Origins>
  <DefaultCacheBehavior>
    <TargetOriginId>S3-videos</TargetOriginId>
    <ForwardedValues>
      <QueryString>false</QueryString>
      <Cookies>
        <Forward>none</Forward>
      </Cookies>
    </ForwardedValues>
    <ViewerProtocolPolicy>allow-all</ViewerProtocolPolicy>
    <MinTTL>0</MinTTL>
  </DefaultCacheBehavior>
  <Comment>HLS Video Streaming Distribution</Comment>
  <Enabled>true</Enabled>
</DistributionConfig>'
```

_FloCI responds with the created XML containing `<Id>` (e.g. `E4KU1LBT55UH81`) and `<DomainName>` (e.g. `E4KU1LBT55UH81.cloudfront.net`)._

#### 2. List All Distributions:

```bash
curl -s http://localhost:4566/2020-05-31/distribution
```

#### 3. Get Distribution Config & ETag:

```bash
# Get full distribution:
curl -s http://localhost:4566/2020-05-31/distribution/<DISTRIBUTION_ID>

# Get headers (including ETag):
curl -I http://localhost:4566/2020-05-31/distribution/<DISTRIBUTION_ID>
```

#### 4. Delete Distribution via cURL:

1. Disable it first (set `<Enabled>false</Enabled>`):
   ```bash
   curl -X PUT http://localhost:4566/2020-05-31/distribution/<DISTRIBUTION_ID>/config \
     -H "If-Match: <CURRENT_ETAG>" \
     -H "Content-Type: application/xml" \
     -d '<DistributionConfig ...><Enabled>false</Enabled>...</DistributionConfig>'
   ```
2. Delete with the new ETag:
   ```bash
   curl -X DELETE http://localhost:4566/2020-05-31/distribution/<DISTRIBUTION_ID> \
     -H "If-Match: <NEW_ETAG>"
   ```

---

### How to Test HLS Streaming Through the Local CloudFront Distribution

In local testing, you route requests to FloCI through CloudFront by passing the `Host` header matching the distribution's `DomainName`:

```bash
# Fetch HLS Master Playlist:
curl -i -H "Host: <DOMAIN_NAME>" \
  http://localhost:4566/hls/<VIDEO_ID>/master.m3u8

# Fetch a video segment (.ts):
curl -i -H "Host: <DOMAIN_NAME>" \
  http://localhost:4566/hls/<VIDEO_ID>/720p/segment_000.ts
```

> **Key Difference from Direct S3**:
> In Direct S3, the path requires the bucket name: `http://localhost:4566/videos/hls/...`
> In CloudFront, the S3 bucket is the origin root, so the path is clean: `http://<domain>/hls/...`

---

## 6. System Design Changes for Go Backend & Worker

### 1. Configuration & Base Stream URL

Instead of hardcoding LocalStack or S3 endpoints into database rows or API responses:

- Add `CDN_BASE_URL` to `.env` and `internal/config/config.go` (e.g., `https://d123456abcdef8.cloudfront.net` or `http://localhost:4566/videos` in local dev).
- Store **relative paths** in PostgreSQL (`hls/{id}/master.m3u8`, `hls/{id}/thumbnail.jpg`).
- Let `VideoService` or `StreamResponse` dynamically construct the full public playback URL by prefixing the relative path with `CDN_BASE_URL`.

### 2. Media Upload & Worker Transcoding Headers

When the worker (`cmd/worker/main.go` / `internal/media/media.go`) uploads `.m3u8`, `.ts`, and `.jpg` files to S3:

- Set appropriate `Cache-Control` metadata during `s3.PutObject`:
  - `.ts` files: `CacheControl: aws.String("public, max-age=31536000, immutable")`
  - `.m3u8` files: `CacheControl: aws.String("public, max-age=86400")`
  - `.jpg` files: `CacheControl: aws.String("public, max-age=2592000")`

---

## 7. Benchmarking & Key Metrics (from idea.md)

As outlined in [`idea.md` Section 12](../idea.md#L623-L648):

> _"Experiment with `S3 → Client` versus `S3 → CloudFront → Client`. Measure the differences."_

### Key Metrics to Measure:

1. **Time to First Frame (TTFF)**: Latency from player initiating playback to the first frame rendering.
2. **Cache Hit Ratio (CHR)**:
   $$\text{CHR} = \frac{\text{Edge Cache Hits}}{\text{Total Segment Requests}} \times 100\%$$
   A healthy VOD streaming platform targets $> 95\%$ CHR.
3. **Origin Offload**: Percentage of bandwidth served from Edge PoPs without touching S3.
4. **Latency comparison**:
   - Edge Cache HIT: $\sim 5 - 20\text{ ms}$
   - Origin Fetch (S3): $\sim 150 - 400\text{ ms}$

---

## 8. Developer Implementation Checklist

1. [x] Add `CDN_BASE_URL` to `.env.example`, `.env`, and `internal/config/config.go`.
2. [x] Update worker upload logic (`internal/storage/s3` / `internal/media/media.go`):
   - Attach `Cache-Control` headers when uploading `.ts` segments, playlists, and thumbnails.
3. [x] Update `GetStreamInfo`, `GetVideos`, and `GetVideoByID` to format public URLs using `CDN_BASE_URL` with nil-safety checks.
4. [x] Provision CloudFront distribution via CLI or cURL.
5. [x] Verify Edge Caching headers with `curl -I`:
   - Inspected `Cache-Control`, `Content-Type`, and response times for manifests and `.ts` chunks.
6. [x] Verified decoupled relative paths in PostgreSQL and dynamic CDN URL resolution.

---

## 9. Status: Complete ✅

CDN edge delivery architecture (Phase 8 in `idea.md`) is fully implemented and verified:
- Worker attaches immutable caching headers (`max-age=31536000, immutable`) for `.ts` segments and 24h for playlists.
- PostgreSQL stores clean relative paths, decoupling the database from CDN domain changes.
- Go API dynamically resolves public playback URLs using `CDN_BASE_URL`.
- CloudFront distribution configured and tested.

---

## 10. What Comes After This?

- **Step 10 — AWS Production Deployment (Phase 9 in idea.md)**:
  - Containerizing Go API and FFmpeg Worker for AWS ECS / Fargate.
  - Moving PostgreSQL to Amazon RDS and Redis to Amazon ElastiCache.
  - Setting up IAM Execution Roles, SQS policies, and Secrets Manager.

