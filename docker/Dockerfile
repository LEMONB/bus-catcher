FROM node:24-alpine AS web
WORKDIR /app
COPY package*.json ./
RUN npm ci
COPY index.html vite.config.ts tsconfig*.json ./
COPY js ./js
COPY css ./css
COPY public ./public
COPY scripts/version-sw.mjs ./scripts/version-sw.mjs
RUN npm run build

FROM golang:1.27.4-alpine AS build
RUN apk add --no-cache gcc musl-dev
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o /buscatcher ./cmd/buscatcher

FROM alpine:3.23 AS app
RUN apk add --no-cache ca-certificates sqlite && addgroup -g 10001 buscatcher && adduser -D -u 10001 -G buscatcher buscatcher
WORKDIR /app
COPY --from=build /buscatcher /usr/local/bin/buscatcher
COPY --from=web /app/dist ./dist
COPY data/catalogue.json ./data/catalogue.json
RUN mkdir /state && chown buscatcher:buscatcher /state
USER buscatcher
ENV PORT=8080 DATA_DIR=/state GOMEMLIMIT=80MiB GOMAXPROCS=1
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 CMD wget -q -O /dev/null http://127.0.0.1:8080/health || exit 1
CMD ["buscatcher"]
