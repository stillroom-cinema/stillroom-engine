# Step 01: Authentication Middleware & Protected Profile Route

> Foundation. JWT authentication was extended by [Step 24](24_sessions_and_refresh_tokens.md). Administrator authorization is planned in [Step 26](26_first_admin_creation_and_rbac.md).

## 1. Overview & Objective

In the previous steps, we implemented user registration (`POST /v1/auth/register`) and login (`POST /v1/auth/login`). The login endpoint generates an HMAC-SHA256 JWT access token. 

### Objectives
1. [x] Build an **Authentication Middleware** ([`internal/middleware/auth.go`](../internal/middleware/auth.go)) that intercepts HTTP requests, parses the `Authorization: Bearer <token>` header, verifies the JWT signature and expiration, and injects user identity into the request's `context.Context`.
2. [x] Implement typed context helpers to safely retrieve authenticated user information without type assertion errors or key collisions.
3. [x] Build a protected route **`GET /v1/auth/me`** to return the authenticated user's profile and verify the full end-to-end authentication loop.

---

## 2. Architectural Design & Flow

### End-to-End Request Flow (`GET /v1/auth/me`)

```mermaid
sequenceDiagram
    autonumber
    actor Client
    participant Mux as http.ServeMux<br/>(cmd/api/main.go)
    participant MW as AuthMiddleware<br/>(internal/middleware)
    participant Handler as AuthHandler<br/>(internal/handlers)
    participant Service as AuthService<br/>(internal/service)
    participant Repo as UserRepository<br/>(internal/repository/postgres)
    participant Postgres as PostgreSQL<br/>(Database)

    Client->>Mux: GET /v1/auth/me (Header: Authorization: Bearer <token>)
    Mux->>MW: ServeHTTP(w, r)
    activate MW
    MW->>MW: Extract 'Bearer <token>' from Authorization header
    MW->>MW: jwt.Parse & verify signature with cfg.JwtSecret
    alt Token Missing / Invalid / Expired
        MW-->>Client: HTTP 401 Unauthorized {"status": "Error", "error": "..."}
    else Token Valid
        MW->>MW: Extract claims (id, username)
        MW->>MW: ctx = context.WithValue(r.Context(), userIDKey, id)
        MW->>Handler: ServeHTTP(w, r.WithContext(ctx))
        deactivate MW
        activate Handler
        Handler->>Handler: id, ok := middleware.GetUserID(r.Context())
        Handler->>Service: GetUser(ctx, id)
        activate Service
        Service->>Repo: GetUserById(ctx, id)
        activate Repo
        Repo->>Postgres: SELECT id, username, email, created_at, updated_at FROM users WHERE id = $1
        activate Postgres
        Postgres-->>Repo: Row data
        deactivate Postgres
        Repo-->>Service: *types.User
        deactivate Repo
        Service-->>Handler: *types.User (or *types.UserResponse)
        deactivate Service
        Handler-->>Client: HTTP 200 OK
        deactivate Handler
    end
```

---

## 3. Directory & File Plan

```text
video-engine/
├── cmd/
│   └── api/
│       └── main.go                         # [x] Wire middleware to GET /v1/auth/me
├── internal/
│   ├── middleware/
│   │   └── auth.go                         # [x] JWT authentication middleware & context helpers
│   ├── types/
│   │   └── user.go                         # [x] UserResponse DTO to sanitize password
│   ├── repository/
│   │   ├── repository.go                   # [x] GetUserById in UserRepository interface
│   │   └── postgres/
│   │       └── user_repo.go                # [x] Implement GetUserById with full column scan
│   ├── service/
│   │   └── auth.go                         # [x] GetUser business logic
│   └── handlers/
│       └── auth.go                         # [x] Handler for GET /v1/auth/me
```

---

## 4. Key Engineering Learnings & Gotchas

### 1. PostgreSQL Projection & Go Zero-Values
When querying PostgreSQL with raw SQL:
```go
// INCOMPLETE: Missing created_at and updated_at
query := `SELECT id, username, email FROM users WHERE id=$1`
err := repo.db.QueryRowContext(ctx, query, id).Scan(&user.Id, &user.Username, &user.Email)
```
- In Go, unassigned struct fields retain their **zero-values**.
- For `time.Time`, the zero-value is `time.Time{}` which serializes to JSON as `"0001-01-01T00:00:00Z"`.
- **Rule**: Every column needed in your struct must be explicitly requested in `SELECT` and matched 1-to-1 in `.Scan(&...)`.

### 2. Domain Models vs. Response DTOs
Returning internal database structs directly via JSON (`response.WriteJson(w, http.StatusOK, user)`) can leak sensitive fields or show empty keys like `"password": ""`.

**Fix (Response DTO)**:
```go
type UserResponse struct {
    Id        string    `json:"id"`
    Username  string    `json:"username"`
    Email     string    `json:"email"`
    CreatedAt time.Time `json:"created_at"`
    UpdatedAt time.Time `json:"updated_at"`
}
```
Mapping to a dedicated DTO guarantees password hashes never get exposed to clients.

### 3. Context Key Collision Avoidance
Always use an unexported custom type for context keys:
```go
type contextKey string
const userIDKey contextKey = "userID"
```
Provide typed getter functions (`middleware.GetUserID(ctx)`) so callers don't need type assertions.

---

## 5. Verification & Testing

```bash
# 1. Login to get token
TOKEN=$(curl -s -X POST http://localhost:8080/v1/auth/login \
  -H "Content-Type: application/json" \
  -d '{"identifier": "sudarshana@gmail.com", "password": "password123"}' | jq -r .accessToken)

# 2. Test Without Token (Expects 401)
curl -i http://localhost:8080/v1/auth/me

# 3. Test With Valid Token (Expects 200 OK with full timestamps and no password)
curl -i http://localhost:8080/v1/auth/me \
  -H "Authorization: Bearer $TOKEN"
```

---

## 6. Status: Complete ✅
Auth Middleware and Protected Route pattern established. The system is ready to move to **Phase 1: Video Catalog**.
