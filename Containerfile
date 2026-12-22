# Distroless, non-root. Build stage compiles the two binaries; run stage carries
# no shell, no package manager, and only the game data it needs.
FROM golang:1.27-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ENV CGO_ENABLED=0
ARG VERSION=""
ARG COMMIT=""
ARG BUILD_TIME=""
RUN LDFLAGS="-s -w -X github.com/bouroo/goAthena/internal/platform/telemetry.version=${VERSION} -X github.com/bouroo/goAthena/internal/platform/telemetry.commit=${COMMIT} -X github.com/bouroo/goAthena/internal/platform/telemetry.buildTime=${BUILD_TIME}" \
 && GOFLAGS=-trimpath go build -ldflags="${LDFLAGS}" -o /out/goathena ./cmd/goathena \
 && GOFLAGS=-trimpath go build -ldflags="${LDFLAGS}" -o /out/healthcheck ./cmd/healthcheck

FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /app
COPY --from=build /out/goathena /goathena
COPY --from=build /out/healthcheck /healthcheck
COPY --from=build /src/config.yaml /app/config.yaml
COPY --from=build /src/scripts /app/scripts
# The game data (db/pre-re) and the spawn scripts live in the third_party
# submodule, which stays out of the build context because it carries the
# multi-GB client assets. The compose stack mounts it at /app/third_party.
EXPOSE 6900 6121 5121 8080
USER nonroot:nonroot
ENTRYPOINT ["/goathena"]
CMD ["serve", "-config", "/app/config.yaml"]
