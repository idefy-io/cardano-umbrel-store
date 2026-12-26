# IDEFY Cardano Node Relay - status dashboard (zero-dependency static Go binary).
# Powered by Amaru (Rust). Build from this directory:
#   docker build -t idefy-amaru-dashboard:0.4.0 .
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod ./
COPY *.go ./
COPY web ./web
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags='-s -w' -o /out/dashboard .

FROM scratch
COPY --from=build /out/dashboard /dashboard
USER 1000:1000
EXPOSE 3204
ENTRYPOINT ["/dashboard"]
