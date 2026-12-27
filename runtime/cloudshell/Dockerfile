FROM public.ecr.aws/amazonlinux/amazonlinux:2023-minimal

ARG TARGETARCH

# AL2023-minimal ships curl-minimal; use curl-minimal so microdnf does not conflict with curl.
RUN microdnf install -y \
      bash \
      bash-completion \
      git \
      jq \
      curl-minimal \
      vim-minimal \
      less \
      procps-ng \
      bind-utils \
      tar \
      unzip \
      gzip \
      ca-certificates \
      shadow-utils \
      findutils \
      which \
      iproute \
      python3 \
      python3-pip \
      postgresql16 \
      valkey \
    && microdnf clean all \
    && ln -sf /usr/bin/valkey-cli /usr/local/bin/redis-cli \
    && pip3 install --no-cache-dir boto3

# Install AWS CLI v2, kubectl v1.32.2, and Terraform 1.9.8 (multi-arch: amd64 / arm64).
RUN set -eux; \
    arch="${TARGETARCH:-}"; \
    if [ -z "$arch" ]; then \
      case "$(uname -m)" in \
        x86_64|amd64) arch="amd64" ;; \
        aarch64|arm64) arch="arm64" ;; \
        *) echo "Unsupported architecture: $(uname -m)" >&2; exit 1 ;; \
      esac; \
    fi; \
    case "$arch" in \
      amd64) aws_arch="x86_64"; kubectl_sha="4f6a959dcc5b702135f8354cc7109b542a2933c46b808b248a214c1f69f817ea"; tf_sha="186e0145f5e5f2eb97cbd785bc78f21bae4ef15119349f6ad4fa535b83b10df8" ;; \
      arm64) aws_arch="aarch64"; kubectl_sha="7381bea99c83c264100f324c2ca6e7e13738a73b8928477ac805991440a065cd"; tf_sha="f85868798834558239f6148834884008f2722548f84034c9b0f62934b2d73ebb" ;; \
      *) echo "Unsupported TARGETARCH: $arch" >&2; exit 1 ;; \
    esac; \
    curl -fsSL "https://awscli.amazonaws.com/awscli-exe-linux-${aws_arch}.zip" -o /tmp/awscliv2.zip; \
    unzip -q /tmp/awscliv2.zip -d /tmp; \
    /tmp/aws/install --bin-dir /usr/local/bin --install-dir /usr/local/aws-cli; \
    rm -rf /tmp/aws /tmp/awscliv2.zip; \
    curl -fsSL "https://dl.k8s.io/release/v1.32.2/bin/linux/${arch}/kubectl" -o /usr/local/bin/kubectl; \
    echo "${kubectl_sha}  /usr/local/bin/kubectl" | sha256sum -c -; \
    chmod 0755 /usr/local/bin/kubectl; \
    curl -fsSL "https://releases.hashicorp.com/terraform/1.9.8/terraform_1.9.8_linux_${arch}.zip" -o /tmp/terraform.zip; \
    echo "${tf_sha}  /tmp/terraform.zip" | sha256sum -c -; \
    unzip -q /tmp/terraform.zip -d /usr/local/bin; \
    chmod 0755 /usr/local/bin/terraform; \
    rm -f /tmp/terraform.zip

# AL2023-minimal ships /root as 0550; with CapDrop=["ALL"] (no CAP_DAC_OVERRIDE),
# even uid 0 cannot write to a 0550 home directory or named volume initialized from it.
RUN chmod 0700 /root

ENV TERM=xterm-256color \
    HOME=/root

WORKDIR /root

CMD ["sleep", "infinity"]
