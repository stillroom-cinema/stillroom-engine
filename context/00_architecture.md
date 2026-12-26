# Architecture Flow: HTTP API to PostgreSQL Repository

> Foundation. This chapter describes the original HTTP-to-database architecture. See the [index](README.md) for current system components.

This document explains the end-to-end request flow, layer responsibilities, design patterns, and memory flow used in the `video-engine` Go backend.

---

## 1. High-Level Architecture Overview

The backend is structured as a **Modular Monolith** using **Layered / Clean Architecture**. Dependencies flow strictly in one direction from the outside in:

```text
HTTP Request
     │
     ▼
[ Transport / Handler Layer ]    (internal/handlers)
     │  - Parses HTTP request & JSON body
     │  - Validates struct input tags
     │  - Sends HTTP status codes & JSON responses
     ▼
[ Business Logic / Service ]     (internal/service)
     │  - Enforces domain rules & security
     │  - Hashes passwords with bcrypt
     │  - Coordinates repositories
     ▼
[ Data Access / Repository ]     (internal/repository & postgres)
     │  - Defines interfaces (contracts)
     │  - Executes SQL queries against PostgreSQL
     │  - Maps SQL rows to Go structs
     ▼
[ Database Connection Pool ]     (internal/db)
     │  - Manages pgx connection pool
     │  - Configures pool limits & lifetimes
     ▼
PostgreSQL Database
```

---

## 2. Directory Responsibilities

| Directory | Layer | Role | Knows About |
| :--- | :--- | :--- | :--- |
| `cmd/api/main.go` | **Composition Root** | Initializes config, DB, repos, services, handlers, and starts the server. | Everything (wires them together) |
| `internal/types/` | **Domain Models** | Pure Go structs representing domain entities (`User`) and struct tags (`json`, `validate`). | Nothing (Zero dependencies) |
| `internal/db/` | **Infrastructure** | Database driver setup, connection pooling, and connection verification (`Ping`). | Driver (`pgx`), SQL pool |
| `internal/repository/` | **Persistence Contract** | Defines Go interfaces (`UserRepository`) for data access operations. | `context`, `types` |
| `internal/repository/postgres/` | **Persistence Implementation** | Implements repository interfaces using raw SQL (`QueryRowContext`, `RETURNING`). | `*sql.DB`, `types`, SQL |
| `internal/service/` | **Business Logic** | Implements core domain logic (e.g. hashing passwords, business validation). | `repository.UserRepository`, `types` |
| `internal/handlers/` | **Transport (HTTP)** | Decodes incoming JSON, runs input validation, calls service, writes HTTP response. | `net/http`, `service`, `types` |

---

## 3. End-to-End Request Flow (`POST /v1/auth/register`)

Below is the complete step-by-step lifecycle of a registration request:

### Step 1: Server Startup & Wiring (`cmd/api/main.go`)
Before any request arrives, dependencies are created in reverse order and injected:
```go
dbConn, _ := db.Connect(cfg.DbUrl)            // 1. Database Connection Pool
userRepo := postgres.NewUserRepository(dbConn) // 2. Repository injected with DB
authService := service.NewAuthService(userRepo)// 3. Service injected with Repo
authHandler := handlers.NewAuthHandler(authService) // 4. Handler injected with Service

mux.HandleFunc("/v1/auth/register", authHandler.Register) // 5. Route registered
```

### Step 2: HTTP Transport (`internal/handlers/auth.go`)
1. Client sends `POST /v1/auth/register` with body:
   ```json
   {
     "name": "sudarshana",
     "email": "sudarshana@gmail.com",
     "password": "password123"
   }
   ```
2. `AuthHandler.Register(w http.ResponseWriter, r *http.Request)`:
   - Allocates `var user types.User` in memory.
   - Decodes request JSON into `&user`.
   - Runs `validator.New().Struct(user)` to check `required`, `email`, `min=8`.
   - Passes `r.Context()` and `&user` pointer to `ah.authService.RegisterUser(r.Context(), &user)`.

