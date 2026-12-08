# MicroLend deployment

## Render (recommended)

1. Push this repository to GitHub and create a new Blueprint in Render.
2. Select this repository and let Render read `render.yaml`.
3. Add a managed PostgreSQL database in Render (or use an existing PostgreSQL 14+ database).
4. Copy the database's **Internal Database URL** into the web service's `DATABASE_URL` environment variable. Keep the database and web service in the same Render region.
5. Set the required `ADMIN_PASSWORD` secret when prompted. Use a unique password of at least 12 characters.
6. Deploy. Render generates `JWT_SECRET`. The Go API creates the `microlend_state` table automatically on startup.
7. Open the service URL. The React application and Go API are served by the same service.

When `DATABASE_URL` is configured, PostgreSQL is used for the legacy snapshot state. If it is absent, the app falls back to `DATA_FILE` JSON-file storage. Existing JSON files are not imported automatically.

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

- Normal application reads and writes still use the legacy JSONB snapshot. The normalized tables are being populated incrementally and are not yet the authoritative source of truth.
- Run only one application instance with this snapshot storage. Multiple instances can overwrite one another's state. A normalized, transaction-oriented schema is required before horizontal scaling or high-volume production use.
- Existing JSON files are not automatically imported into PostgreSQL. The explicit normalized backfill command only copies a snapshot that is already loaded from PostgreSQL; it does not import an external JSON file.
- Back up the database regularly and test restoring backups.
- Money is currently represented as `float64`; migrate to integer minor currency units before processing material customer funds.
- Change the initial administrator password immediately after first login.
- Configure HTTPS at the hosting provider and restrict staff access to trusted users.
- SMS reminders are prepared for staff; the system does not send messages automatically.


## PostgreSQL schema migration status

At startup, the API applies the embedded migration at `backend/migrations/001_normalized_schema.sql`. The migration is recorded in `schema_migrations` and guarded by a PostgreSQL advisory transaction lock. It creates relational tables for borrowers, loans, installments, repayments, repayment allocations, staff accounts and audit logs, with foreign keys, uniqueness rules, checks and indexes. Monetary columns use `NUMERIC(18,2)`.

**Transition warning:** the API still reads and writes its existing `microlend_state` JSONB snapshot. After a snapshot is already present in PostgreSQL, run the one-off backfill command below to copy its borrowers, loans, schedules, repayments, allocations, staff accounts and audit events into normalized tables. The command is idempotent and leaves the original snapshot untouched. It does not yet switch normal application reads/writes to normalized tables.

### Backfill an existing PostgreSQL snapshot

Run this as a one-off task using the same image and `DATABASE_URL` as the service:

```bash
docker run --rm \\
  -e DATABASE_URL='postgres://USER:PASSWORD@HOST:5432/DATABASE?sslmode=require' \\
  microlend --backfill-normalized
```

The command exits after printing imported record counts. It requires a snapshot already stored in the `microlend_state` table. It is safe to rerun after a partial failure. Keep a database backup before running it.

Repayment persistence note: when PostgreSQL is enabled, recording a repayment now writes the normalized borrower/loan/schedule/repayment records and the legacy JSONB snapshot in one database transaction. If either write fails, neither is committed and the API returns an error rather than acknowledging an incomplete repayment.
