# feedstock 连接器容器镜像：构建 CLI/服务（Node），运行时只保留 dist 与 package 元数据。
#
# 构建（仓库根目录）：
#   docker build -f docker/connector.Dockerfile -t feedstock-connector:<version> .
#
# 约定：
#   - 以 `serve --config /data/connector.json` 启动服务；
#   - 同一镜像的 `setup`/`ingest` 子命令用于一次性配置与本机接入，数据目录挂载到 /data；
#   - 镜像不包含 PAT、连接器凭据、TLS 私钥或原文；
#   - 默认以镜像内非 root 用户运行；安装器按宿主用户覆盖 user，以便 data/ 文件归安装用户所有。
ARG NODE_IMAGE=node:20-slim

FROM ${NODE_IMAGE} AS build
ARG NPM_REGISTRY=https://registry.npmjs.org
ARG NPM_REGISTRY_FALLBACK=https://registry.npmmirror.com
ARG APP_COMMIT=unknown
WORKDIR /build
COPY src/connector/package*.json ./
RUN set -eux; \
    if [ -f package-lock.json ]; then \
      npm ci --no-audit --no-fund --registry="$NPM_REGISTRY" \
        || npm ci --no-audit --no-fund --registry="$NPM_REGISTRY_FALLBACK"; \
    else \
      npm install --no-audit --no-fund --registry="$NPM_REGISTRY" \
        || npm install --no-audit --no-fund --registry="$NPM_REGISTRY_FALLBACK"; \
    fi
COPY src/connector/ ./
COPY VERSION /VERSION
ENV FEEDSTOCK_BUILD_COMMIT=${APP_COMMIT}
RUN npm run build

FROM ${NODE_IMAGE} AS runtime
WORKDIR /app
COPY --from=build /build/dist ./dist
COPY src/connector/package.json ./package.json
COPY src/connector/config.example.json ./config.example.json
COPY docker/connector-entrypoint.sh /usr/local/bin/connector-entrypoint.sh
RUN chmod 0755 /usr/local/bin/connector-entrypoint.sh
ENV NODE_ENV=production
EXPOSE 9443
ENTRYPOINT ["/usr/local/bin/connector-entrypoint.sh"]
