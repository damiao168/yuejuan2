ARG GO_BUILD_IMAGE=golang:1.26.11-alpine
ARG API_RUNTIME_IMAGE=alpine:3.22
ARG APP_VERSION=dev
ARG GIT_SHA=unknown
ARG BUILD_TIME=unknown
ARG IMAGE_DIGEST=unknown
ARG RELEASE_ID=local
ARG SCHEMA_VERSION=unknown

FROM ${GO_BUILD_IMAGE} AS source
# Optional module proxy override for restricted-network builds; empty keeps
# the official default.
ARG GOPROXY=""

WORKDIR /src
COPY services/api-gateway/go.mod services/api-gateway/go.sum ./
# 固定使用构建镜像自身的工具链。私有镜像覆盖也必须与 go.mod 对齐。
ENV GOTOOLCHAIN=local
RUN expected="$(sed -n 's/^go //p' go.mod)" \
    && actual="$(go env GOVERSION)" \
    && { [ "$actual" = "go$expected" ] || { echo "Go build image contains $actual but go.mod requires go$expected" >&2; exit 1; }; }

FROM source AS builder
ARG APP_VERSION
ARG GIT_SHA
ARG BUILD_TIME
ARG IMAGE_DIGEST
ARG RELEASE_ID
ARG SCHEMA_VERSION

RUN GOPROXY=${GOPROXY:-https://proxy.golang.org,direct} go mod download
COPY services/api-gateway/ ./

# 构建信息由发布流水线注入，运行时可用它核对镜像、代码和数据库版本是否匹配。
RUN GOPROXY=${GOPROXY:-https://proxy.golang.org,direct} CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
    -ldflags "-s -w \
      -X edugrade-enterprise/services/api-gateway/internal/buildinfo.Version=${APP_VERSION} \
      -X edugrade-enterprise/services/api-gateway/internal/buildinfo.GitSHA=${GIT_SHA} \
      -X edugrade-enterprise/services/api-gateway/internal/buildinfo.BuildTime=${BUILD_TIME} \
      -X edugrade-enterprise/services/api-gateway/internal/buildinfo.ImageDigest=${IMAGE_DIGEST} \
      -X edugrade-enterprise/services/api-gateway/internal/buildinfo.ReleaseID=${RELEASE_ID} \
      -X edugrade-enterprise/services/api-gateway/internal/buildinfo.SchemaVersion=${SCHEMA_VERSION}" \
    -o /out/api-gateway ./cmd/api-gateway
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "-s -w" -o /out/edugrade-worker ./cmd/edugrade-worker
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "-s -w" -o /out/file-reconcile ./tools/file-reconcile
# 模型凭据轮换使用当前发布版本的命令，由维护人员显式启动一次性容器。
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "-s -w" -o /out/reliability-repair ./cmd/reliability-repair

# 迁移镜像只构建迁移命令与嵌入的 SQL，不构建或带入网关和测试工具。
FROM source AS db-migrate-builder
COPY services/api-gateway/cmd/db-migrate ./cmd/db-migrate
COPY services/api-gateway/migrations ./migrations
RUN GOPROXY=${GOPROXY:-https://proxy.golang.org,direct} CGO_ENABLED=0 go build -ldflags "-s -w" -o /out/db-migrate ./cmd/db-migrate

# 夹具只供显式选择的测试 target；默认发布 target 位于文件末尾，不依赖此构建阶段。
FROM builder AS story060-builder
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags "-s -w" -o /out/story060-provision ./tools/story060-provision

FROM ${API_RUNTIME_IMAGE} AS runtime-base

# 固定非 root 身份，挂载目录的权限需要允许该 UID 读写所需文件。
RUN apk add --no-cache ca-certificates tzdata wget \
    && addgroup -S -g 10001 edugrade \
    && adduser -S -D -H -u 10001 -G edugrade edugrade
WORKDIR /app

FROM runtime-base AS db-migrate
COPY --from=db-migrate-builder /out/db-migrate /usr/local/bin/db-migrate
USER edugrade
ENTRYPOINT ["db-migrate"]

FROM runtime-base AS story060-provision
COPY --from=story060-builder /out/story060-provision /usr/local/bin/story060-provision
USER edugrade
ENTRYPOINT ["story060-provision"]

# 必须保持最后一个 target 为生产镜像，普通 docker build 与发布流水线均不能带入测试工具。
FROM runtime-base AS runtime
COPY --from=builder /out/api-gateway /usr/local/bin/api-gateway
COPY --from=builder /out/edugrade-worker /usr/local/bin/edugrade-worker
COPY --from=builder /out/file-reconcile /usr/local/bin/file-reconcile
COPY --from=builder /out/reliability-repair /usr/local/bin/reliability-repair

USER edugrade

EXPOSE 8080
ENTRYPOINT ["api-gateway"]
