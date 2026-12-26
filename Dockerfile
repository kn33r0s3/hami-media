# Job 17.1 — hami-media Docker image.
#
# Pinned bases (tags; digest pinning is a follow-up — see
# docs/archive/docker-image-17.1.md — because the VM has no Docker daemon and
# the registry digest lookup was not completed in-session).
# Multi-stage: build in Go, run in a slim runtime as a non-root user.
# The binary is static (CGO_ENABLED=0) with -trimpath (job 1.3).
#
# NOTE: no build or run of this image has been recorded. The default command
# only prints the detected capacity. To serve browsers, pass
# "-mode serve -serve-listen 0.0.0.0:8080" and the settings in
# deploy/serve.env.example, and publish the whole media UDP range.
FROM golang:1.26-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/hami-media .

FROM debian:bookworm-slim
RUN groupadd --system --gid 10001 hami \
 && useradd --system --uid 10001 --gid hami --no-create-home --shell /usr/sbin/nologin hami
COPY --from=build /out/hami-media /usr/local/bin/hami-media
USER hami:hami
WORKDIR /work
# This probe only shows that the binary runs. It does not contact a running
# server; in serve mode, have the orchestrator probe GET /health instead.
HEALTHCHECK --interval=60s --timeout=10s --start-period=10s --retries=3 \
  CMD ["/usr/local/bin/hami-media", "capacity"]
ENTRYPOINT ["/usr/local/bin/hami-media"]
CMD ["capacity"]
