FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS go-build
WORKDIR /src
COPY backend/go.mod backend/go.sum ./
COPY backend/cmd/vpc-agent ./cmd/vpc-agent
ARG TARGETOS=linux
ARG TARGETARCH
RUN CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} go build -trimpath -ldflags="-s -w" -o /out/vpc-agent ./cmd/vpc-agent

FROM alpine:3.25

RUN apk add --no-cache \
      iproute2 \
      nftables \
      dnsmasq \
      curl \
      socat \
      jq \
      bash \
      ca-certificates

COPY --from=go-build /out/vpc-agent /usr/local/bin/vpc-agent
COPY runtime/vpc-router/entrypoint.sh /usr/local/bin/entrypoint.sh
RUN chmod +x /usr/local/bin/entrypoint.sh /usr/local/bin/vpc-agent

ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
