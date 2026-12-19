FROM public.ecr.aws/amazonlinux/amazonlinux:2023-minimal

ARG TARGETARCH
RUN case "${TARGETARCH}" in \
      amd64) RPM_ARCH="x86_64" ;; \
      arm64) RPM_ARCH="aarch64" ;; \
      *) echo "Unsupported TARGETARCH: ${TARGETARCH}" >&2; exit 1 ;; \
    esac && \
    curl -fsSL "https://downloads.aws.com/aws-emulator/packages/aws-emulator/LTS/latest/aws-emulator-${RPM_ARCH}.rpm" -o /tmp/aws-emulator.rpm && \
    rpm -i /tmp/aws-emulator.rpm && \
    rm -f /tmp/aws-emulator.rpm && \
    mkdir -p /home/emulator && chown 1000:1000 /home/emulator

USER 1000:1000
ENV HOME=/home/emulator
ENV EMULATOR_BIND_ADDRESS=0.0.0.0
ENV EMULATOR_TELEMETRY=off

EXPOSE 9297
ENTRYPOINT ["aws-emulator"]
