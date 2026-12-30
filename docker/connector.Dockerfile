# feedstock 连接器容器镜像：多阶段构建 Go 三二进制 + 最小运行镜像（无 Node、无源码、非 root）。
#
# 构建（仓库根目录；正式目标机只安装离线镜像包，不直接构建）：
#   docker build -f docker/connector.Dockerfile -t feedstock-connector:local .
# 构建参数：
#   BUILD_IMAGE                   Go 构建阶段基础镜像（默认 debian:bookworm-slim）
#   RUNTIME_IMAGE                 运行镜像基础（默认 debian:bookworm-slim）
#   GO_DOWNLOAD_URL               Go 工具链下载地址（默认 linux/amd64；arm64 由打包脚本覆盖）
#   GOPROXY / GOSUMDB             Go 模块代理与校验
#   APP_COMMIT                    完整 40 位 commit（注入主二进制 main.appCommit）
#   APP_VERSION                   发布版本（注入 agent 工具 agentcli.Version）
# 运行约定：非 root（uid 10001）；数据目录 /data（connector.json、secrets/、storage/）；
#           host 网络由安装器的 Compose 配置提供；ENTRYPOINT 直接为 Go 二进制；
#           同一镜像的 `setup` 子命令用于一次性容器配置（安装器注入 FEEDSTOCK_CONNECTOR_BOOTSTRAP=1）；
#           `health --config /data/connector.json` 供 Compose healthcheck 使用；日志写 stdout。

ARG BUILD_IMAGE=debian:bookworm-slim
ARG RUNTIME_IMAGE=debian:bookworm-slim

# ---------- 阶段 1：构建 Go 三二进制 ----------
FROM ${BUILD_IMAGE} AS build
ARG GO_DOWNLOAD_URL=https://golang.google.cn/dl/go1.23.6.linux-amd64.tar.gz
ARG GOPROXY=https://goproxy.cn,direct
ARG GOSUMDB=off
ARG APP_COMMIT=unknown
ARG APP_VERSION=unknown
RUN set -eux; \
    apt-get update; \
    apt-get install -y --no-install-recommends ca-certificates curl; \
    rm -rf /var/lib/apt/lists/*; \
    curl -fsSL --retry 3 --retry-delay 2 "$GO_DOWNLOAD_URL" -o /tmp/go.tgz; \
    tar -C /usr/local -xzf /tmp/go.tgz; \
    rm -f /tmp/go.tgz
ENV PATH=/usr/local/go/bin:$PATH \
    GOPROXY=${GOPROXY} \
    GOSUMDB=${GOSUMDB} \
    CGO_ENABLED=0 \
    GOOS=linux
WORKDIR /build
COPY go.mod go.sum ./
RUN go mod download
COPY src/ ./src/
RUN set -eux; \
    mkdir -p /out; \
    go build -trimpath -buildvcs=false -ldflags "-s -w -X main.appCommit=${APP_COMMIT}" -o /out/feedstock-connector ./src/cmd/feedstock-connector; \
    go build -trimpath -buildvcs=false -ldflags "-s -w -X github.com/original-coding/feedstock/src/internal/agentcli.Version=${APP_VERSION}" -o /out/feedstock-connector-download ./src/cmd/feedstock-connector-download; \
    go build -trimpath -buildvcs=false -ldflags "-s -w -X github.com/original-coding/feedstock/src/internal/agentcli.Version=${APP_VERSION}" -o /out/feedstock-connector-ingest ./src/cmd/feedstock-connector-ingest; \
    chmod 0755 /out/feedstock-connector /out/feedstock-connector-download /out/feedstock-connector-ingest

# ---------- 阶段 2：最小运行镜像（只含三二进制与 CA 证书） ----------
FROM ${RUNTIME_IMAGE} AS runtime
ARG APP_UID=10001
ARG APP_GID=10001
RUN set -eux; \
    apt-get update; \
    apt-get install -y --no-install-recommends ca-certificates; \
    rm -rf /var/lib/apt/lists/*; \
    groupadd --system --gid "$APP_GID" feedstock; \
    useradd --system --uid "$APP_UID" --gid "$APP_GID" --home-dir /app --shell /usr/sbin/nologin feedstock; \
    mkdir -p /app/bin /data; \
    chown -R feedstock:feedstock /app /data
WORKDIR /app
COPY --from=build /out/feedstock-connector /app/bin/feedstock-connector
COPY --from=build /out/feedstock-connector-download /app/bin/feedstock-connector-download
COPY --from=build /out/feedstock-connector-ingest /app/bin/feedstock-connector-ingest
RUN chmod 0755 /app/bin/feedstock-connector /app/bin/feedstock-connector-download /app/bin/feedstock-connector-ingest; \
    chown -R feedstock:feedstock /app
USER 10001:10001
EXPOSE 9044
ENTRYPOINT ["/app/bin/feedstock-connector"]
CMD ["serve", "--config", "/data/connector.json"]
