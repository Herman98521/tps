FROM golang:1.23-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /tps .

FROM alpine:3.20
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
