# One image for all binaries; compose picks the command.
FROM golang:1.23 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -o /out/ ./cmd/api ./cmd/worker ./cmd/probe

FROM gcr.io/distroless/static-debian12
COPY --from=build /out/ /app/
WORKDIR /app