### Step 3: Business Logic (`internal/service/auth.go`)
1. `AuthService.RegisterUser(ctx context.Context, user *types.User)`:
   - Receives the pointer `*types.User`.
   - Hashes `user.Password` using `bcrypt.GenerateFromPassword([]byte(user.Password), bcrypt.DefaultCost)`.
   - Overwrites `user.Password` with the secure bcrypt hash in-place.
   - Passes `ctx` and `user` to `s.userRepo.CreateUser(ctx, user)`.

### Step 4: SQL Execution (`internal/repository/postgres/user_repo.go`)
1. `UserRepository.CreateUser(ctx context.Context, user *types.User)`:
   - Prepares the parameterized SQL query with Postgres placeholders:
     ```sql
     INSERT INTO users (username, email, password)
     VALUES ($1, $2, $3)
     RETURNING id, created_at, updated_at
     ```
   - Calls `userRepo.db.QueryRowContext(ctx, query, user.Name, user.Email, user.Password)`.
   - PostgreSQL generates the UUID `id` and timestamps `created_at`, `updated_at`.
   - `.Scan(&user.Id, &user.CreatedAt, &user.UpdatedAt)` writes the database-generated values directly into the pointer address of `user`.

### Step 5: HTTP Response (`internal/handlers/auth.go`)
1. Control returns to the handler with `err == nil`.
2. `user.Id` is already populated because of pointer mutation.
3. Handler writes HTTP status `201 Created` with JSON:
   ```json
   {
     "message": "user registered",
     "user_id": "9f13cad6-387d-4b4a-8693-d3f03a0aad37"
   }
   ```

---

## 4. Sequence Diagram

```mermaid
sequenceDiagram
    autonumber
    actor Client
    participant Handler as AuthHandler<br/>(internal/handlers)
    participant Service as AuthService<br/>(internal/service)
    participant Repo as UserRepository<br/>(internal/repository/postgres)
    participant Postgres as PostgreSQL<br/>(Database)

    Client->>Handler: POST /v1/auth/register (JSON)
    activate Handler
    Handler->>Handler: Decode JSON into &user
    Handler->>Handler: Validate struct tags (required, email, min=8)
    
    Handler->>Service: RegisterUser(r.Context(), &user)
    activate Service
    Service->>Service: bcrypt.GenerateFromPassword(user.Password, DefaultCost)
    Service->>Service: user.Password = hashedPassword
    
    Service->>Repo: CreateUser(ctx, &user)
    activate Repo
    Repo->>Postgres: INSERT INTO users ... RETURNING id, created_at, updated_at
    activate Postgres
    Postgres-->>Repo: Returns row: (UUID, created_at, updated_at)
    deactivate Postgres
    
    Repo->>Repo: .Scan(&user.Id, &user.CreatedAt, &user.UpdatedAt)
    Repo-->>Service: return nil (Success)
    deactivate Repo
    
    Service-->>Handler: return nil (Success)
    deactivate Service
    
    Handler-->>Client: HTTP 201 Created {"user_id": user.Id}
    deactivate Handler
```

---

## 5. Core Go Engineering Principles Used

### 1. Pointer Efficiency (Single Allocation)
Instead of copying structs across functions or returning multiple wrapper objects:
- `user` is allocated once in the HTTP handler.
- The pointer `&user` is passed down to Service and Repository.
- The Repository populates `user.Id`, `user.CreatedAt`, and `user.UpdatedAt` in-place via `.Scan()`.
- Zero unnecessary heap allocations or object cloning.

### 2. Context Cancellation (`r.Context()`)
`r.Context()` is passed through every layer down to `QueryRowContext(ctx, ...)`:
- If a client closes their browser tab or disconnects halfway through the request, Go cancels the context.
- The database driver detects cancellation and immediately halts the query in PostgreSQL.
- Connections are promptly released back to the pool, preventing hung database queries and resource waste.

### 3. Implicit Interfaces (Dependency Inversion)
- `internal/service` depends on the **interface** `repository.UserRepository`, not the concrete `*postgres.UserRepository` struct.
- In tests, you can mock `UserRepository` without running a real PostgreSQL instance.
- Go requires no `implements` keyword—any struct that satisfies the method signatures automatically satisfies the interface.

### 4. Parameterized Queries
All dynamic SQL values are passed as parameters (`$1, $2, $3`):
- Protects 100% against SQL injection attacks.
- Allows PostgreSQL to cache and reuse prepared execution plans.
