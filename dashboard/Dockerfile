# IDEFY Cardano Data Node - status dashboard (zero-dependency Go binary).
# Build from this directory:  docker build -t idefy-cardano-dolos-dashboard:0.1.0 .
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY main.go ./
COPY web ./web
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags='-s -w' -o /out/dashboard .

# scratch: just the static binary.
FROM scratch
COPY --from=build /out/dashboard /dashboard
USER 1000:1000
EXPOSE 8080
ENTRYPOINT ["/dashboard"]
