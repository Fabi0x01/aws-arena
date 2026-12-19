FROM ubuntu:24.04

ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends \
      bash \
      curl \
      jq \
      iproute2 \
      python3 \
      python3-pip \
      ca-certificates \
      unzip \
    && rm -rf /var/lib/apt/lists/* \
    && pip3 install --no-cache-dir --break-system-packages awscli \
    && mkdir -p /var/lib/arena /mnt/arena-ebs /run/arena-svc

COPY ec2-common/arena-init.sh /usr/local/bin/arena-init.sh
COPY ec2-common/systemctl-shim.sh /usr/local/bin/systemctl
RUN chmod +x /usr/local/bin/arena-init.sh /usr/local/bin/systemctl

ENTRYPOINT ["/usr/local/bin/arena-init.sh"]
