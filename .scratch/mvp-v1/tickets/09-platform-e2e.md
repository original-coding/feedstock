# T09 平台：Compose、证书、本地验证与后端 E2E

> Status: ready-for-agent
> Blocked by: 无（可先落 Compose/证书/脚本/E2E 骨架；完整运行需 T02/T03/T04/T05/T06 合入后）
> Branch: `t09-platform`（worktree `.worktrees/09-platform`，从 `integration/mvp-v1` 创建）
> 写入范围：`docker/`、`scripts/`（`gen-certs.sh`、`dev-up.sh`、`dev-down.sh`、`e2e*.sh`、`e2e-backend.py`、`package-connector.sh`、`test-db.sh` 等）、`tests/e2e/`、`docs/deployment.md`、`.gitignore` 补充（如 `tmp/` 已有）、根 `docker-compose` 相关说明。不改业务实现与 `spec/`。

## 背景与指针

- 必读：`notes/implementation.md` 第 0、1、2、7、8、9 节；`docs/design/systems/platform.md`、`docs/design/acceptance.md`；`docs/adr/0007`、`0004`、`0008`；`spec/openapi/*`、`spec/schemas/*`、`docs/current.md` 第 12 节。
- 环境：Docker 29 + Compose v5；本机已有镜像 `pgvector/pgvector:pg16`、`node:20-slim`、`python:3.12-slim`；Docker Hub 直连不可达，构建时 Go 用 `golang.google.cn`，Python 用 pypi，模型用 `hf-mirror.com`，npm 优先 npmjs（失败换 npmmirror）；构建参数可覆盖。WSL 下 `/tmp` 每次调用失效，所有脚本状态放仓库内 `tmp/`。
- 架构/接口由 spec 决定；平台脚本按契约走公开 API；可参考实现中的配置项（`notes` 第 3/4/5 节）。实现合并后以其 README 为准；发现配置不一致先对齐并记录。

## 交付物

1. `docker/compose.yaml` + `docker/center.Dockerfile` + `docker/center-entrypoint.sh`（`docker/embedding.Dockerfile` 由 T02 在 `src/embedding/Dockerfile` 提供，compose 引用它；若 T02 放 `docker/embedding.Dockerfile`，与 T02 Comments 对齐）：
   - 服务 `db`、`embedding`、`center`；网络默认内部；仅 center 发布 `${CENTER_PORT:-8443}:8443`；db/embedding 不发布端口；健康检查；命名卷 `pgdata`、`center-data`；certs 只读挂载 `../tmp/certs:/certs:ro`；center 入口先 `migrate` 再 `serve`。
   - 非 root 运行；日志到 stdout；TLS 证书来自 `tmp/certs`；`WEB_ORIGIN=https://localhost:8443`；`DATABASE_URL`、`EMBEDDING_URL`、`JWT_SECRET` 等由 `--env-file tmp/compose.env` 注入；支持构建参数 `GOPROXY`/`NPM_REGISTRY`/`HF_ENDPOINT`/镜像名覆盖。
   - `center.Dockerfile`：多阶段（node 构建 web；Go 构建中心；运行阶段 node:20-slim 或等价含 CA 基础镜像，复制二进制 + `web/dist` + entrypoint）；健康检查使用中心二进制 `health --url https://127.0.0.1:8443/api/v1/health --ca /certs/ca.crt`（或 compose healthcheck 等价）。
   - `docker build` 在本机实际跑通；首次构建可接受数分钟；记录构建耗时/注意事项。
2. `scripts/gen-certs.sh`：生成 `tmp/certs/{ca.crt,ca.key,center.crt,center.key,connector.crt,connector.key}`；CA 365 天；center SAN `DNS:localhost,IP:127.0.0.1`；connector SAN 加非回环本机 IP（自动检测 + `EXTRA_SAN_IPS`）；幂等；`--force` 重建；输出仅路径/指纹，不泄露私钥。
3. `scripts/dev-up.sh` / `dev-down.sh`：
   - 生成 `tmp/compose.env`（随机 `JWT_SECRET`、可选的 `ADMIN_INITIAL_PASSWORD` 或明确让中心生成到 `/data/admin-initial-password`；E2E 需要可读，脚本可读取 `docker compose exec` 或 volume 文件；实现时选择一种稳定方式并在文档写清）；`gen-certs.sh`；`docker compose --env-file tmp/compose.env -f docker/compose.yaml up -d --build`；等健康；输出访问地址、admin 密码交付方式（路径/命令，不打印密码明文到日志文件？本地 runbook 可提示 `cat`）。
   - `dev-down.sh`（保留卷；`--volumes` 清理；`--purge` 可清 `tmp/e2e` 等）。
