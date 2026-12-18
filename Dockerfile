# Eranos's API, as a small image with nothing in it but the program.

# Build a static binary. The MySQL driver is pure Go, so it needs no cgo.
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /eranos ./cmd/eranos

# Run it on distroless: no shell or package manager, and a user that isn't
# root. Eranos needs no time zone files: it keeps Malaysian time as UTC+8.
FROM gcr.io/distroless/static-debian13:nonroot
COPY --from=build /eranos /eranos
# With PORT set, Eranos listens on every interface, as it must in a container.
ENV PORT=8080
EXPOSE 8080
ENTRYPOINT ["/eranos"]
