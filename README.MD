# Sistem Apotek Sumber Waras

Web application for pharmacy inventory control, PBF supplier receiving, automatic FEFO point-of-sale checkout, sales returns, blind stock opname, and gross profit reporting.

## Tech stack

- Backend: Go 1.27 (`net/http` `ServeMux`, `html/template`, `embed.FS`)
- Database: PostgreSQL 17 with `github.com/jackc/pgx/v5` (`pgxpool`)
- Frontend: Bootstrap 5.3, custom CSS (`DESIGN.MD`), Phosphor Bold icons, plain Vanilla JS
- Containers: Docker and Docker Compose (`Dockerfile`, `compose.yaml`)

## Current repository state

- Sign in at `/login` and sign out via `POST /logout`.
- Dashboard and reporting pages are available at `/` (Beranda), `/laporan/stok` (batch stock, quick 3-zone expiry pills, and owner-only valuation/CSV; `/laporan/hampir-ed` redirects to the corresponding zone filter), `/laporan/batch/{id}` (batch mutation audit), and `/laporan/laba-kotor` (gross profit and CSV export, `pemilik` only).
- `migrations/001_init_schema.sql` defines all 19 PostgreSQL tables and seeds the three roles and demo owner. `migrations/002_seed_satuan.sql` seeds the default units, and `migrations/003_seed_sample_data.sql` seeds realistic demo data (staff/cashier accounts, PBFs, medicines, 3-zone batches, POS sales, shift, pending return, and pending opname).
- Master data pages are available at `/obat` (medicines, packaging units, conversions, and selling prices), `/satuan` (add and inline-rename units, `staf` and `pemilik`, accessed from Data Obat), `/pbf` (PBF distributors, `staf` and `pemilik`), `/karyawan` (employee accounts, `pemilik` only), and `/akun` (own profile and password change via the sidebar profile footer, all roles).
- PBF batch receiving is available at `/penerimaan` (invoice list) and `/penerimaan/baru` (new invoice form) (`staf` and `pemilik`, with persisted prices/totals and invoice cancellation restricted to `pemilik`).
- POS checkout with automatic FEFO, receipt history, printable receipts, and void workflows are available at `/pos`, `/pos/riwayat`, and `/pos/struk/{id}` (`kasir` and `pemilik`, with HPP/gross profit omitted for `kasir`).
- Cashier shift management is available at `/shift` (`kasir` and `pemilik`, with owner cashier-duty confirmation).
- Sales returns and owner refund approval are available at `/retur`, `/retur/baru`, and `/retur/{id}` (`kasir` and `pemilik`, with approve/reject restricted to `pemilik`).
- Blind stock opname and owner variance approval are available at `/opname`, `/opname/{id}/hitung`, and `/opname/{id}` (`staf` and `pemilik`, hiding `stok_sistem` and variances during blind counting and for `staf`).
- `preview/index.html` provides a static local HTML preview with sample data.

## Getting started

### Prerequisites

- Go 1.27 or newer
- Docker and Docker Compose (or a local PostgreSQL 17 server)

### 1. Create `.env`

From the project root, copy `.env.example` to `.env` (`Copy-Item .env.example .env` in PowerShell):

```sh
cp .env.example .env
```

### 2. Run the application

For local Go development, start PostgreSQL and wait for it to accept TCP connections:

```sh
docker compose up -d --wait db
go run .
```

Go loads `.env` from the working directory. Variables already exported in the shell take precedence. The app requires a reachable PostgreSQL database and listens on `http://localhost:8080` by default; change `PORT` for a direct run. If you change the published `DB_PORT` or database credentials, update `DB_DSN` to match. URL-encode any reserved characters in the DSN's username or password.

To run both services in Docker instead:

```sh
docker compose up --build
```

Set `APP_HOST_PORT` to change the URL on your machine. The app still listens on `8080` inside the container and reaches PostgreSQL at `db:5432`, independent of `DB_PORT` and the local `DB_DSN`.

