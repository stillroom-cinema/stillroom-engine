# Step 26 — First Administrator Creation and Role-Based Access Control

> Status — Implemented (December 26, 2026); pending migration verification and first production deployment. This guide describes the implementation and deployment checklist for Stillroom's first administrator.

## Implementation notes (actual repository choices)

- **Database schema (`migrations/000014_add_user_role.{up,down}.sql`):** Uses a PostgreSQL `user_role` enum (`'USER'`, `'ADMIN'`) with `NOT NULL DEFAULT 'USER'` on `users.role`. Down migration drops the column before dropping the type.
- **Role constants (`internal/types/user.go`):** `UserRole` with `RoleUser = "USER"` and `RoleAdmin = "ADMIN"`. Added `Role` to `User` and `UserReponse`, and introduced `RegisterRequest` with only `username`, `email`, and `password`.
- **Advisory lock (`internal/repository/postgres/user_repo.go`):** Both `CreateInitialAdmin` and `DeleteUserById` run under `READ COMMITTED` using `pg_advisory_xact_lock(adminMembershipLockKey)`. `CreateInitialAdmin` accepts `*types.RegisterRequest` and returns `types.ErrAdminAlreadyExists` if any admin already exists.
- **Provisioning service (`internal/service/admin.go`):** `AdminService.BootstrapAdmin` trims `Username`/`Email`, validates with `go-playground/validator/v10`, hashes with bcrypt (`DefaultCost`), and propagates `types.ErrAdminAlreadyExists` and duplicate errors to the CLI.
- **CLI (`cmd/admin/main.go`):** Env-var-only `admin bootstrap` subcommand (no interactive terminal prompting). Reads `DB_URL`, `ADMIN_USERNAME`, `ADMIN_EMAIL`, and `ADMIN_PASSWORD` from the environment (`.env` optional for local runs). Exits `0` on creation or `ErrAdminAlreadyExists`.
- **RBAC middleware & routes (`internal/middleware/auth.go`, `cmd/api/main.go`, `internal/handlers/video.go`, `internal/handlers/tv.go`):** `RequireAdmin` / `RequireAdminFunc` wrap `RequireAuth` and check the user's current role in PostgreSQL on every admin request (fail closed). `DeleteMe` maps `types.ErrLastAdmin` to HTTP `409 Conflict`.
- **GitHub Actions (`.github/workflows/bootstrap-admin.yml`):** Manual `workflow_dispatch` job targeting `environment: production`, guarded by `github.ref == 'refs/heads/main' && github.actor == 'sudarshana133'`, sharing the `db-migration` concurrency group with `build-worker.yml`, and using `contents: read`.

## 1. Architecture and rationale

Stillroom already has separate Go entry points for API, migration, and worker processes. Introduce `cmd/admin/main.go` as a dedicated operator command, following `cmd/migrate/main.go`. Run it once per database after migrations, locally or through a manually triggered GitHub Actions workflow.

Django's management command and Keycloak's dedicated bootstrap command are useful precedents. Grafana also supports initial administrator creation through startup configuration.

