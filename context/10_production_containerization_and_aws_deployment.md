# Step 10: Production Containerization & AWS Deployment Architecture (Phase 9)

> Original production design. The later Cloud Run and Terraform deployment is described in [Steps 20–22](README.md#3-cloud-execution-infrastructure-and-distributed-processing).

## 1. Overview & Objective

In **Steps 01 through 09**, we built the core components of our streaming engine:

- Go REST APIs for users, authentication, video catalog, and playback tracking.
- An asynchronous FFmpeg media processing worker driven by SQS.
- Redis caching for catalog performance and sub-millisecond response times.
- CloudFront CDN delivery rules and `Cache-Control` policies.

Currently, we run our backend services directly on the host machine (`go run cmd/api/main.go`, `go run cmd/worker/main.go`) with dependencies in a local Docker Compose setup.

In this step, we enter **Phase 9 — AWS Deployment** from [`idea.md`](../idea.md#L1202-L1216, #L693-L719). We design the production cloud architecture and containerize our application for cloud deployment:

```text
Go API        ──> AWS ECS Fargate (behind Application Load Balancer)
FFmpeg Worker ──> AWS ECS Fargate (auto-scaling task pool reading from SQS)
PostgreSQL    ──> Amazon RDS (PostgreSQL Multi-AZ)
Redis         ──> Amazon ElastiCache (Redis)
Media Storage ──> Amazon S3 (Private Origin)
CDN           ──> Amazon CloudFront (Edge PoPs with Origin Access Control)
Secrets       ──> AWS Secrets Manager / Parameter Store
```

---

## 2. Production AWS Topology & VPC Networking

In a production streaming platform, **backend databases and caches must never be exposed to the public internet**.

```mermaid
flowchart TD
    Internet((Internet / Viewers))

    subgraph AWS_VPC ["AWS Virtual Private Cloud (VPC) - 10.0.0.0/16"]
        subgraph PublicSubnets ["Public Subnets (AZ-a / AZ-b)"]
            ALB["Application Load Balancer (ALB)"]
            NAT["NAT Gateway (Outbound Internet for Workers)"]
        end

        subgraph PrivateAppSubnets ["Private Application Subnets"]
            ECS_API["ECS Fargate Tasks: Go API (Autoscaling)"]
            ECS_Worker["ECS Fargate Tasks: FFmpeg Worker (Autoscaling)"]
        end

        subgraph PrivateDataSubnets ["Isolated Database Subnets"]
            RDS["Amazon RDS (PostgreSQL)"]
            Redis["Amazon ElastiCache (Redis)"]
        end
    end

    subgraph ManagedAWS ["Managed AWS Services"]
        SQS["Amazon SQS (Video Processing Queue)"]
        S3["Amazon S3 (Private Video Bucket)"]
        CF["CloudFront CDN"]
    end

    Internet -->|HTTPS / Browsing & API| ALB
    Internet -->|HLS Playback Streams| CF
    CF -->|OAC Signed Requests| S3
    ALB -->|Route traffic| ECS_API

    ECS_API -->|Read/Write Metadata| RDS
    ECS_API -->|Cache-Aside| Redis
    ECS_API -->|Dispatch Jobs| SQS
    ECS_API -->|Presigned Upload URLs| S3

    ECS_Worker -->|Poll Jobs| SQS
    ECS_Worker -->|Download & Upload Segments| S3
    ECS_Worker -->|Update Published Status| RDS
    ECS_Worker -->|Outbound HTTPS via| NAT
```

### Key Security Principles:

1. **Zero Public DB Access**: PostgreSQL (`5432`) and Redis (`6379`) reside in isolated subnets with Security Groups that **only accept ingress from the ECS task security groups**.
2. **Stateless API Tasks**: The Go API instances store no local state on disk. If an instance crashes or autoscales from 2 to 10 instances, traffic routes seamlessly.
3. **IAM Task Execution Roles**: No hardcoded AWS access keys or secrets in environment variables. ECS containers obtain temporary credentials automatically via the AWS Instance Metadata Service (IMDS).

---

## 3. Production Multi-Stage Containerization

For local development, developers often use heavy Docker images. In production, Docker images must be:

- **Minimal in size**: Faster deployment pull times (seconds vs minutes).
- **Secure**: No compiler, no package managers, no shell tools for attackers to exploit.
- **Reproducible**: Built from pinned base images.

### 1. `Dockerfile.api` (Go API Binary)

A two-stage build produces a razor-thin ($\sim 15 - 20\text{ MB}$) production image:

```dockerfile
# Stage 1: Build the static Go binary
FROM golang:1.23-alpine AS builder
WORKDIR /app
RUN apk add --no-cache git ca-certificates tzdata
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o api ./cmd/api/main.go

# Stage 2: Minimal runtime image
FROM alpine:3.20
WORKDIR /app
RUN apk --no-cache add ca-certificates tzdata
COPY --from=builder /app/api .
EXPOSE 8080
ENTRYPOINT ["./api"]
```

### 2. `Dockerfile.worker` (FFmpeg Transcoder)

The worker requires the `ffmpeg` runtime binary to transcode media:

```dockerfile
# Stage 1: Build the Go worker binary
FROM golang:1.23-alpine AS builder
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o worker ./cmd/worker/main.go

# Stage 2: Runtime with FFmpeg
FROM alpine:3.20
WORKDIR /app
RUN apk --no-cache add ffmpeg ca-certificates tzdata
COPY --from=builder /app/worker .
ENTRYPOINT ["./worker"]
```

---

## 4. Production API Requirements: Health Checks & Graceful Shutdown

Before deploying containers behind an AWS Application Load Balancer (ALB) or ECS Fargate, two critical production patterns are required:

### 1. Deep Health Check Endpoint (`GET /health`)

The ALB constantly sends HTTP health checks (e.g., every 15–30 seconds) to determine if a container is alive:

- If `/health` returns `200 OK`, traffic routes to it.
- If `/health` returns `500` or times out 3 times in a row, the ALB stops routing traffic to that instance and ECS restarts it.

```mermaid
flowchart LR
    ALB["ALB Health Checker"] -->|GET /health| API["Go API /health"]
    API -->|Ping DB| DB[(PostgreSQL)]
    API -->|Ping Redis| R[(Redis)]
    API -- "200 OK (all healthy)" --> ALB
```

### 2. Graceful Shutdown (`SIGTERM`)

When AWS scales down tasks or rolls out a zero-downtime deployment:

1. ECS sends a `SIGTERM` signal to the container.
2. The Go API must **not** abruptly exit and kill active HTTP requests.
3. The server stops accepting new connections, allows in-flight requests up to 10–30 seconds to complete cleanly, closes database and Redis connection pools, and exits with code `0`.

---

## 5. Local Production Emulation Strategy ($0 Cost)

To practice and test these production patterns without incurring AWS infrastructure costs:

- We create a production compose file: `docker-compose.prod.yml`.
- This builds our multi-stage images, runs them in an isolated Docker network, mounts zero local source code (pure containerized binaries), and runs container health checks.

---

## 6. Developer Implementation Checklist

1. [x] Implement `GET /health` in `cmd/api/main.go` and `internal/handlers`:
   - Checks database ping (`db.PingContext(ctx)`).
   - Checks Redis ping (`redisClient.Ping(ctx)`).
   - Returns `{ "status": "ok", "db": "up", "redis": "up" }`.
2. [x] Implement Graceful Shutdown in `cmd/api/main.go`:
   - Listen for `os.Interrupt` and `syscall.SIGTERM`.
   - Wrap `http.Server.Shutdown(ctx)` with a 15-second timeout context.
   - Cleanly close DB and Redis pools.
3. [x] Create production multi-stage Dockerfiles:
   - `Dockerfile.api`
   - `Dockerfile.worker`
4. [x] Create `.dockerignore` to keep image builds clean (exclude `.git`, local binaries, test artifacts).
5. [x] Create `docker-compose.prod.yml` to verify the full containerized stack runs locally.
6. [x] Verify container health checks and image size:
   - Run `docker images` to verify images are minimal.
   - Test `GET /health` returns `200 OK`.

---

## 7. What Comes After This?

- **Step 11 — Observability & Monitoring (Phase 10 in idea.md)**:
  - Structured JSON logging.
  - Prometheus metrics & Grafana dashboards (HTTP request rates, latency percentiles p50/p95/p99, cache hit rates).
  - OpenTelemetry distributed tracing across API, Queue, and Worker.