4. 连接器打包脚本：`scripts/package-connector.sh` 调用 T03 的打包/T 构建，产出 `tmp/connector-package/feedstock-connector-<platform>.tar.gz`；验证解压后 `--help` 与至少一次启动/接入（配合 E2E 环境或 fake center）；记录结果。避免与 T03 的 `src/connector` 内部脚本冲突。
5. 后端 E2E：`tests/e2e/backend.py`（Python 3 标准库，`ssl` 信任 `tmp/certs/ca.crt`；可 `urllib.request`/`http.client`）或等价；`scripts/e2e-backend.sh` 调用：
   - 覆盖 `notes/implementation.md` 第 7 节列出的 1–12 项（账户/改密/策略；用户/组/PAT/连接器/凭据；连接器启动+心跳在线；项目接入 created/unchanged/updated/移除恢复 + 全部负向与并发；检索全部模式/过滤/分页/可见性/溯源字段；授权申请/审批/组动态/restricted view/批量/管理权/禁止转授/admin 约束；取数 L1/L2、ticket 一次性/过期/撤权/hidden/停用/hash 变化/离线；越权与审计范围；连接器离线与恢复、重启数据保留；停用/重置/启用；日志敏感扫描；写出 `tmp/e2e/e2e-state.json`）。
   - 使用真实 Compose 栈、真实 PostgreSQL、真实 embedding 与真实连接器（`src/connector/dist`）；通过 `CLOCK_OFFSET` 重启 center 验证过期/离线（避免长等待），测试后恢复。
   - 连接器由 E2E 启动（`node src/connector/dist/server.js --config tmp/e2e/connector.json`）；写 `tmp/e2e/connector.json`（含 `connector_id`、`credential`、`center_url`、`ca_cert_file`、`listen_port` 9443、`public_fetch_url`、`storage_dir`、`allowed_origins` 等），供 Web 测试复用；E2E 结束可停连接器，Web 测试的 `run.sh` 会按需重启。`e2e-state.json` 字段见 notes 第 7 节。
   - 步骤失败时输出清晰诊断（脱敏：不打印密码/凭据/ticket 明文；失败可打印状态码/code/request_id）。
   - 覆盖清单：非回环接入拒绝（连主机 IP + 伪造请求头）、空列表、L3/L4、密级变更、高于项目最高密级、hash 不匹配、并发同项目冲突、中心不可用重试、连接器本地存储原子性/崩溃恢复（可在 E2E 里覆盖基本重启/恢复，详细故障注入由 T03 测试覆盖）、隐藏/恢复、组动态、管理权不能转授、admin 不能自授权/审批自己受益人、ticket 过期/重放/撤权/停用、离线取数失败、审计范围/字段/无敏感、日志扫描。
6. `scripts/e2e.sh`：一键编排 `dev-up` → `e2e-backend.sh` → `tests/web/run.sh`（若 `web` 与测试就绪）→ 日志检查 → 汇总输出；任一步失败非零退出；支持 `--skip-web`/`--no-build` 等合理开关；输出可作验收证据。日志检查：扫描 `docker compose logs` 与 `tmp/e2e/connector.log`，确认不出现 admin/用户密码、PAT 明文、连接器凭据明文、ticket 明文、已知原文片段；只输出命中类别/数量。
7. `scripts/test-db.sh`：起临时 pgvector 容器供 Go 测试（或说明用 `tests/center/run.sh`）；与 T04/T05/T06 的测试命令对齐，写入文档。
8. `docs/deployment.md`：前置条件；证书生成与信任（含浏览器信任组织 CA、Playwright 忽略证书仅测试、Edge 人工导入）；Compose 构建/启动/停止/清理；初始 admin 密码交付与首次改密；环境变量表（JWT_SECRET、ADMIN_INITIAL_PASSWORD/文件、WEB_ORIGIN、DATABASE_URL、EMBEDDING_URL、CLOCK_OFFSET、镜像/代理参数）；连接器打包/安装/配置/服务化（Linux 验证；Windows/macOS 未验证）；验收脚本使用；日志与最小披露；数据丢失风险（无备份恢复/不自动清理）；端口与网络（仅 center 对外、db/embedding 内部、连接器单端口 HTTPS、CORS、跨设备取数说明）；故障排查；已知限制/未完成项。
9. Comments：分支/提交；构建与 E2E 实际运行输出摘要（成功/失败用例数、耗时、日志扫描结果）；环境/镜像耗时；与实现配置不一致处；遗留风险。若实现尚未合并导致无法完整运行，先完成可独立验证部分（证书、compose 构建、脚本语法、打包），并在 Comments 说明阻塞点，待合并后继续运行。

## 验收

- 从干净状态 `bash scripts/dev-up.sh` 可启动并健康；`bash scripts/e2e-backend.sh` 全绿；`bash scripts/e2e.sh` 全绿（含 Web，若 T08 已就绪）；日志扫描通过；连接器包可解压运行。
- 文档足以让用户在 Linux 本机复现验收；不泄露秘密；无备份/恢复等范围外承诺。
- 不修改业务实现；发现缺陷记录 Comments 并在 E2E 中暴露，通知 lead 修复。

## 完成后

- 更新 ticket `Status: done`，Comments 写清分支/提交、运行结果、构建/镜像注意事项、遗留。