Compose applies every file in `migrations/` in name order on the first database start with an empty volume. For a manually provisioned PostgreSQL 17 database, apply the SQL yourself and set `DB_DSN` to that database before running Go.

### 3. Deploy with Dokploy

Use `docker-compose.dokploy.yml` as the **Compose Path** in Dokploy:

- Set **Environment Variables** in Dokploy: `POSTGRES_PASSWORD`, `SESSION_SECRET`, and optionally `POSTGRES_USER` / `POSTGRES_DB` (`APP_ENV` defaults to `production`).
- Add a **Domain** pointing to service `app`, container port `8080` (Traefik terminates HTTPS over `dokploy-network`, while PostgreSQL stays private on the internal network).
- On a fresh volume, PostgreSQL automatically runs `migrations/001_init_schema.sql`, `002_seed_satuan.sql`, and `003_seed_sample_data.sql`.

### Local demo accounts

All 3 demo accounts (one per role) share the same public demo password (`password`) and are intended only for local or demo deployments:

- `pemilik` (Pemilik Demo)
- `staf` (Budi Santoso, Staf Demo)
- `kasir1` (Siti Rahma, Kasir Demo)

Use `APP_ENV=development` for local HTTP; production mode requires HTTPS for the session cookie.

If your local database volume already exists, Compose will not rerun initialization. To load the units and demo sample data into an existing database without recreating the volume, run:

```sh
docker compose exec db sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -f /docker-entrypoint-initdb.d/002_seed_satuan.sql -f /docker-entrypoint-initdb.d/003_seed_sample_data.sql'
```

### Protect module routes

Wrap a module handler with `middleware.Require(accounts, handler, auth.RolePemilik)` to allow only the owner, or pass multiple allowed roles from the PRD. Omit the role list for routes available to all three roles. A wrapped handler can read the current identity with `middleware.CurrentUser(r.Context())`. The middleware checks the current role and active status on every request, so role changes apply to existing sessions.

### Open the static UI preview

Open `preview/index.html` directly in a browser. No backend or database is required for the preview.

## Project structure

- `main.go`, `go.mod`, `go.sum`: Go module entry point and HTTP server
- `Dockerfile`, `compose.yaml`, `.dockerignore`: Container build, local services, and build-context exclusions
- `internal/`: Module packages (`db`, `middleware`, `view`, `auth`, `obat`, `penerimaan`, `pos`, `retur`, `opname`, `laporan`)
- `templates/`: Server-rendered HTML templates
- `static/`: Vendored Bootstrap 5.3, Phosphor Bold, Roboto, custom CSS, and JS
- `migrations/`: PostgreSQL 17 schema and initial demo data
- `preview/`: Standalone HTML/CSS/JS UI preview
- `references/go-class/`: Go and `html/template` coding style reference
- `docs/`: Course specification PDFs

## Documentation

| File | Purpose |
| :--- | :--- |
| [PRD.MD](PRD.MD) | Product requirements, RBAC rules, workflows, and directory structure |
| [DATABASE.MD](DATABASE.MD) | 19-table PostgreSQL 17 schema, constraints, indexes, and ERD |
| [DESIGN.MD](DESIGN.MD) | Project design guide and Bootstrap 5.3 rules |
| [WEBSITE-GUIDELINES.md](WEBSITE-GUIDELINES.md) | Interface copy, validation, and code hygiene rules |
| [AGENTS.MD](AGENTS.MD) | Operating rules and skill requirements for AI coding agents |

## Team ownership

| Member | Module |
| :--- | :--- |
| Steven Bong (Chair) | Project scaffold, DB pool, RBAC middleware, returns, opname |
| Zerafica Adhyasti Dinar Patriawan | Master medicines, units, conversions, employee accounts |
| Tyas Sekar Arum | Home dashboard, batch stock reports, expiry alerts, gross profit |
| Muh Fachreza Nur Rachman | PBF distributors and batch receiving |
| Nadya Kamiila Rahmadiansyah | POS checkout, automatic FEFO, voids, receipts |
