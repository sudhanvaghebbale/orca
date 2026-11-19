# Build a static binary (pure-Go SQLite, no cgo), then run it in a minimal image.
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/orca ./cmd/orca \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/orca-import ./cmd/orca-import \
 && mkdir /out/data

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/orca /out/orca-import /
# The data directory is created owned by the unprivileged user, so a fresh named volume is writable.
COPY --from=build --chown=nonroot:nonroot /out/data /data
ENV DB_PATH=/data/photos.db UPLOADS_DIR=/data/uploads PORT=3000
VOLUME /data
EXPOSE 3000
USER nonroot
ENTRYPOINT ["/orca"]
