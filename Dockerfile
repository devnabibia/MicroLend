FROM node:20-alpine AS frontend
WORKDIR /src/frontend
COPY frontend/package*.json ./
RUN npm ci
COPY frontend/ ./
RUN npm run build

FROM golang:1.23-alpine AS backend
WORKDIR /src/backend
# Resolve and record dependency checksums before compiling. This also makes
# Docker builds succeed when a repository checkout is missing go.sum.
COPY backend/go.mod ./
RUN go mod download
COPY backend/ ./
RUN go mod tidy && go mod verify && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/microlend .

FROM alpine:3.20
RUN addgroup -S app && adduser -S app -G app && mkdir -p /app/frontend /data && chown -R app:app /data
WORKDIR /app
COPY --from=backend /out/microlend ./microlend
COPY --from=frontend /src/frontend/dist ./frontend/dist
ENV PORT=8080 STATIC_DIR=/app/frontend/dist DATA_FILE=/data/data.json
EXPOSE 8080
USER app
ENTRYPOINT ["./microlend"]
