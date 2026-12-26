# Step 11: Observability, Metrics & Distributed Tracing (Phase 10)

> Original observability design. Structured logging was implemented; consult the current source before assuming metrics and tracing proposals are deployed.

## 1. Overview & Objective

In **Steps 01 through 10**, we constructed a complete containerized video streaming engine:

- Go REST APIs for authentication, catalog, playback tracking, and presigned uploads.
- An asynchronous FFmpeg media processing worker driven by Amazon SQS.
- Redis caching with sub-millisecond catalog responses.
- CloudFront CDN delivery rules for HLS manifests and media segments.
- Production multi-stage Docker containers with health checks and graceful shutdown.

However, as systems evolve into distributed architectures, **unstructured console logs (`fmt.Println` / `log.Printf`) become completely inadequate**:

1. **Blind Spots**: If an API request is slow, was the delay caused by PostgreSQL query execution, Redis round-trip latency, S3 presigned generation, or JSON serialization?
2. **Missing Correlation**: When a video processing job fails in the background worker, how do you correlate that failure back to the specific user upload API request that triggered it 5 minutes earlier?
3. **No Aggregate Health & Trends**: You cannot set automated alerts on raw text logs. You need numerical answers to questions like:
   - _What is our p95 and p99 API latency across endpoints?_
   - _What is our Redis cache hit vs. miss ratio?_
   - _How long are video transcoding jobs waiting in SQS before workers pick them up?_
   - _Are we experiencing an error spike (> 1% HTTP 5xx responses)?_

