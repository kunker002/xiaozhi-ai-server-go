# syntax=docker/dockerfile:1

FROM node:22-bookworm-slim AS web
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.26-bookworm AS server
RUN apt-get update && apt-get install -y --no-install-recommends libopus-dev pkg-config && rm -rf /var/lib/apt/lists/*
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist ./web/dist
RUN go build -tags nolibopusfile -trimpath -ldflags="-s -w" -o /out/xiaozhi-server ./cmd/xiaozhi-server

FROM debian:bookworm-slim
RUN apt-get update && apt-get install -y --no-install-recommends libopus0 ca-certificates tzdata && rm -rf /var/lib/apt/lists/*
ENV TZ=Asia/Shanghai
WORKDIR /app
COPY --from=server /out/xiaozhi-server /app/xiaozhi-server
COPY config.example.yaml /app/config.example.yaml
VOLUME ["/app/data"]
EXPOSE 8000
ENTRYPOINT ["/app/xiaozhi-server"]
CMD ["-config", "/app/data/config.yaml"]
