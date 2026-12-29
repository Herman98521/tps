FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /tps .

FROM alpine:3.20
LABEL org.opencontainers.image.title="TPS (ThePornStash)" \
      org.opencontainers.image.description="ThePornDB mirror with magnet aggregation and 115 offline download" \
      org.opencontainers.image.source="https://github.com/Herman98521/tps" \
      org.opencontainers.image.logo="https://raw.githubusercontent.com/Herman98521/tps/main/assets/logo.png" \
      org.opencontainers.image.icon="https://raw.githubusercontent.com/Herman98521/tps/main/assets/logo.png" \
      net.unraid.docker.icon="https://raw.githubusercontent.com/Herman98521/tps/main/assets/logo.png"
RUN apk add --no-cache ca-certificates wget tzdata \
 && adduser -D -u 1000 app && mkdir -p /cache && chown app:app /cache
WORKDIR /app
COPY --from=build /tps /app/tps
COPY assets/logo.png assets/logo.png
USER app
ENV PORT=8080
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=5s --retries=3 \
  CMD wget -qO- http://127.0.0.1:8080/healthz || exit 1
CMD ["/app/tps"]
