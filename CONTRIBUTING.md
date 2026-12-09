# Contributing to Smoker

Thank you for contributing to **Smoker**! This guide covers the local development workflow, architecture standards, and verification steps required before opening a Pull Request.

## Prerequisites

- **Docker** & **Docker Compose v2** (`docker compose version`)
- **Go 1.24+** *(optional — all Go checks can run inside Docker via `Makefile`)*
- **Node.js 22+** *(optional — all frontend checks can run inside Docker via `Makefile`)*

## Local Development Setup

1. Create a local environment file from the template:
   ```bash
   cp .env.example .env
   ```
2. Build and start the full development stack:
   ```bash
   docker compose up -d --build
   ```

## Coding & Architecture Standards

1. **OpenAPI 3.1 Contract (`api/openapi.yaml`)**:
   - Any addition or change to REST API request/response schemas must be reflected in [`api/openapi.yaml`](api/openapi.yaml) and regenerated into `web/src/lib/api-schema.d.ts` via `make codegen`.
2. **Go Backend (`cmd/`, `internal/`)**:
   - Code must pass `go vet ./...` and concurrency tests (`go test -race ./...`) without warnings or races.
   - Always use parameterized SQL queries (`$1, $2, ...`) for database operations in `internal/central/db/`.
   - Preserve role boundaries (`admin`, `operator`, `readonly`), IP ACL middleware, Origin CSRF validation, and `TrustedProxyMatcher` hygiene when adding or changing endpoints.
3. **Next.js 15 Frontend (`web/`)**:
   - Code must pass `npm run lint`, `npx tsc --noEmit`, and `npm test -- --run` cleanly.
   - Maintain feature parity across both **Dashboard (`/`)** and **NOC TV Display (`/tv`)** scopes whenever updating shared telemetry components (`SmokeChartPanel`, `TargetZoomModal`, `MtrSnapshotsPanel`, target cards, keyboard shortcuts, or branding settings).
   - Changes to chart math, canvas rendering, or PNG export (`smoke-math.ts`, `smoke-canvas.ts`, `SmokeChartPanel.tsx`, `export-chart-png.ts`, `MiniSparkline.tsx`) must include Vitest unit tests verifying calculations and canvas output.

## Pre-Pull Request Verification Checklist

Run the Docker-based verification suite via [`Makefile`](Makefile) before pushing:

```bash
# 1. Go vet & unit tests with race detector
make test-go

# 2. Frontend lint, TypeScript typecheck & Vitest unit tests
make test-web

# 3. Full verification (Compose config validation + builds + Go & Web tests)
make verify
```

*(If modifying database queries, migrations, or TimescaleDB continuous aggregates, also run `make test-int`.)*
