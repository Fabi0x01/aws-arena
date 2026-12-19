FROM public.ecr.aws/amazonlinux/amazonlinux:2023-minimal

RUN microdnf install -y \
      bash \
      curl \
      jq \
      iproute \
      python3 \
      python3-pip \
      tar \
      unzip \
      gzip \
      ca-certificates \
      shadow-utils \
    && microdnf clean all \
    && pip3 install --no-cache-dir awscli \
    && mkdir -p /var/lib/arena /mnt/arena-ebs /run/arena-svc

COPY ec2-common/arena-init.sh /usr/local/bin/arena-init.sh
COPY ec2-common/systemctl-shim.sh /usr/local/bin/systemctl
RUN chmod +x /usr/local/bin/arena-init.sh /usr/local/bin/systemctl

ENTRYPOINT ["/usr/local/bin/arena-init.sh"]
