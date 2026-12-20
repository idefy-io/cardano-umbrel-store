# IDEFY Midnight Network Watch - lightweight public RPC network monitor (zero local node).
# Build from this directory: docker build -t idefy-midnight-watch:0.1.0 .
FROM golang:1.27-alpine AS build
RUN apk add --no-cache ca-certificates
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY web ./web
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags='-s -w' -o /out/midnight-watch .

# scratch: static binary + root CA bundle for outbound HTTPS/WSS RPC calls.
FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/midnight-watch /midnight-watch
USER 1000:1000
EXPOSE 3203
ENTRYPOINT ["/midnight-watch"]
