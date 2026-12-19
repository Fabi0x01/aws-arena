# Stage 1: build Cloudscape Console SPA
FROM node:22-alpine AS console-build
WORKDIR /app
COPY apps/console-web/package*.json ./
RUN npm ci --no-audit --no-fund
COPY apps/console-web/ ./
RUN npm run build

# Stage 2: build Arena Portal SPA
FROM node:22-alpine AS arena-build
WORKDIR /app
COPY apps/arena-web/package*.json ./
RUN npm ci --no-audit --no-fund
COPY apps/arena-web/ ./
RUN npm run build

# Stage 3: compile Go control plane (pure Go, CGO-free)
FROM golang:1.26-alpine AS go-build
WORKDIR /src
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
RUN CGO_ENABLED=0 go build -o /out/aws-arena ./cmd/aws-arena

# Stage 4: minimal runtime image
FROM alpine:3.21
RUN apk add --no-cache ca-certificates
WORKDIR /app
COPY --from=go-build /out/aws-arena /usr/local/bin/aws-arena
COPY --from=console-build /app/dist /app/web/console
COPY --from=arena-build /app/dist /app/web/arena
COPY registry /app/registry
COPY scenarios /app/scenarios

ENV ARENA_DB_PATH=/app/data/aws_arena.db \
    ARENA_REGISTRY_PATH=/app/registry/capabilities.yaml \
    ARENA_SCENARIOS_DIR=/app/scenarios/m1 \
    ARENA_WEB_DIST=/app/web/arena \
    CONSOLE_WEB_DIST=/app/web/console \
    ARENA_MGMT_NETWORK=aws-arena-mgmt

EXPOSE 8080 4566 4568 4569
ENTRYPOINT ["aws-arena"]
CMD ["serve"]
