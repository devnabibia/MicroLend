# MicroLend deployment

## Render (recommended)

1. Push this repository to GitHub and create a new Blueprint in Render.
2. Select this repository and let Render read `render.yaml`.
3. Add a managed PostgreSQL database in Render (or use an existing PostgreSQL 14+ database).
4. Copy the database's **Internal Database URL** into the web service's `DATABASE_URL` environment variable. Keep the database and web service in the same Render region.
5. Set the required `ADMIN_PASSWORD` secret when prompted. Use a unique password of at least 12 characters.
6. Deploy. Render generates `JWT_SECRET`. The Go API creates the `microlend_state` table automatically on startup.
7. Open the service URL. The React application and Go API are served by the same service.

When `DATABASE_URL` is configured, PostgreSQL is used for persistent application state. If it is absent, the app falls back to `DATA_FILE` JSON-file storage. Do not configure both expecting automatic data migration: existing JSON data is not imported into PostgreSQL automatically.

## Local production-style run

```bash
docker build -t microlend .
docker run --rm -p 8080:8080 \
  -e DATABASE_URL='postgres://USER:PASSWORD@HOST:5432/DATABASE?sslmode=require' \
  -e ADMIN_PASSWORD='replace-with-a-strong-password' \
  -e JWT_SECRET='replace-with-a-random-secret-at-least-32-characters' \
  microlend
```

For local development without PostgreSQL, leave `DATABASE_URL` unset and the app uses `DATA_FILE` (default `data.json`).

## Data and operational limitations

- PostgreSQL currently stores the application's complete state as one JSONB snapshot row. This is a first persistence migration that keeps the existing Go loan logic intact; it is **not yet a normalized relational schema**.
- Run only one application instance with this snapshot storage. Multiple instances can overwrite one another's state. A normalized, transaction-oriented schema is required before horizontal scaling or high-volume production use.
- Existing JSON data is not automatically migrated. Back up the JSON file and plan an explicit import before switching an existing installation to PostgreSQL.
- Back up the database regularly and test restoring backups.
- Money is currently represented as `float64`; migrate to integer minor currency units before processing material customer funds.
- Change the initial administrator password immediately after first login.
- Configure HTTPS at the hosting provider and restrict staff access to trusted users.
- SMS reminders are prepared for staff; the system does not send messages automatically.


## PostgreSQL schema migration status

At startup, the API applies the embedded migration at `backend/migrations/001_normalized_schema.sql`. The migration is recorded in `schema_migrations` and guarded by a PostgreSQL advisory transaction lock. It creates relational tables for borrowers, loans, installments, repayments, repayment allocations, staff accounts and audit logs, with foreign keys, uniqueness rules, checks and indexes. Monetary columns use `NUMERIC(18,2)`.

**Transition warning:** the API still reads and writes its existing `microlend_state` JSONB snapshot. The normalized tables are schema groundwork only; this migration does not backfill existing snapshot data or switch application reads/writes to relational tables. Do not treat normalized persistence as complete yet. The next stage is a tested import/backfill and transactional repository cutover.
