# IDEFY Cardano Data Node - status dashboard + multi-relay failover proxy (zero-dependency Go binary).
# Build from this directory:  docker build -t idefy-cardano-dolos-dashboard:0.3.0 .
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY *.go ./
COPY web ./web
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags='-s -w' -o /out/dashboard .

# scratch: just the static binary.
FROM scratch
COPY --from=build /out/dashboard /dashboard
USER 1000:1000
EXPOSE 8080 30010
ENTRYPOINT ["/dashboard"]