- [Django createsuperuser](https://docs.djangoproject.com/en/4.2/ref/django-admin/#createsuperuser)
- [Keycloak administrator bootstrap and recovery](https://www.keycloak.org/server/bootstrap-admin-recovery)
- [Grafana initial administrator configuration](https://grafana.com/docs/grafana/latest/setup-grafana/configure-grafana/#security)

The first administrator uses the existing `users` table, bcrypt password hashing, login endpoint, JWTs, and refresh-token sessions. The administrator role grants access to catalog management and media uploads. Regular accounts retain viewer permissions.

```mermaid
flowchart TD
    A[Apply database migrations] --> B[Manually trigger admin workflow]
    S[GitHub Environment Secrets] --> B
    B --> C[Go admin binary]
    C --> D[Validate and hash credentials]
    D --> E[PostgreSQL transaction and lock]
    E --> F{Administrator exists?}
    F -->|Yes| G[Exit successfully with no changes]
    F -->|No| H[Insert initial administrator]
    H --> I[Commit transaction]
    I --> J[Sign in through existing authentication API]
    J --> K[Admin middleware checks current database role]
    K --> L[Catalog and upload management]
```

## 2. Current repository state

- `migrations/000001_create_user.up.sql` defines users with UUID, username, email, password and timestamps. Migration 000002 adds unique username and email constraints.
- `internal/types/user.go` contains `User`, `UserReponse` (existing spelling), login and session types.
- `internal/handlers/auth.go` decodes public registration directly into `types.User`.
- `internal/service/auth.go` hashes registration passwords using bcrypt and issues two-minute access JWTs containing user ID and session ID. Refresh tokens are backed by the `sessions` table.
- `internal/repository/postgres/user_repo.go` implements user creation, lookup and deletion through `database/sql`.
- `internal/middleware/auth.go` validates JWTs and sets the user ID in the request context.
- `internal/handlers/video.go` and `internal/handlers/tv.go` currently require authentication for catalog mutations. Every signed-in user can access those routes.
- `.github/workflows/build-worker.yml` already runs migrations from `main` in the `migrate` job using `DB_URL` from GitHub Secrets.

## 3. Phase 1 — Database roles and user types

### 3.1 Migration

- [ ] Create `migrations/000014_add_user_role.up.sql` and the corresponding down migration.
- [ ] Add a non-null `role` column to `users`. Use `user` as the default and backfill existing accounts with that value.
- [ ] Add a check constraint permitting `user` and `admin` only. Multiple administrator accounts may eventually be supported, so the role itself should allow duplicate values.
- [ ] Make the down migration remove the role constraint and column. Be aware that rolling back loses role assignments. Coordinate any production rollback with the API version and preserve administrator access information first.
- [ ] Apply and verify the migration locally, including on a database that already contains users.

A single role column is sufficient for the two current permission levels. A separate permissions schema can be introduced if the product eventually needs more granular roles.

### 3.2 Types and registration

- [ ] In `internal/types/user.go`, define typed role values for `user` and `admin`, add a role to `User`, and expose the role in `UserReponse` so clients can render the appropriate controls.
- [ ] Add a `RegisterRequest` containing only username, email and password with the existing validation rules.
- [ ] In `internal/handlers/auth.go`, decode and validate `RegisterRequest` and construct the user from the permitted fields. Update `AuthService.RegisterUser` in `internal/service/auth.go` to enforce the regular role server-side, including when called outside HTTP.
- [ ] In `internal/repository/postgres/user_repo.go`, keep normal `CreateUser` restricted to the ordinary role using the database default or an explicit trusted value. Update `GetUserById` to select and scan the role. Include the role in any other lookup that returns a fully populated user for authorization purposes.
- [ ] Keep password hashes out of API responses. Update every interface and caller affected by type or method changes.

The public registration API must never derive privileges from client-supplied JSON. Test attempts to supply an administrator role, including concurrent registrations on an empty database.

## 4. Phase 2 — Bootstrap repository and service

### 4.1 Transaction and concurrency

Add `CreateInitialAdmin` to the relevant user repository interface in `internal/repository/repository.go` and implement it in `internal/repository/postgres/user_repo.go`.

- [ ] Start a PostgreSQL transaction using `database/sql` and the caller's context. Use READ COMMITTED so the administrator existence check sees commits made while waiting for the lock.
- [ ] Acquire a transaction-level PostgreSQL advisory lock using a documented fixed key shared by all operations that change administrator membership.
- [ ] After acquiring the lock, query whether any user has the administrator role, regardless of the number of ordinary users.
- [ ] If an administrator exists, return a distinct already-initialized result with no update to any account. The CLI treats this as a successful no-op.
- [ ] Otherwise insert the new account with the trusted administrator role and already-hashed password. Preserve duplicate username and email error handling from the existing repository. A collision with an ordinary account must fail clearly so the operator can choose another identity.
- [ ] Commit on success and roll back on errors. Use the transaction handle for the lock, existence check, and insert.

Why the lock matters — two concurrent processes can both observe zero administrators before either inserts one. With the shared lock, the second waits, then observes the first committed administrator. GitHub Actions concurrency is also useful, but it cannot coordinate local commands or other processes.

References — [Go database transactions](https://go.dev/doc/database/execute-transactions) and [PostgreSQL advisory locks](https://www.postgresql.org/docs/18/functions-admin.html#FUNCTIONS-ADVISORY-LOCKS).

### 4.2 Service layer

- [ ] Add a small administrator provisioning operation in `internal/service/` (for example, `admin.go`) that depends on the user repository. Reuse the existing registration password hashing and validation conventions where practical.
- [ ] Validate username, email, password and configured length limits. Enforce bcrypt's 72-byte password input limit and use a strong unique administrator password.
- [ ] Hash the password using bcrypt with the existing application cost, propagate hashing errors and call the bootstrap repository operation.
- [ ] Represent expected outcomes clearly, including administrator already exists, duplicate identity, invalid input, and unexpected database errors. Add domain errors to `internal/types/errors.go` where useful.

[OWASP password storage guidance](https://cheatsheetseries.owasp.org/cheatsheets/Password_Storage_Cheat_Sheet.html)

## 5. Phase 3 — Dedicated Go binary

Create `cmd/admin/main.go`, with a bootstrap subcommand so additional operator commands can be introduced later if needed.

- [ ] Load local environment configuration following `cmd/migrate/main.go`. Require `DB_URL` and connect with `internal/db/db.go`'s `Connect` function.
- [ ] Wire the PostgreSQL user repository and provisioning service. Use a bounded context and close the database connection after execution.
- [ ] Support an explicit interactive mode for local use. Prompt for username and email and read the password without terminal echo, including confirmation.
- [ ] Support an explicit non-interactive mode for CI. Read `ADMIN_USERNAME`, `ADMIN_EMAIL`, and `ADMIN_PASSWORD` from the process environment. Missing or empty required values fail with an actionable error and a nonzero exit status. Avoid prompting in a CI run.
- [ ] Print a short creation or already-initialized result. Report failures with nonzero exit status and avoid logging credentials, password hashes or the database connection string.
- [ ] Optionally add a local Makefile target to invoke the binary, following the existing migration targets.

The command only needs PostgreSQL connectivity. The API's `config.MustLoad` requires JWT, AWS, Redis and other settings, so reuse the minimal database-loading approach from the migration binary.

References — [Go terminal password input](https://pkg.go.dev/golang.org/x/term#ReadPassword) and [Go bcrypt](https://pkg.go.dev/golang.org/x/crypto/bcrypt).

## 6. Phase 4 — Administrator authorization

### 6.1 Middleware

- [ ] In `internal/middleware/auth.go`, add `RequireAdmin` and a `RequireAdminFunc` convenience wrapper consistent with `RequireAuth` and `RequireAuthFunc`.
- [ ] Inject a user repository or a narrowly scoped role lookup dependency into the middleware. In `cmd/api/main.go`, construct the user repository before wiring the authentication middleware.
- [ ] Authenticate the request first using the existing JWT validation, then extract the verified user ID from the request context.
- [ ] Look up the user's current role in PostgreSQL on every administrator request. An administrator role change takes effect for subsequent requests even if the access JWT was issued earlier.
- [ ] Return 401 for invalid or missing authentication (including an authenticated identity whose account no longer exists), 403 for an existing ordinary user and 500 for an unexpected database error. Fail closed whenever role lookup fails.
- [ ] Call the protected handler only after a successful administrator check. Use the existing response utilities for error responses.

The access-token claims can continue using the existing identity and session fields. The profile endpoint exposes the role for UI purposes, and the backend enforces permission checks independently of the UI.

[OWASP authorization guidance](https://cheatsheetseries.owasp.org/cheatsheets/Authorization_Cheat_Sheet.html)

### 6.2 Route permissions

Update `RegisterRoutes` in `internal/handlers/video.go` and `internal/handlers/tv.go`.

| Method and path | Required access |
|---|---|
| GET /v1/genres | Public |
| GET /v1/videos | Public |
| GET /v1/videos/{id} | Public |
| GET /v1/series | Public |
| GET /v1/series/{id} | Public |
| GET /v1/seasons/{id} | Public |
| GET /v1/videos/{id}/stream | Authenticated |
| PUT /v1/videos/{id}/progress | Authenticated |
| POST /v1/genres | Admin |
| POST /v1/videos | Admin |
| POST /v1/videos/{id}/upload-url | Admin |
| POST /v1/videos/{id}/upload-complete | Admin |
| POST /v1/videos/{id}/upload/initiate | Admin |
| POST /v1/videos/{id}/upload/part-urls | Admin |
| POST /v1/videos/{id}/upload/complete | Admin |
| DELETE /v1/videos/{id}/delete | Admin |
| POST /v1/series | Admin |
| POST /v1/series/{id}/seasons | Admin |

Existing authentication routes in `internal/handlers/auth.go` continue to follow their respective public or authenticated access rules, including registration, login, refresh, profile and logout.

### 6.3 Protect the last administrator

- [ ] Update the user-deletion repository operation behind `DELETE /v1/auth/me`. For an administrator deletion, check that another administrator exists before deleting the user.
- [ ] Perform the role check, administrator count and deletion in one transaction under the same advisory lock used by bootstrap. Future role promotion and demotion operations must use this lock too.
- [ ] Map an attempt to delete the last administrator to a domain error and HTTP 409 in the existing handler. Preserve session deletion through the foreign key's cascade for permitted account deletions.

Without this protection, an administrator could accidentally lock the application out of catalog management. Concurrent deletion requests from two administrators could cause the same problem unless serialized.

## 7. Phase 5 — GitHub Actions provisioning

### 7.1 Workflow structure

Create `.github/workflows/bootstrap-admin.yml` as a version-controlled workflow, independent of `.github/workflows/build-worker.yml`.

- [ ] Use the `workflow_dispatch` trigger. Keep the workflow on the default branch and restrict production runs to `main`.
- [ ] Select the intended deployment environment, initially `production`, with an explicit environment on the provisioning job.
- [ ] Use minimal GitHub token permissions (`contents: read`), an Ubuntu runner and the same Go setup version currently used by `build-worker.yml` (Go 1.26.0 at the time of writing).
- [ ] Configure concurrency for the target database, without cancelling a running provisioning operation. The existing migration workflow uses the `db-migration` group. Reuse that group if both jobs target the same database, or align both workflows on an environment-specific group if new databases are introduced.
- [ ] Check out the trusted revision, set up Go, download modules, build the binary and run its non-interactive bootstrap mode. Inject secrets only into the provisioning execution step.
- [ ] Run this workflow only after the existing migration job completes successfully. A missing role migration must produce a clear failure with no credential changes.
- [ ] Keep bootstrap separate from routine deployments so account credentials are not needed for every push. Existing migrations continue running automatically.

[GitHub manual workflows](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/manually-run-a-workflow) and [workflow syntax](https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-syntax).

### 7.2 Administrator credentials

In the GitHub repository, open Settings → Environments → production and configure the following environment secrets.

| Secret | Purpose | Lifetime |
|---|---|---|
| `DB_URL` | Connect to the production database used by the API and migrations | As needed for provisioning and existing deployment operations |
| `ADMIN_USERNAME` | Initial administrator username | Until verified bootstrap |
| `ADMIN_EMAIL` | Initial administrator email address | Until verified bootstrap |
| `ADMIN_PASSWORD` | Strong unique initial administrator password | Until verified bootstrap |

The existing migration workflow currently reads a repository secret named `DB_URL`. Reuse it if it targets the correct database, or configure the same intended database connection as an environment secret for the bootstrap job. Do not accidentally shadow it with credentials for a different database.

- [ ] Store the initial login credentials in a password manager before provisioning. GitHub Secrets delivers a copy to the workflow rather than serving as a password vault for the operator.
- [ ] Use environment secrets and restrict the production environment to trusted deployment branches where supported by the repository's GitHub plan. If environment secrets are unavailable, use repository Actions Secrets with the same names, a trusted default branch, and a restricted manual workflow.
- [ ] Pass secrets through process environment variables. Keep them out of workflow inputs, CLI arguments, source files, logs, artifacts and Docker build arguments.
- [ ] Verify the runner can reach the production database, using the connectivity already established by the migration job. Use the intended database credentials and TLS settings.
- [ ] After successful bootstrap and confirmed admin login, remove `ADMIN_USERNAME`, `ADMIN_EMAIL` and `ADMIN_PASSWORD` from GitHub. Retain database credentials required for ordinary migrations.

Deleting the bootstrap secrets from GitHub does not change the administrator's password. PostgreSQL retains the bcrypt hash and the operator retains the actual password in their password manager.

References — [GitHub Actions secrets](https://docs.github.com/en/actions/how-tos/write-workflows/choose-what-workflows-do/use-secrets) and [deployment environments and plan availability](https://docs.github.com/en/actions/reference/workflows-and-actions/deployments-and-environments).

## 8. Initial deployment runbook

1. Implement and verify the migration, bootstrap binary, authorization and workflow locally.
2. Merge the changes into `main` and wait for the migration job in the existing worker pipeline to succeed.
3. Set the administrator secrets for the intended environment and save the login credentials securely.
4. Open the repository's Actions tab, select the bootstrap workflow, choose `main`, and run it.
5. Confirm the workflow reports creation of the administrator. If it reports an existing administrator, verify the intended account before proceeding. Bootstrap never replaces credentials on an existing account.
6. Deploy the API version containing RBAC changes after the role migration has been applied. For an existing deployment, avoid leaving an older API that grants ordinary users catalog mutation permissions exposed during the transition.
7. Log in using the existing authentication endpoint. Verify the profile reports the administrator role and the administrative operations are available. Check that an ordinary account receives 403 for the same operations.
8. Remove the temporary bootstrap credentials from GitHub Secrets after confirming access. Subsequent deployments only need to run regular migrations.

## 9. Verification checklist

| Scenario | Expected result |
|---|---|
| Fresh migration | Role column and constraint exist |
| Existing users during migration | All receive regular user role |
| Bootstrap on an empty database | One administrator created |
| Bootstrap with existing regular users | One administrator created with a distinct identity |
| Duplicate email or username | Clear error and no unintended privilege changes |
| Second bootstrap with different credentials | Successful no-op, original administrator unchanged |
| Two simultaneous bootstrap commands | Exactly one administrator created, other operation observes it |
| Database failure before transaction commit | No partially created administrator, retry is safe |
| Missing CI credentials | Clear error, nonzero exit, no interactive wait |
| Registration with an injected admin role | Account remains a regular user or request is rejected |
| Valid admin login and refresh | Existing access and refresh-token flow works |
| Admin profile | Reports admin role without exposing password |
| Unauthenticated catalog mutation | 401 |
| Ordinary user calls each admin route | 403 |
| Administrator calls those routes with valid input | Existing operation succeeds |
| Role lookup fails | Administrative operation is blocked |
| Administrator role removed while JWT remains valid | Next administrative request is denied |
| Delete ordinary account | Existing deletion and session cascade succeed |
| Delete last administrator | 409, account remains |
| Concurrent deletion of two administrators | At least one remains |
| Routine deployment after bootstrap secrets are removed | Existing migration/build workflow succeeds |

- [ ] Run `go build ./...` after the changes.
- [ ] Run the relevant Go tests and locally verify both migration directions against a disposable database.
- [ ] Verify the workflow on a non-production database before first production provisioning.

## 10. Recovery and future administration

Bootstrap creates an administrator only when none currently exists. Losing the password while an administrator account exists requires a separate operator-controlled password reset procedure. If future requirements include inviting or promoting additional administrators, implement authenticated admin management and coordinate any membership changes with the repository lock. A recovery command can reuse the CLI structure and bcrypt hashing when that feature is implemented.

## 11. File checklist

| File | Planned work |
|---|---|
| `migrations/000014_add_user_role.up.sql` and `.down.sql` | Add and remove role schema |
| `internal/types/user.go` | Role, registration input, profile response |
| `internal/types/errors.go` | Bootstrap and last-admin errors |
| `internal/repository/repository.go` | Bootstrap repository contract |
| `internal/repository/postgres/user_repo.go` | Transactional bootstrap, role retrieval and safe deletion |
| `internal/service/auth.go` | Enforce regular registration role |
| `internal/service/admin.go` | Validate and hash bootstrap credentials |
| `cmd/admin/main.go` | Operator CLI and CI mode |
| `internal/middleware/auth.go` | Admin authorization |
| `cmd/api/main.go` | Wire role lookup dependency |
| `internal/handlers/auth.go` | Registration input and last-admin error handling |
| `internal/handlers/video.go` | Admin-only media mutations |
| `internal/handlers/tv.go` | Admin-only TV catalog mutations |
| `.github/workflows/bootstrap-admin.yml` | Manual provisioning job |
| `Makefile` | Optional local convenience target |
