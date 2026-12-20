# Образ eopds: портал + OPDS + админка (единый бинарник eopds).
# Многоступенчатая сборка: Go без CGO → минимальный alpine-рантайм.

# --- Сборка ---
# Версия Go должна совпадать с go.mod (.go-version) — 1.27.
FROM golang:1.27-alpine AS build
WORKDIR /src

# Короткий git-хэш для версии: docker build --build-arg COMMIT=$(git rev-parse --short HEAD)
ARG COMMIT=unknown

# Зависимости (кэшируемый слой).
COPY go.mod go.sum ./
RUN go mod download

# Исходники и VERSION (источник версии).
COPY . .
COPY VERSION /VERSION

RUN VERSION="$(cat /VERSION)" && \
    BUILDTIME="$(date -u +%Y-%m-%dT%H:%M:%SZ)" && \
    CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags "-s -w \
    -X github.com/iAHTOH/eopds/internal/platform/version.Version=${VERSION} \
    -X github.com/iAHTOH/eopds/internal/platform/version.Commit=${COMMIT} \
    -X github.com/iAHTOH/eopds/internal/platform/version.BuildTime=${BUILDTIME}" \
    -o /out/eopds ./cmd/eopds

# --- Рантайм ---
FROM alpine:3.24
RUN apk add --no-cache ca-certificates tzdata \
    && adduser -D -u 1000 eopds \
    && mkdir -p /config /books \
    && chown -R eopds:eopds /config /books

COPY --from=build /out/eopds /usr/local/bin/eopds
COPY LICENSE NOTICE docs/third-party/fb2fix.LICENSE /usr/share/licenses/eopds/

ENV EOPDS_CONFIG_DIR=/config \
    EOPDS_ROOT_LIB=/books \
    EOPDS_SERVER_ADDR=:8080 \
    TZ=UTC

USER eopds
WORKDIR /config
EXPOSE 8080

HEALTHCHECK --interval=10s --timeout=3s --start-period=5s \
    CMD wget -qO- http://127.0.0.1:8080/healthz >/dev/null 2>&1 || exit 1

ENTRYPOINT ["/usr/local/bin/eopds"]
CMD ["serve"]