In this step, we implement **Phase 10 — Observability** from [`idea.md`](../idea.md#L891-L923, #L1218-L1233):

```text
The Three Pillars of Observability:
1. Structured Logging   ──> log/slog (Standard library JSON logging with Request ID correlation)
2. Metrics Telemetry    ──> Prometheus (Counter, Gauge, Histogram metrics scraped via GET /metrics)
3. Trace Correlation    ──> Trace Context propagated from HTTP Request ──> SQS ──> Worker
4. Visual Dashboards    ──> Grafana (Real-time latency, error rates, and worker throughput)
```

---

## 2. Distributed Observability Architecture

```mermaid
flowchart TD
    Client["Client / Web App"]

    subgraph Services ["Application Containers"]
        API["Go API Container"]
        Worker["FFmpeg Worker Container"]
    end

    subgraph Messaging ["Asynchronous Queue"]
        SQS["Amazon SQS / FloCI SQS"]
    end

    subgraph ObservabilityStack ["Local Observability Stack ($0 Cost)"]
        Prometheus["Prometheus (Time-Series DB)"]
        Grafana["Grafana Dashboards"]
    end

    Client -->|"1. HTTP Request (X-Request-ID)"| API
    API -->|"2. Structured JSON Log (stdout)"| API
    API -->|"3. Record Metrics (Duration, Status)"| API
    API -->|"4. Dispatch SQS Message + Trace Attributes"| SQS

    SQS -->|"5. Poll Message + Extract Trace Context"| Worker
    Worker -->|"6. Structured Worker Log (matching Trace ID)"| Worker
    Worker -->|"7. Record Transcode Duration Metrics"| Worker

    Prometheus -->|"8. Scrape GET /metrics (every 15s)"| API
    Prometheus -->|"8. Scrape Worker Metrics"| Worker
    Grafana -->|"9. Query PromQL & Render Visuals"| Prometheus
```

---

## 3. The Three Pillars in Detail

### Pillar 1: Structured JSON Logging (`log/slog`)

In Go 1.21+, the standard library introduced `log/slog` (Structured Logging). In production, logs should never be arbitrary human-readable text; they must be structured JSON with uniform keys:

```json
{
  "time": "2026-10-18T12:00:00.123Z",
  "level": "INFO",
  "msg": "http request completed",
  "request_id": "c1a95e6f-4028-4e89-9e19-0f4b3917d05f",
  "method": "GET",
  "route": "/v1/videos",
  "status": 200,
  "duration_ms": 3.42,
  "user_id": "usr_9918"
}
```

#### Why Structured JSON Logging?

- **Machine Searchable**: CloudWatch Logs Insights, Datadog, or Elasticsearch can parse JSON fields instantly (`fields @timestamp, route, status | filter status >= 500`).
- **Context Propagation**: By attaching a `request_id` to the Go `context.Context`, every log emitted during that request lifecycle automatically includes the same ID.

---

### Pillar 2: Prometheus Metrics Telemetry

While logs record **discrete events**, metrics record **numeric aggregations over time**.

We use the official standard Prometheus client for Go (`github.com/prometheus/client_golang/prometheus`):

| Metric Name                               | Type          | Labels / Dimensions                 | What It Measures                                                                                   |
| ----------------------------------------- | ------------- | ----------------------------------- | -------------------------------------------------------------------------------------------------- |
| `http_requests_total`                     | **Counter**   | `method`, `path`, `status`          | Total count of HTTP requests served. Used to calculate requests/second (RPS) and error rates.      |
| `http_request_duration_seconds`           | **Histogram** | `method`, `path`                    | Request latency distribution. Crucial for calculating **p50, p90, p95, p99** response times.       |
| `cache_hits_total` / `cache_misses_total` | **Counter**   | `cache_name` (e.g. `redis_catalog`) | Measures caching efficiency: $\text{Hit Ratio} = \frac{\text{Hits}}{\text{Hits} + \text{Misses}}$. |
| `video_transcode_duration_seconds`        | **Histogram** | `resolution` (360p, 720p, 1080p)    | Time taken by FFmpeg to transcode segments.                                                        |
| `sqs_jobs_processed_total`                | **Counter**   | `status` (success, failed)          | Worker throughput and processing health.                                                           |

#### How Prometheus Scraping Works:

1. The Go API exposes a new endpoint: `GET /metrics`.
2. As API endpoints run, they record measurements (e.g. `timer.ObserveDuration()`, `counter.Inc()`).
3. Prometheus server periodically connects to `http://api:8081/metrics` (pull model), pulls the metrics, and indexes them into its time-series database.

---

### Pillar 3: Distributed Trace Context Propagation

In an asynchronous video platform, an upload request starts at the API, travels through an SQS message, and finishes inside a background FFmpeg worker:

```mermaid
sequenceDiagram
    autonumber
    actor User as Client
    participant API as Go API
    participant SQS as SQS Queue
    participant Worker as FFmpeg Worker

    User->>API: POST /v1/videos/upload (X-Request-ID: req-abc-123)
    Note over API: Start span: api.upload_request
    API->>API: Log: "Upload authorized" (trace_id: req-abc-123)
    API->>SQS: SendMessage with MessageAttribute["X-Trace-ID"] = "req-abc-123"
    API-->>User: 200 OK (Upload Presigned URL)

    Note over SQS,Worker: Later / Asynchronous
    Worker->>SQS: ReceiveMessage()
    Worker->>Worker: Extract "X-Trace-ID" = "req-abc-123"
    Note over Worker: Child span: worker.transcode
    Worker->>Worker: Log: "Starting FFmpeg transcode" (trace_id: req-abc-123)
    Worker->>Worker: Log: "Transcode complete" (trace_id: req-abc-123)
```

Even though the Worker runs in a completely separate process and container minutes later, **the logs and metrics share the exact same trace ID**. If a video fails, searching for `req-abc-123` displays the entire end-to-end journey.

---

## 4. Local Observability Stack Setup ($0 Cost)

We can run the entire observability stack locally alongside our services by updating `docker-compose.prod.yml`:

```yaml
# Prometheus Time-Series Database
prometheus:
  image: prom/prometheus:latest
  container_name: prometheus
  ports:
    - "9090:9090"
  volumes:
    - ./infra/prometheus/prometheus.yml:/etc/prometheus/prometheus.yml
    - prometheus_data:/prometheus

# Grafana Dashboard UI
grafana:
  image: grafana/grafana:latest
  container_name: grafana
  ports:
    - "3000:3000"
  environment:
    - GF_SECURITY_ADMIN_PASSWORD=admin
  volumes:
    - grafana_data:/var/lib/grafana
```

Prometheus configuration (`infra/prometheus/prometheus.yml`):

```yaml
global:
  scrape_interval: 15s

scrape_configs:
  - job_name: "video-engine-api"
    static_configs:
      - targets: ["api:8081"]
```

---

## 5. Developer Implementation Checklist

1. [x] **Structured Logging (`log/slog`)**:
   - Initialize a global JSON logger: `slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))`.
   - Replace unstructured `log.Println` / `fmt.Println` across the codebase with structured attributes: `slog.Info("server started", "port", port)`.
2. [ ] **Request Correlation Middleware**:
   - Create HTTP middleware that inspects `X-Request-ID` (or generates a UUID if absent).
   - Injects the `request_id` into the request context `context.WithValue(r.Context(), RequestIDKey, id)`.
   - Adds an `X-Request-ID` response header.
   - Logs incoming request completion with `method`, `path`, `status`, and elapsed `duration_ms`.
3. [ ] **Prometheus Metrics Endpoint (`GET /metrics`)**:
   - Install `github.com/prometheus/client_golang/prometheus/promhttp`.
   - Expose `GET /metrics` in `cmd/api/main.go` using `promhttp.Handler()`.
   - Define and register:
     - `http_requests_total` (Counter with labels `method`, `path`, `status`).
     - `http_request_duration_seconds` (Histogram with standard latency buckets: `0.005`, `0.01`, `0.025`, `0.05`, `0.1`, `0.25`, `0.5`, `1.0`, `2.5`, `5.0`).
4. [ ] **Metrics Middleware**:
   - Wrap HTTP routes to observe duration and increment status counters on every request.
5. [ ] **Trace Context via SQS**:
   - Update API SQS publisher to include `TraceID` in the message payload or SQS Message Attributes.
   - Update worker SQS consumer to extract the `TraceID` and include it in all worker transcoding log statements.
6. [ ] **Local Prometheus & Grafana in Compose**:
   - Create `infra/prometheus/prometheus.yml`.
   - Add `prometheus` and `grafana` services to `docker-compose.prod.yml`.
   - Verify `http://localhost:9090` (Prometheus) graphs `http_requests_total` and latency percentiles.

---

## 6. What Comes After This?

- **Step 12 — Load Testing & Performance Engineering (Phase 11 in idea.md)**:
  - Writing automated load tests using **k6**.
  - Measuring baseline throughput and latency under stress (100 to 1,000 concurrent virtual users).
  - Studying bottlenecks using our new Prometheus metrics and Grafana dashboards.
  - Applying database query optimization with `EXPLAIN ANALYZE` and tuning connection pool limits.
