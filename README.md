# MicroLend – Microfinance Loan Management System

Go REST API (standard library only) + React (Vite) frontend.

## Features
- **Staff login & roles** – `officer` (register borrowers, apply, record repayments), `manager` (+ approve / reject / disburse, audit log), `admin` (+ staff accounts)
- **Four-eyes rule** – a manager cannot approve a loan they created (admin override)
- **Audit trail** – every login, registration, application, approval, disbursement and repayment is logged with user and time
- **Borrower registration** – unique national ID, contact and income details; search in the UI
- **Loan workflow** – pending → approved/rejected → disbursed → completed; one open loan per borrower
- **Repayment schedules** – weekly / biweekly / monthly, flat or reducing-balance interest
- **Repayments** – oldest installment first: penalty → interest → principal; overpayment refused
- **Penalties** – daily % of the overdue (principal + interest), capped per installment (defaults 0.1%/day, 50%); set per loan
- **Repayment reversal** (manager) – bounced payments are reversed with a reason; the schedule, penalties and later allocations are recalculated by replaying the remaining payments, and a completed loan reopens
- **Loan write-off** (manager) – records the outstanding amount, stops penalty accrual and blocks further repayments; shown on the dashboard
- **Reminders** – overdue and soon-due installments with ready-to-send SMS text (copy or open in your SMS app; nothing is sent automatically)
- **Tracking & reports** – balances, arrears, days overdue, next due, progress, overdue list, portfolio-at-risk
- **"As of" date** – recalculate penalties/arrears for any date
- **CSV export** – loans list, repayment schedule, audit log
- **Security** – PBKDF2-SHA256 password hashing, signed expiring tokens (12h), login lockout after 5 failures
- Persistence adapters for PostgreSQL, Firebase Firestore, and local JSON development storage
- PostgreSQL normalized tables with transactional writes and migration support
- Unit/API tests plus PostgreSQL integration tests (`go test ./...` with `DATABASE_URL`)

## Run (development)
```bash
# Backend (Go 1.22+)
cd backend
ADMIN_PASSWORD='choose-a-password' JWT_SECRET='a-long-random-string' go run .

# Frontend (Node 18+)
cd frontend
npm install
npm run dev        # http://localhost:5173 (proxies /api -> :8080)
```
First start creates an `admin` account (password from `ADMIN_PASSWORD`; default `admin12345` for local development only – change it
under *Account*). Production requires `ADMIN_PASSWORD` and persistent storage. Then add officers/managers under *Staff*.

## Run (single binary, production)
```bash
cd frontend && npm install && npm run build
cd ../backend && go build -o microlend .
STATIC_DIR=../frontend/dist JWT_SECRET=... ADMIN_PASSWORD=... ./microlend   # UI + API on :8080 (API under /api)
```
Put it behind HTTPS (e.g. Caddy/nginx). Without `JWT_SECRET`, a random secret is used and everyone is signed out on restart.

## Environment variables
`PORT` (8080) · `DATABASE_URL` (PostgreSQL) · `FIREBASE_PROJECT_ID` and `FIREBASE_SERVICE_ACCOUNT_JSON` (optional Firestore adapter) · `DATA_FILE` (local development only) · `STATIC_DIR` · `JWT_SECRET` · `ADMIN_USERNAME` · `ADMIN_PASSWORD` · `APP_ENV` · `CORS_ORIGIN` (comma-separated exact origins; same-origin by default)

## API (all except login need `Authorization: Bearer <token>`)
| Method | Path | Min role |
|---|---|---|
| POST | `/auth/login` | public |
| GET / POST | `/auth/me` · `/auth/password` | officer |
| GET / POST | `/users`, `/users/{id}/active` | admin |
| GET | `/audit?limit=` | manager |
| POST/GET | `/borrowers`, `/borrowers/{id}`, `/borrowers/{id}/loans` | officer |
| POST/GET | `/loans`, `/loans/{id}` (`?status=`) | officer |
| POST | `/loans/{id}/approve` · `/reject` · `/disburse` | manager |
| GET | `/loans/{id}/schedule` · `/penalties` · `/tracking` (`?as_of=YYYY-MM-DD`) | officer |
| POST/GET | `/loans/{id}/repayments` | officer |
| POST | `/loans/{id}/repayments/{rid}/reverse` · `/loans/{id}/writeoff` (body: `{"reason": "..."}`) | manager |
| GET | `/reminders?days=7` | officer |
| GET | `/overdue`, `/portfolio` | officer |

## Known limits / next steps
- Financial precision has been hardened for core lending operations: schedule generation, penalty accrual, repayment allocation, loan tracking, portfolio totals, and report aggregation use integer cents. Loan principal and repayment inputs reject sub-cent values, and repayment overpayments are checked against cent-accurate balances. API and persisted model fields still use `float64` at the JSON/storage boundary, and a full legacy-data reconciliation plus broader financial review is still required before production use.
- Production startup now refuses local JSON-only storage. Configure `DATABASE_URL` or Firebase credentials; JSON files are for local development only.
- Tokens are not revocable before expiry (disabling a user does block them immediately).
- No loan restructuring/top-ups, recoveries on written-off loans, or automatic SMS/email sending (needs a gateway such as Africa's Talking / Twilio).
