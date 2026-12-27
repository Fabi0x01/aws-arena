# Stage 1: build Cloudscape Console SPA
FROM --platform=$BUILDPLATFORM node:26-alpine AS console-build
WORKDIR /app
COPY apps/console-web/package*.json ./
RUN npm ci --no-audit --no-fund
COPY apps/console-web/ ./
RUN npm run build

# Stage 2: build Arena Portal SPA
FROM --platform=$BUILDPLATFORM node:26-alpine AS arena-build
WORKDIR /app
COPY apps/arena-web/package*.json ./
RUN npm ci --no-audit --no-fund
COPY apps/arena-web/ ./
RUN npm run build

# Stage 3: compile Go control plane (pure Go, CGO-free)
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS go-build
WORKDIR /src
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
ARG TARGETOS=linux
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -o /out/aws-arena ./cmd/aws-arena

# Stage 4: minimal runtime image
FROM alpine:3.25
ARG TARGETARCH
RUN apk add --no-cache ca-certificates docker-cli curl git \
 && case "${TARGETARCH}" in \
      amd64) KIND_SHA="eb244cbafcc157dff60cf68693c14c9a75c4e6e6fedaf9cd71c58117cb93e3fa"; KUBECTL_SHA="a2e984a18a0c063279d692533031c1eff93a262afcc0afdc517375432d060989" ;; \
      arm64) KIND_SHA="8e1014e87c34901cc422a1445866835d1e666f2a61301c27e722bdeab5a1f7e4"; KUBECTL_SHA="58f82f9fe796c375c5c4b8439850b0f3f4d401a52434052f2df46035a8789e25" ;; \
      *) echo "Unsupported TARGETARCH: ${TARGETARCH}" >&2; exit 1 ;; \
    esac \
 && curl -fsSL "https://kind.sigs.k8s.io/dl/v0.31.0/kind-linux-${TARGETARCH}" -o /usr/local/bin/kind \
 && echo "${KIND_SHA}  /usr/local/bin/kind" | sha256sum -c - \
 && chmod +x /usr/local/bin/kind \
 && curl -fsSL "https://dl.k8s.io/release/v1.35.0/bin/linux/${TARGETARCH}/kubectl" -o /usr/local/bin/kubectl \
 && echo "${KUBECTL_SHA}  /usr/local/bin/kubectl" | sha256sum -c - \
 && chmod +x /usr/local/bin/kubectl
WORKDIR /app
COPY --from=go-build /out/aws-arena /usr/local/bin/aws-arena
COPY --from=console-build /app/dist /app/web/console
COPY --from=arena-build /app/dist /app/web/arena
COPY registry /app/registry
COPY scenarios /app/scenarios

ENV ARENA_BIND_ADDR=0.0.0.0 \
    ARENA_DB_PATH=/app/data/aws_arena.db \
    ARENA_REGISTRY_PATH=/app/registry/capabilities.yaml \
    ARENA_SCENARIOS_DIR=/app/scenarios \
    ARENA_WEB_DIST=/app/web/arena \
    CONSOLE_WEB_DIST=/app/web/console \
    ARENA_MGMT_NETWORK=aws-arena-mgmt \
    ARENA_ECR_ENDPOINT=127.0.0.1:5000 \
    ARENA_EKS_NODE_IMAGE=kindest/node:v1.35.0 \
    ARENA_EMULATOR_IMAGE=floci/floci:2.7.0 \
    ARENA_DUCK_IMAGE=floci/floci-duck:1.2.0

EXPOSE 8080 4566 4567 4568 4569 5000 8443
ENTRYPOINT ["aws-arena"]
CMD ["serve"]
