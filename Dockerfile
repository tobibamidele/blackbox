# One image for all binaries and the built web app. Compose and Brimble pick the command.
# The default process is the API; deploy the background worker with /app/worker as its start command.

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
RUN CGO_ENABLED=0 go build -o /out/ ./cmd/api ./cmd/worker ./cmd/probe

FROM gcr.io/distroless/static-debian12
COPY --from=build /out/ /app/
COPY --from=web /web/dist /app/web
WORKDIR /app
ENV WEB_DIR=/app/web
CMD ["/app/api"]
