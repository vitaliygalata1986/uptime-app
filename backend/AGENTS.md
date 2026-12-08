# Backend Guidelines

## Project Structure

This is the Go module `uptime-app/backend`. The entry point is `cmd/api/main.go`; place future private application packages in `internal/`.

The entry point validates configuration, opens PostgreSQL, applies embedded Goose SQL migrations, wires module handlers, then starts `net/http`. `internal/config/` owns settings, `internal/store/` owns GORM models and transactions, `internal/auth/` owns passwords/JWT/sessions and auth HTTP handlers (including refresh cookies and auth error mapping), and `internal/health/` owns the database readiness handler. `internal/httpapi/` only assembles routes and applies shared HTTP guards, CORS and IP limits. `internal/httpx/` provides shared strict JSON decoding, response helpers and authenticated user ID context, without module dependencies. The Next.js frontend calls auth endpoints with credentials and Bearer access tokens. `internal/monitor/` owns monitor creation and listing through authenticated `POST/GET /api/monitors` and owner-scoped updates and deletion through `PATCH/DELETE /api/monitors/{id}`; user IDs come from `auth.Handler.RequireUser`, never request bodies. Migration `00004_monitors.sql` stores URL, owner and a positive integer interval in seconds (up to 2147483647). The API schedules public HTTP(S) checks with PostgreSQL leases. Monitor history stores rolling minute and hour counters.

Keep each module's controllers in its own `handler.go` alongside its service code (for example, `internal/auth/handler.go` and `internal/health/handler.go`); register them in `internal/httpapi/` and construct dependencies in `cmd/api/`. Do not put module request handling, service calls or database readiness queries back in `httpapi`, and do not import `httpapi` from modules. Keep cookie tests alongside the auth handler; route/guard tests and cross-module API integration tests stay in `httpapi`.

Monitor creation is limited to 100 records per owner. Keep quota checking and insertion atomic under the owner row lock in `store.CreateMonitor`. Lists use keyset pagination on `(created_at, id)`, 20 records per page, and always filter by the authenticated owner. Register routes by HTTP method, using that table for CORS and `Allow`. Monitor POST/PATCH/DELETE are each limited to 10 requests per user per minute and GET to 60 after authentication; counters are process-local, while the database quota persists.

The auth module also owns the current user's profile: `GET /api/auth/me` returns the public user including `name` and `avatar_url`; `PATCH /api/auth/profile` accepts only `name` (trimmed, 1–100 Unicode characters, no controls) and derives the user ID from the access JWT. Multipart `POST /api/auth/avatar` accepts a JPEG/PNG file and optional name, saves both together, and serves local files through `GET /uploads/avatars/<file>`. `internal/auth/handler.go` owns upload/file HTTP handlers; `internal/auth/avatar.go` owns image validation and delegates storage to `internal/upload/storage.go`; `AVATAR_DIR` defaults to `uploads/avatars`, and Compose persists files in `avatar_data`. `internal/upload/handler.go` owns authenticated multipart `POST /api/uploads` (one `file`, any type, up to 20 MiB) and public attachment downloads at `/uploads/files/<file>`. `UPLOAD_DIR` defaults to `uploads/files`; Compose stores both folders in the existing `avatar_data` volume. Keep generic upload code independent of auth; `auth.Handler.RequireUser` protects the route in `httpapi`. Schema changes use additive Goose migrations; existing accounts start with an empty name.

## Development Commands

Run commands from `backend/` with Go 1.27+; Docker builds use Go 1.27.3 without changing the system toolchain:

