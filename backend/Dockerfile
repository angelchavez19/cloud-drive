FROM golang:1.26-alpine AS builder
WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /clouddrive-api ./cmd/server

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /clouddrive-api /clouddrive-api

EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/clouddrive-api"]
