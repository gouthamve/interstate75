# The display server, i75d. Board firmware is not included: mount an i75.bin
# and pass -firmware /path/to/i75.bin to keep boards updated to it.
FROM golang:1.27.4-alpine AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY server ./server
RUN CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /i75d ./server/cmd/i75d
# Distroless has no shell to make the data directory with.
RUN mkdir /data

# static: CA certificates for HTTPS calls (Home Assistant, transit) and tzdata,
# so the clock follows TZ.
FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=build /i75d /i75d
# Owned by nonroot so the server can write to it when nothing is mounted.
COPY --from=build --chown=nonroot:nonroot /data /data

# Settings, uploads and config.yaml.
VOLUME /data
# Control page, then the port boards connect to.
EXPOSE 8075 7575
ENTRYPOINT ["/i75d", "-data", "/data"]
