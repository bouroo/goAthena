# Distroless, non-root. Build stage compiles the two binaries; run stage carries
# no shell, no package manager, and only the game data it needs.
FROM golang:1.27-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ENV CGO_ENABLED=0
RUN GOFLAGS=-trimpath go build -ldflags="-s -w" -o /out/goathena ./cmd/goathena \
 && GOFLAGS=-trimpath go build -ldflags="-s -w" -o /out/healthcheck ./cmd/healthcheck

FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /app
COPY --from=build /out/goathena /goathena
COPY --from=build /out/healthcheck /healthcheck
COPY --from=build /src/config.yaml /app/config.yaml
COPY --from=build /src/spawns /app/spawns
# The game data (db/pre-re) lives in the third_party submodule, which stays out
# of the build context: it carries the multi-GB client assets. The map role
# reads it from the mounted volume at /app/db/pre-re.
EXPOSE 6900 6121 5121 8080
USER nonroot:nonroot
ENTRYPOINT ["/goathena"]
CMD ["serve", "-config", "/app/config.yaml"]
