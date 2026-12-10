# One image for all binaries and the built web app. SERVICE picks the process:
# api (default, serves the API and web UI), worker, or probe.
# The Alpine runtime keeps a shell and CA certificates for platform health checks and debugging.

FROM oven/bun:1.4.2 AS web
WORKDIR /web
# The build needs devDependencies (vite, typescript), so install the full frozen lockfile.
COPY web/package.json web/bun.lock ./
RUN bun install --frozen-lockfile
COPY web/ ./
RUN bun run build

FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /out/ ./cmd/api ./cmd/worker ./cmd/probe ./cmd/entrypoint

FROM alpine:3.20
RUN apk add --no-cache ca-certificates tzdata
COPY --from=build /out/ /app/
COPY --from=web /web/dist /app/web
WORKDIR /app
ENV WEB_DIR=/app/web SERVICE=api
ENTRYPOINT ["/app/entrypoint"]
