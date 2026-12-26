# IDEFY Midnight Proof Server - status dashboard (zero-dependency static Go binary).
# Build from this directory:
#   docker build -t idefy-proof-server-dashboard:0.1.1 .
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY *.go ./
COPY web ./web
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags='-s -w' -o /out/dashboard .

FROM scratch
COPY --from=build /out/dashboard /dashboard
USER 1000:1000
EXPOSE 3205
ENTRYPOINT ["/dashboard"]
