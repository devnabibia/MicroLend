# MicroLend deployment

## Render (recommended)

1. Push this repository to GitHub and create a new Blueprint in Render.
2. Select this repository and let Render read `render.yaml`.
3. Set the required `ADMIN_PASSWORD` secret when prompted. Use a unique password of at least 12 characters.
4. Deploy. Render generates `JWT_SECRET` and mounts a persistent disk at `/data`.
5. Open the service URL. The React application and Go API are served by the same service.

The Docker image builds the React/Vite frontend, compiles the Go API, and serves both from port 8080. The persistent disk stores `/data/data.json`; do not remove or detach it unless you have backed up the data.

## Local production-style run

```bash
docker build -t microlend .
docker run --rm -p 8080:8080 \
  -e ADMIN_PASSWORD='replace-with-a-strong-password' \
  -e JWT_SECRET='replace-with-a-random-secret-at-least-32-characters' \
  -v microlend-data:/data microlend
```

## Important production notes

- Change the initial administrator password immediately after first login.
- Back up the persistent data volume regularly and test restoring backups.
- The current backend persists a JSON snapshot. It is suitable for a small pilot, but a production lending operation should migrate to PostgreSQL, use integer minor currency units, and add automated backup/restore procedures before handling material customer funds.
- Configure HTTPS at the hosting provider and restrict staff access to trusted users.
- SMS reminders are prepared for staff; the system does not send messages automatically.