- `go run ./cmd/api`: start the API with exported configuration including `DATABASE_URL`; `.env` is read by Compose, not the binary.
- `go build -o bin/api ./cmd/api`: compile the backend binary.
- `go vet ./...`: run static analysis.
- `go generate .`: regenerate the checked-in Swagger/OpenAPI 2.0 contract and Go registration in `docs/` with pinned swaggo. Update handler annotations and DTOs together; Swagger UI is served at `/swagger/index.html` and its contract at `/swagger/doc.json`.
- `npm --prefix .. run docs:redoc`: generate `docs/redoc.html` from the current `docs/swagger.json` with pinned Redocly CLI (Node.js 22.13+ or 24+, npm 10+). Run after `go generate .` when the contract changes.
- `go test -race ./...`: run unit tests; integration tests skip explicitly unless `TEST_DATABASE_URL` is set to a separate test PostgreSQL.
- `docker compose -f ../compose.yaml --env-file .env up --build -d`: run API and persistent PostgreSQL 18. Prepare `.env` from `.env.example`; see [README.md](README.md) for setup details. Never commit `.env` or secrets.
- `docker compose -p uptime-auth-tests -f ../compose.test.yaml up --build --abort-on-container-exit --exit-code-from tests`: build, vet and run all tests against an isolated PostgreSQL in Docker.
- `docker compose -p uptime-auth-tests -f ../compose.test.yaml down`: remove the temporary test containers after checks.

Alternatively, from the repository root, run `docker compose --env-file backend/.env up --build -d`. PostgreSQL has no published host port and persists in a named volume.

The current local `.env` sets `API_PORT=8081`: the host API URL is `http://localhost:8081`, with readiness at `http://localhost:8081/healthz`. Compose and `.env.example` default to host port 8080; Compose sets the container's `HTTP_ADDR=:8080` independently of `API_PORT`. Check `.env` before choosing or reporting the host URL. The 18080 address in [the 2026-10-30 verification report](../docs/tmp/reports/auth-verification.md) is historical.

## Read Development Data with PostgreSQL MCP

Use the `postgres` MCP server to inspect the project's development database (`uptime`). Use `mcp__postgres__list_objects` for tables in the `public` schema and `mcp__postgres__get_object_details` for columns and constraints. Run read-only SQL with `mcp__postgres__execute_sql`, passing the query in the `sql` argument.

To verify the connected database and count registered users, run:

```sql
SELECT current_database() AS database, COUNT(*) AS user_count
FROM public.users;
```

When inspecting rows, select only the columns you need and use `LIMIT` for samples. Keep password hashes and tokens out of query results.

## Coding Style & Naming

Format Go code with `gofmt`. Use lowercase package names and PascalCase for exported identifiers. Keep executable startup in `cmd/api/` and application logic in focused packages under `internal/`.

For schema or data migrations, follow [the migration guide](../docs/guides/migrations.md) for file layout, SQL templates, application steps, verification and recovery.

Keep ORM calls in `internal/store/` and use public DTOs in responses. Change schema through new versioned SQL migrations, never `AutoMigrate`. Refresh rotation must lock the session, re-read the token and commit reuse revocation before returning `401`; returning that error from a GORM transaction callback would roll back revocation. Keep access TTL at 15 minutes and session expiry fixed at 24 hours from login. Do not trust proxy headers for rate limiting by default.

## API Documentation

- Add swaggo annotations to the module controller for every new HTTP route and method. Describe parameters and their requiredness, request and response DTOs, content types, success and error responses, and authentication requirements.
- Update annotations and DTOs whenever a route's path, method, parameters, validation, authentication or response contract changes. Remove obsolete annotations when removing a route.
- After any API contract change, run `go generate .` from `backend/` using the pinned generator in `generate.go`, then `npm --prefix .. run docs:redoc`. Include the regenerated `docs/docs.go`, `docs/swagger.json`, `docs/swagger.yaml` and `docs/redoc.html` with the source changes; never edit generated files manually.
- Check that the regenerated contract matches the registered routes and current handler behavior. Run the backend checks described below and `git diff --check` before submitting changes.

## Testing

Use Go's standard `testing` package. Add tests alongside the code as `*_test.go`, using `TestName` functions. No coverage threshold is configured. Run build, vet and race tests when changing backend code. Use the independent `compose.test.yaml` project for database integration tests; never point tests at application data. Integration tests create independent schemas in a separate test DB; without that DB, report them as skipped. Verify HTTP through the published API port and persistence across container restarts separately. `/healthz` checks HTTP and database readiness. Run `git diff --check` from the repository root before submitting changes.
