# Step 24 — Sessions, Refresh Tokens & Token Rotation

> Implemented session and refresh-token changes. [Step 26](26_first_admin_creation_and_rbac.md) builds on this authentication model.

> **Recorded verification:** Implemented and tested end-to-end before merge in commit `e56e1fd`.

## 1. What Was Built

Authentication moved from stateless 20-minute JWTs to DB-backed sessions with hashed opaque refresh tokens, atomic token rotation, short-lived 2-minute access tokens, and session metadata tracking.

### Database Schema (`migrations/000013_create_session.up.sql` / `.down.sql`)
- Table: `sessions`
  - `id`: `UUID PRIMARY KEY DEFAULT gen_random_uuid ()`
  - `user_id`: `UUID NOT NULL REFERENCES users (id) ON DELETE CASCADE`
  - `session_token`: `TEXT UNIQUE NOT NULL` (stores SHA-256 hex digest of the opaque refresh token, never the raw token)
  - `ip_address`: `TEXT` (nullable; populated from first `X-Forwarded-For` entry or `RemoteAddr` host)
  - `user_agent`: `TEXT` (nullable; populated from `User-Agent` header)
  - `created_at`: `TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT NOW()`
  - `expires_at`: `TIMESTAMP WITH TIME ZONE NOT NULL` (7-day sliding expiry)
  - `updated_at`: `TIMESTAMP WITH TIME ZONE` (set on insert and updated to `NOW()` on rotation)
- Verified cleanly with both `make migrate-down` and `make migrate-up`.

### Endpoints
| Method & Path | Auth | Behavior |
|---|---|---|
| `POST /v1/auth/register` | Public | Creates a new user (unchanged). |
| `POST /v1/auth/login` | Public | Verifies credentials, generates 32-byte random refresh token (base64url), stores SHA-256 hash + `ip_address` + `user_agent` in `sessions`, returns `{"access_token", "refresh_token"}`. Returns `401` on invalid credentials, `500` on unexpected errors. |
| `POST /v1/auth/refresh` | Public | Accepts `{"refresh_token"}`, atomically rotates `session_token` and extends `expires_at` (7d) + bumps `updated_at` in a single conditional `UPDATE ... RETURNING`, returns a new `{"access_token", "refresh_token"}`. Returns `401` if missing, expired, or already rotated. |
| `POST /v1/auth/logout` | Public | Accepts `{"refresh_token"}`, hashes it, and deletes the matching row from `sessions`. Returns `200` idempotently so clients can log out even after their access token expires. |
| `POST /v1/auth/logout-all` | Protected | Deletes all `sessions` rows for the authenticated user ID from context. |
| `GET /v1/auth/me` | Protected | Returns user profile; returns `404` (`"user not found"`) on `sql.ErrNoRows` and `500` on unexpected errors. |
| `DELETE /v1/auth/me` | Protected | Deletes the authenticated user's row from `users` (sessions are removed automatically via `ON DELETE CASCADE`). Returns `404` if not found. |

### Key Files Changed / Added
- `migrations/000013_create_session.up.sql` / `.down.sql` — `sessions` table.
- `internal/types/user.go` — Added `LoginResponse`, `Session` (including `*string` `IpAddress`/`UserAgent`), and `AuthRefreshReq`.
- `internal/types/errors.go` — Added `ErrFailedToGetRefreshToken` and `ErrInvalidRefreshToken`.
- `internal/repository/repository.go` — Added `SessionRepository` (`CreateSession`, `RotateSession`, `DeleteSessionByToken`, `DeleteSessionsByUserID`) and `UserRepository.DeleteUserById`.
- `internal/repository/postgres/session_repo.go` — Postgres implementation of `SessionRepository`.
- `internal/repository/postgres/user_repo.go` — Added `DeleteUserById`.
- `internal/service/auth.go` — Added `generateRefreshToken`, `hashToken`, `generateAccessToken(userID, sessionID)` (signs `id`, `exp` = 2m, `sid`), `AuthRefresh`, `Logout`, `LogoutAll`, `DeleteUser`, and updated `LoginUser` to record IP and user agent.
- `internal/handlers/auth.go` — Wired `AuthRefresh`, `Logout`, `LogoutAll`, `DeleteMe`, `clientIP(r)`, updated `Login` response and status-code handling, and cleaned up `GetMe` `404`/`500` errors.
- `internal/middleware/auth.go` — Removed unused `username` claim requirement (`usernameKey` / `GetUsername`) so refresh needs only a single DB round-trip.
- `cmd/api/main.go` — Wired `postgres.NewSessionRepository(db)` into `service.NewAuthService`.

---

## 2. Verification Summary

All checks passed against a live local server and Postgres database:
- **Functional flow:** register (`201`), login (`200`), wrong password (`401`), `GET /v1/auth/me` (`200`), refresh rotation (`200`, token rotated), replay of old refresh token (`401`), logout (`200`), refresh after logout (`401`).
- **Access token expiry:** waited >2 minutes; `GET /v1/auth/me` returned `401`, `POST /v1/auth/refresh` succeeded (`200`), and the new access token worked (`200`).
- **Logout all & metadata:** logged in on 2 devices (including `X-Forwarded-For` + `User-Agent`), confirmed unauthenticated `POST /v1/auth/logout-all` returned `401`, authenticated call returned `200`, and both devices' refresh tokens subsequently returned `401`.
- **Cascade delete:** `DELETE /v1/auth/me` returned `200`, subsequent refresh returned `401`, and `GET /v1/auth/me` returned `404` (`"user not found"`).
- **Security checks:** missing header, random Bearer token, forged HS256 JWT (wrong secret), `alg: "none"` JWT, random refresh token, and forged JWT on `DELETE /v1/auth/me` all returned `401`.
- **Build:** `go build ./...` passes cleanly; all temporary test users deleted.

---

## 3. Breaking Notes for Clients
- `POST /v1/auth/login` now returns `{"access_token", "refresh_token"}` (snake_case) instead of `{"accessToken"}` (camelCase).
- The `username` claim was removed from access JWTs (it was not consumed anywhere in the codebase).

---

## 4. Intentionally Deferred / Optional Future Work
- DB indexes on `sessions(user_id)` and `sessions(expires_at)` and periodic cleanup of expired rows.
- Full reuse detection (token family / rotated-token history to revoke the active session on replay).
- Soft revocation (`revoked_at` column).
- Extracting `sid` into request context in `internal/middleware/auth.go` (`GetSessionID`).
- Moving access/refresh TTLs into `internal/config/config.go` (kept at 2m access / 7d refresh in `internal/service/auth.go`).
- `HttpOnly` cookie delivery and explicit CORS `AllowedOrigins` in `cmd/api/main.go`.
