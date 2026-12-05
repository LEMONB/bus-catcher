FROM node:24-alpine AS web
WORKDIR /app
COPY package*.json ./
RUN npm ci
COPY index.html vite.config.ts vitest.config.ts tsconfig*.json eslint.config.mjs prettier.config.json .prettierignore ./
COPY js ./js
COPY css ./css
COPY public ./public
COPY tests ./tests
COPY scripts/version-sw.mjs ./scripts/version-sw.mjs
RUN npm run lint && npm run format:check && npm run typecheck && npm test && npm run build

# Test-only edits do not invalidate the production Go binary layer.
FROM alpine:3.23 AS go-sources
WORKDIR /src
COPY cmd ./cmd
COPY internal ./internal
RUN find . -name '*_test.go' -delete && rm -rf internal/app/testdata

FROM golang:1.27.4-alpine AS build
RUN apk add --no-cache gcc musl-dev
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY --from=go-sources /src/ ./
RUN CGO_ENABLED=1 go build -trimpath -ldflags="-s -w" -o /buscatcher ./cmd/buscatcher

FROM build AS checks
COPY internal ./internal
COPY data/catalogue.json ./data/catalogue.json
RUN go vet ./cmd/... ./internal/... && go test ./cmd/... ./internal/...

FROM checks AS race-checks
RUN go test -race ./cmd/... ./internal/...

FROM alpine:3.23 AS app
RUN apk add --no-cache ca-certificates sqlite && addgroup -g 10001 buscatcher && adduser -D -u 10001 -G buscatcher buscatcher
WORKDIR /app
COPY --from=build /buscatcher /usr/local/bin/buscatcher
COPY --from=web /app/dist ./dist
COPY data/catalogue.json ./data/catalogue.json
RUN mkdir /state && chown buscatcher:buscatcher /state
USER buscatcher
ENV LISTEN_HOST=0.0.0.0 PORT=8080 DATA_DIR=/state GOMEMLIMIT=80MiB GOMAXPROCS=1
EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 CMD wget -q -O /dev/null http://127.0.0.1:8080/health || exit 1
CMD ["buscatcher"]
