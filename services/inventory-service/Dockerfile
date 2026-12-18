# syntax=docker/dockerfile:1.7
# Build context: this folder plus --build-context contracts=contracts (Compose:
# additional_contexts). The event contracts are copied in: the service writes with exactly
# these schemas (looked up in Schema Registry by content, never auto-registered).
FROM golang:1.26.12 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/inventory-service ./cmd/inventory-service

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/inventory-service /inventory-service
COPY --from=build /src/migrations /migrations
COPY --from=contracts events /contracts/events
USER nonroot:nonroot
EXPOSE 8083
ENTRYPOINT ["/inventory-service"]
