Status: ready-for-agent
Type: task
Area: deployment
Blocked by: 11
Write scope: `scripts/gen-certs.sh`, `docker/compose.connector-ca.yaml`（新增）

# 13 证书与 SAN 生成脚本扩展

## 背景

中心安装器需要按实际访问地址签发中心证书（不只是 localhost/127.0.0.1），自签部署模式还需要把 CA 材料挂载给中心用于签发连接器证书。现有 `scripts/gen-certs.sh` 只支持固定的 center SAN，Compose 也没有 CA 私钥的挂载覆盖。

## 范围

- 扩展 `scripts/gen-certs.sh`（保持默认行为兼容开发/验收）：
  - 支持为 center 追加额外 SAN（DNS 与 IP，环境变量名称自定并在脚本帮助/注释说明；需去重、校验基本格式）；
  - 保留使用 `FEEDSTOCK_CA_CERT`/`FEEDSTOCK_CA_KEY` 的自定义 CA 模式，并确保 center 叶子由该 CA 签发；
  - 证书权限、复用/重签逻辑、输出不打印私钥；对无效 SAN 给出明确错误；
  - 不改变默认固定测试 CA 的行为，不自动轮换 CA。
- 新增一个可选的 Compose 覆盖文件（如 `docker/compose.connector-ca.yaml`），在启用连接器证书签发时把 CA 证书/私钥以只读方式挂载进 center，并注入任务 12 约定的环境变量；不修改基础 `docker/compose.yaml` 的默认行为，避免影响开发/验收栈。
- 确保任务 14 的安装器可以调用这两部分；与任务 12 的配置名称一致。
- 不修改人工验收环境或固定测试 CA 材料。

## 验收

- 在不使用测试 CA 的自定义 CA 场景，能用追加的 DNS/IP SAN 签发并验证 center 证书；默认脚本输出/路径/行为保持兼容。
- Compose 覆盖文件只增加所需挂载/环境变量；未启用时不改变任何服务行为。配置渲染检查通过。
- 脚本错误信息清晰且不包含私钥内容。

## 验证

- 在临时目录用临时 CA 运行 `gen-certs.sh`，用 `openssl verify`、`openssl x509 -ext subjectAltName` 检查；用 `docker compose config` 检查覆盖文件能否与基础文件合并（无需启动服务）。
