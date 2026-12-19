# Eranos's server and web app, and the worker that sends reminders, as a
# small image with nothing else in it. It runs the server; run the worker
# with the entrypoint /eranos-worker.

# Build the web app. npm ci installs exactly what package-lock.json lists,
# so the image gets the versions that were tested.
FROM node:22-alpine AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

# Build static binaries. The MySQL driver is pure Go, so it needs no cgo.
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/...

# Run it on distroless: no shell or package manager, and a user that isn't
# root. Eranos needs no time zone files: it keeps Malaysian time as UTC+8.
FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /out/eranos /out/eranos-worker /
COPY --from=web /web/dist /web
# With PORT set, Eranos listens on every interface, as it must in a container.
ENV PORT=8080 ERANOS_WEB_DIR=/web
EXPOSE 8080
ENTRYPOINT ["/eranos"]
