# The images are fully qualified, as Podman does not resolve short names without further configuration
FROM docker.io/library/golang:1.18-alpine as builder
ARG MAIN_FILE_PATH

RUN echo "appuser:x:65534:65534:Appuser:/:" > /etc/passwd
WORKDIR /build
COPY $MAIN_FILE_PATH main.go
# GOCACHE is set, as HOME is not defined when the image is built with Podman after /etc/passwd was replaced
RUN CGO_ENABLED=0 GOCACHE=/tmp/go-build GOOS=linux GOARCH=amd64 go build -ldflags "-s -w" -o server main.go

FROM docker.io/library/alpine

RUN apk add --no-cache curl
COPY --from=builder /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=builder /etc/passwd /etc/passwd
COPY configs.json /configs.json
COPY secrets.json /secrets.json
COPY --from=builder /build/server /server

USER appuser
ENTRYPOINT ["/server"]
EXPOSE 8080
