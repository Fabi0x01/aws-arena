# Stage 1: compile static Lambda Runtime Interface Emulator server
FROM golang:1.26-alpine AS build
WORKDIR /src
COPY main.go ./
RUN go mod init lambda-rie && CGO_ENABLED=0 go build -o /out/lambda-rie ./main.go

# Stage 2: multi-language runtime (Node.js 22 + Python 3 + native bootstrap)
FROM node:22-alpine
RUN apk add --no-cache python3 ca-certificates curl && mkdir -p /var/task
COPY --from=build /out/lambda-rie /usr/local/bin/lambda-rie
WORKDIR /var/task
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/lambda-rie"]
