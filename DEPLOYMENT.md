# MicroLend deployment

## Persistent storage + Render

Production startup now refuses to run with local JSON-only storage because Render's container filesystem is not a durable database. Configure either Firebase Firestore or PostgreSQL before deploying.

MicroLend uses Firebase Cloud Firestore for persistent application state. The Go API stores its current application snapshot in the Firestore document `microlend/state`.

### 1. Create the Firebase project

1. Open the [Firebase Console](https://console.firebase.google.com/) and create a project.
2. In **Build → Firestore Database**, create a database in production mode and choose a region close to your Render service.
3. Open **Project settings → Service accounts** and generate a private key for a service account. Keep this JSON private.

### 2. Configure Render

1. Create a Render Web Service from this GitHub repository and select the `master` branch.
2. Use the repository's `render.yaml` Blueprint settings (Docker runtime, health check at `/health`).
3. Set these environment variables in Render:
   - `FIREBASE_PROJECT_ID`: the Firebase project ID.
   - `FIREBASE_SERVICE_ACCOUNT_JSON`: the complete service-account JSON contents. Add it as a secret; never commit it to Git.
   - Alternatively, configure `DATABASE_URL` with a PostgreSQL connection string. If both database options are present, Firebase currently takes precedence.
   - `ADMIN_PASSWORD`: a unique password of at least 12 characters.
   - `JWT_SECRET`: generate a random secret of at least 32 characters.
4. Deploy. The API verifies the configured database on startup and creates the initial administrator account if the database has no users.

### 3. Firestore access rules

The Go server uses the Firebase service account through Google Application Credentials. Do not expose Firestore client credentials in the browser. Keep the service account private and restrict who can edit Render environment variables.

#For a separately hosted frontend, set `CORS_ORIGIN` to a comma-separated list of exact trusted origins (for example, `https://app.example.com`). Same-origin deployments do not need this setting. Wildcard CORS is no longer the default.

## Local run

Set `FIREBASE_PROJECT_ID` and `FIREBASE_SERVICE_ACCOUNT_JSON` in your environment, then run:

```powershell
cd backend
go mod tidy
go run .
```

For local development without Firebase, leave the Firebase variables unset and the app uses its local JSON file. Do not use local file storage for a public production deployment.

## Storage design and current limits

- The current implementation stores the complete application snapshot in one Firestore document at `microlend/state`. Firestore documents have a 1 MiB size limit, and a single document is not appropriate for high write concurrency or a large lending portfolio.
- This is a migration step to Firebase persistence, not yet a fully normalized Firestore data model. Before scaling to many concurrent staff or a substantial loan book, split borrowers, loans, repayments, users and audit events into separate collections and use Firestore transactions for multi-record operations.
- Existing PostgreSQL data is not automatically copied into Firestore. Export and validate it before switching a live installation.
- Money is currently represented as Go `float64`; migrate to integer minor currency units before processing material customer funds.
- Back up Firestore regularly and test restoring backups.
- Change the initial administrator password immediately after first login.
- Configure HTTPS at the hosting provider and restrict staff access to trusted users.
- SMS reminders are prepared for staff; the system does not send messages automatically.

## Legacy PostgreSQL code

The repository retains its previous PostgreSQL migration and integration-test code for now, but the Render configuration and runtime prefer Firebase when `FIREBASE_SERVICE_ACCOUNT_JSON` is configured. Remove the legacy PostgreSQL path after the Firestore migration and data-validation work is complete.
