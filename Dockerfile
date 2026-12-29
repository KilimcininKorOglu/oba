FROM golang:1.27.5-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS builder

WORKDIR /app

RUN apk add --no-cache git make

COPY go.mod ./
COPY . .

ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_DATE=unknown

RUN go build -ldflags "-s -w -X 'main.version=${VERSION}' -X 'main.commit=${COMMIT}' -X 'main.buildDate=${BUILD_DATE}'" -o bin/oba ./cmd/oba

FROM alpine:latest

RUN apk --no-cache add ca-certificates tzdata

WORKDIR /app

COPY --from=builder /app/bin/oba /usr/local/bin/oba
COPY config.example.yaml /app/config.example.yaml
COPY acl.example.yaml /app/acl.example.yaml
COPY schema.example.ldif /app/schema.example.ldif

RUN adduser -D -H -s /sbin/nologin oba && \
    mkdir -p /var/lib/oba /var/log/oba && \
    chown -R oba:oba /var/lib/oba /var/log/oba /app

USER oba

EXPOSE 389 636 8080

ENTRYPOINT ["oba"]
CMD ["serve", "--config", "/app/config.yaml"]
