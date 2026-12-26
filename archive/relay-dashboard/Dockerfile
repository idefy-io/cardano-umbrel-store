# IDEFY Cardano Relay Node - status dashboard scaffold (zero-dependency static Go binary).
# Build from this directory:  docker build -t idefy-cardano-relay-dashboard:0.2.1 .
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY web ./web
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags='-s -w' -o /out/dashboard .

# scratch: just the static binary.
FROM scratch
COPY --from=build /out/dashboard /dashboard
USER 1000:1000
EXPOSE 3202
ENTRYPOINT ["/dashboard"]
