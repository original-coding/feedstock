# feedstock 中心镜像：多阶段构建（Web 构建 → Go 二进制嵌入 Web 资源 → 最小运行镜像）。
#
# 构建（在仓库根目录，仅开发/CI；正式目标机只安装离线镜像包）：
#   docker build -f docker/center.Dockerfile -t feedstock-center:local .
# 构建参数（均可用 --build-arg 或 compose 环境变量覆盖）：
#   NODE_IMAGE                   Web/Go 构建阶段基础镜像（默认 node:20-slim）
#   RUNTIME_IMAGE                运行镜像基础（默认 debian:bookworm-slim）
#   GO_DOWNLOAD_URL              Go 工具链下载地址（默认 golang.google.cn）
#   GOPROXY / GOSUMDB            Go 模块代理与校验
#   NPM_REGISTRY / NPM_REGISTRY_FALLBACK  npm 源与回退源
# 运行约定：非 root（uid 10001）；TLS 证书挂载到 /certs（只读）；数据目录 /data；
#          直接以 feedstock-center 为 entrypoint（serve 内部先迁移再 bootstrap）；
#          Web 资源已嵌入二进制，运行镜像不含 Node、web/dist 或源码；日志写 stdout。

ARG NODE_IMAGE=node:20-slim
ARG RUNTIME_IMAGE=debian:bookworm-slim

# ---------- 阶段 1：构建 Web 静态资源 ----------
FROM ${NODE_IMAGE} AS web-build
ARG NPM_REGISTRY=https://registry.npmjs.org
ARG NPM_REGISTRY_FALLBACK=https://registry.npmmirror.com
WORKDIR /build/web
COPY web/package*.json ./
RUN set -eux; \
    if [ -f package-lock.json ]; then \
      npm ci --no-audit --no-fund --registry="$NPM_REGISTRY" \
        || npm ci --no-audit --no-fund --registry="$NPM_REGISTRY_FALLBACK"; \
    else \
      npm install --no-audit --no-fund --registry="$NPM_REGISTRY" \
        || npm install --no-audit --no-fund --registry="$NPM_REGISTRY_FALLBACK"; \
    fi
COPY web/ ./
RUN npm run build

# ---------- 阶段 2：构建 Go 中心二进制（嵌入 Web 资源） ----------
FROM ${NODE_IMAGE} AS go-build
ARG GO_DOWNLOAD_URL=https://golang.google.cn/dl/go1.23.6.linux-amd64.tar.gz
ARG GOPROXY=https://goproxy.cn,direct
ARG GOSUMDB=off
ARG APP_COMMIT=unknown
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
# Web 构建产物复制进 Go 模块，由 -tags embedweb 在编译期嵌入二进制；不提交进仓库。
COPY --from=web-build /build/web/dist /build/src/webdist/dist
RUN set -eux; \
    go build -tags embedweb -trimpath -ldflags "-s -w -X main.appCommit=${APP_COMMIT}" -o /out/feedstock-center ./src/cmd/center; \
    /out/feedstock-center --help >/dev/null 2>&1 || true

# ---------- 阶段 3：最小运行镜像（无 Node、无外置 Web 目录与源码） ----------
FROM ${RUNTIME_IMAGE} AS runtime
ARG APP_UID=10001
ARG APP_GID=10001
RUN set -eux; \
    apt-get update; \
    apt-get install -y --no-install-recommends ca-certificates; \
    rm -rf /var/lib/apt/lists/*; \
    groupadd --system --gid "$APP_GID" feedstock; \
    useradd --system --uid "$APP_UID" --gid "$APP_GID" --home-dir /app --shell /usr/sbin/nologin feedstock; \
    mkdir -p /app /data /certs; \
    chown -R feedstock:feedstock /app /data
WORKDIR /app
COPY --from=go-build /out/feedstock-center /usr/local/bin/feedstock-center
RUN chmod 0755 /usr/local/bin/feedstock-center; \
    chown -R feedstock:feedstock /app
USER 10001:10001
EXPOSE 8443
ENTRYPOINT ["/usr/local/bin/feedstock-center"]
CMD ["serve"]
