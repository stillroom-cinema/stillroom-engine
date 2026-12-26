# Step 08: Redis Caching & Catalog Performance (Phase 7)

## 1. Overview & Objective

In a production streaming platform like Netflix, the **Catalog Browsing APIs** (`GET /v1/videos`, `GET /v1/videos/{id}`) receive vastly more read traffic than write traffic (often 99% reads vs. 1% writes).

Hitting PostgreSQL on every home screen render or catalog scroll:

- Exhausts the database connection pool (`max_connections`).
- Wastes database CPU on identical queries (`JSON_AGG`, `LEFT JOIN` genres).
- Increases latency for viewers browsing the catalog.

In this step, we enter **Phase 7 — Caching** from [`idea.md`](../idea.md#L651-L678, #L1168-L1184). We will introduce **Redis** as a distributed, in-memory cache using the **Cache-Aside Pattern**.

---

## 2. The Cache-Aside Pattern (Lazy Loading)

```mermaid
sequenceDiagram
    autonumber
    actor Client as User / Browser
    participant API as Go API
    participant Redis as Redis Cache (:6379)
    participant DB as PostgreSQL

    Client->>API: GET /v1/videos/{id}
    activate API
    API->>Redis: GET "video:{id}"
    activate Redis

    alt Cache HIT
        Redis-->>API: Cached JSON bytes
        deactivate Redis
        API-->>Client: 200 OK (Sub-millisecond response!)
    else Cache MISS
        Redis-->>API: (nil / key not found)
        API->>DB: Query video + genres from PostgreSQL
        activate DB
        DB-->>API: Video record
        deactivate DB

        API->>Redis: SETEX "video:{id}" 300 (Cached JSON with 5m TTL)
        API-->>Client: 200 OK
    end
    deactivate API
```

---

## 3. Cache Invalidation Strategy

A cache without an invalidation strategy serves stale data forever.

### Strategies to implement:

1. **Time-To-Live (TTL)**:
   - Every cached key must have an expiration (e.g. 5–15 minutes). This prevents stale data from staying permanently if invalidation fails.
2. **Explicit Event Invalidation**:
   - When a video is updated, published, or created $\rightarrow$ `DEL "video:{id}"` and `DEL "videos:catalog"`.
   - When a new video is published by the worker $\rightarrow$ invalidate `"videos:catalog"`.

---

## 4. Key Design & Namespace Conventions

Use clean, hierarchical colon-separated keys:

- Single video: `video:{video_id}` (e.g., `video:24f0e45d-5005-4ac0-b001-44906bc27f77`)
- Full catalog list: `videos:catalog`
- Genre list: `genres:all`

---

## 5. Failure Mode & Resilience: Cache Stampede & Cache Penetration

### 1. Redis Failure / Degradation:

If Redis goes down, **the API must not crash**.

- If Redis returns an error, the API should log the error and gracefully fall back to PostgreSQL (Fail-open).

### 2. Cache Stampede (Thundering Herd):

When a popular video key expires, hundreds of concurrent requests might simultaneously miss the cache and overwhelm PostgreSQL.

- Setting randomized TTLs (jitter, e.g., 5 min ± 30s) prevents mass simultaneous expirations.

---

## 6. Developer Implementation Checklist

1. [x] Add Redis service to `docker-compose.yml` (`image: redis:7-alpine`, port `6379:6379`).
2. [x] Add `REDIS_URL` or `REDIS_ADDR` to `.env` and `internal/config/config.go`.
3. [x] Install the official Go Redis client:
   ```bash
   go get github.com/redis/go-redis/v9
   ```
4. [x] Create Redis client wrapper in `internal/cache/redis/redis.go` with interface in `internal/cache/cache.go`:
   - `Get(ctx, key, data)`
   - `Set(ctx, key, value, ttl)`
   - `Delete(ctx, key)`
5. [x] Implement generic `cache.GetOrSet[T]` helper with:
   - Cache hit return
   - Fail-open fallback when Redis encounters network errors
   - Automatic background cache population on misses
   - TTL with jitter
6. [x] Integrate caching into `VideoService` (`internal/service/video.go`):
   - Cache `GetGenres` (`genres:all`, 24h TTL).
   - Cache `GetVideos` (`videos:catalog`, 24h TTL).
   - Cache `GetVideoByID` with clean key helper `constants.VideoKey(id)` (1h TTL).
   - Invalidate cache when genres and videos are created.
7. [x] Verify performance & latency:
   - First request (Cache MISS) vs. Second request (Cache HIT).
   - Inspect keys directly in Redis CLI (`docker exec -it <redis-container> redis-cli KEYS "*"`).

---

## 7. Status: Complete ✅

The Cache-Aside pattern is fully operational across catalog read paths with automatic fail-open resiliency and event-based invalidation on write paths.

---

## 8. What Comes After This?

- **Step 09 — CDN & Edge Delivery with CloudFront (Phase 8 in idea.md)**:
  - Transition from direct object storage streaming to CDN edge delivery.
  - HLS manifest vs segment caching policies (`Cache-Control`).
  - Benchmarking throughput & TTFF differences between Direct S3 and CloudFront.
