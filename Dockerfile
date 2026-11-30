# Build a static binary (pure-Go SQLite, no cgo), then run it in a small image that also carries
# ffmpeg, which converts uploaded videos so they play in every browser.
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/orca ./cmd/orca \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/orca-import ./cmd/orca-import \
 && mkdir /out/data

FROM alpine:3.22
RUN apk add --no-cache ffmpeg && adduser -D -u 65532 nonroot
COPY --from=build /out/orca /out/orca-import /
# The data directory is created owned by the unprivileged user, so a fresh named volume is writable.
COPY --from=build --chown=nonroot:nonroot /out/data /data
VOLUME /data
EXPOSE 3000
USER nonroot
# No configuration goes in here: the account and settings are created in the browser and kept in /data.
ENTRYPOINT ["/orca", "-data", "/data", "-addr", ":3000"]
