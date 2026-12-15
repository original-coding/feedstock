# T09 平台：Compose、证书、本地验证与后端 E2E

> Status: done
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


## Comments

### 交付状态

- 分支：`t09-platform`（worktree `.worktrees/09-platform`）；已合并集成分支至 `c6492c6`（T01–T06、T08 全部在内）。
- 本 ticket 实现提交：`ca7b984`（骨架）、`d08b413`（部署手册+E2E/打包）、`e2b0343`（证书权限/非 root 组修复）、`9a64ec8`（Web 接入）、`b9b452f`/`d9cfba6`（E2E 断言/时钟恢复）、`c5b7b98`（`--with-gates`）、`2dde6c7`（合并 T08 最终版）；本 Comments 提交紧随其后。
- 写入范围：`docker/`（`compose.yaml`、`center.Dockerfile`、`center-entrypoint.sh`）、根 `.dockerignore`/`.gitignore` 补充、`scripts/`（`gen-certs.sh`、`dev-up.sh`、`dev-down.sh`、`e2e-backend.sh`、`e2e.sh`、`package-connector.sh`、`test-db.sh`、`lib.sh`）、`tests/e2e/`（`backend.py`、`e2e_common.py`、`logscan.py`、`mint_pat.py`）、`docs/deployment.md`、本 ticket。未修改业务实现、`spec/`、`web/`、`src/`（仅使用/验证）。
- 未提交 `tmp/`、证书、构建产物、连接器包、`src/connector/dist-package`、`web/dist`、`node_modules`、`.browser-tmp` 或秘密；worktree 干净。

### 最终全量实测（验收证据）

命令：`bash scripts/e2e.sh --with-gates`（2026-12-15 12:38–12:42 CST；Docker 29.7.2 + Compose v5.5.0；WSL2/Ubuntu；Go 1.23.6；镜像 `feedstock-center:local` 234MB、`feedstock-embedding:local` 768MB、`pgvector/pgvector:pg16`、`node:20-slim`）。
**结果：exit 0，结论“全绿”。**

| 步骤 | 结果 | 耗时 | 证据 |
| --- | --- | --- | --- |
| reset（`dev-down --volumes --purge`） | OK | 1s | `tmp/e2e-run/reset.log` |
| dev-up（构建/启动/健康） | OK | 11s（镜像层已缓存） | `tmp/e2e-run/dev-up.log`、`tmp/final-e2e-console.log` |
| 后端 E2E（`tests/e2e/backend.py`） | **59/59 通过**，0 失败（run_id `a128a6`） | 48.2s | `tmp/e2e-run/backend.log`、`tmp/e2e/report.json` |
| 连接器打包+解压+冒烟 | OK | 14s | `tmp/e2e-run/package.log`、`tmp/connector-package/package-info.txt` |
| Web E2E（`tests/web/run.sh`） | **15/15 通过**，0 failed/0 skipped/flaky（75.8s） | 79s | `tmp/e2e-run/web.log`、`.browser-tmp/out/web-e2e-summary.txt`、`web-e2e-report.json`、57 张截图、`web-e2e-html/` |
| 日志敏感扫描（`tests/e2e/logscan.py`） | **0 命中**（7 个来源、8 类秘密 + token 前缀模式） | <1s | `tmp/e2e-run/logscan.log`、`tmp/e2e/logscan.json` |
| 门禁：Go 测试（`tests/center/run.sh -count=1 ./...`，临时 PG `55439`） | 全绿（60 个顶层测试，`tests/center` 41.7s） | 47s | `tmp/e2e-run/go-test.log` |
| 门禁：`scripts/contract-check.sh` | 全绿（契约 210、连接器 97、canonical 向量、SDK 无漂移/TS/Go 编译；跑后清理 `tmp/sdk-gen`） | 17s（缓存已建） | `tmp/e2e-run/contract-check.log` |
| 门禁：embedding `uv run pytest -q` | 74 passed（含真实模型） | 1s | `tmp/e2e-run/embedding-test.log` |
| 门禁：`web npm run check` | 全绿（typecheck + 65 单测 + build） | 3s（缓存已建） | `tmp/e2e-run/web-check.log` |

完整控制台输出：`tmp/final-e2e-console.log`；各步骤日志：`tmp/e2e-run/*.log`。

### 分项覆盖摘要（notes 第 7 节 1–12）

- **1 账户/登录/改密**：admin 初始密码登录→强制改密；弱密码 422；其他 session 失效、旧密码失效、旧 session 401；PKCE S256→JWT claims（iss/sub/aud/iat/exp/jti，无 role/is_admin/clearance）→PAT；错误密码/停用登录 deny 审计；登出撤销 session+refresh。
- **2 用户/组/PAT/连接器**：建 alice/bob/charlie/dave；组 `运营组`（owner=charlie，admin/charlie 管成员，bob 越权 403，组 owner 不自动获资源权）；PAT 明文只显示一次/列表不含/撤销失效；连接器凭据只显示一次、admin 见全部/普通用户只见自己、admin 重置/撤销凭据（旧失效、心跳/online 变化）、凭据不能当用户 token。
- **3 连接器**：真实 `src/connector/dist/server.js` 启动、心跳 online、fetch_url/版本/磁盘字段；CORS 预检（允许来源 204+头、非允许无 ACAO、GET 不支持）。
- **4 接入**：CLI 接入 `运营周会` created/unchanged/updated、同路径 `file_id` 不变、移除/恢复（`file_id` 与授权保留）、移除后对所有 API 不可见；本地负向（空列表/L3/L4/hash 不匹配/缺文件/非法路径/重复 path/超 10 标签/缺或错 PAT/缺或错连接器凭据）；非回环来源（连主机 IP `172.27.152.155` + 伪造 `X-Forwarded-For`/`Forwarded`/`X-Real-IP`）403 且未建项目；中心独立校验（缺 schema/版本/算法/空列表/L3/L4/hash 不匹配/非法路径/密级变更）并校验 deny 审计与快照不变；停 center 后接入 503 `service.unavailable`、快照不变、重启后重试 `updated`；连接器本地并发与中心协议并发均出现 409 `connector.conflict`；`管理员临时库`（admin 所有）接入。
- **5 第二项目**：`研发知识库`（L1，2 文件；后续加 `规范/发布流程.md`）；高于项目最高密级（省略=L2 与显式 L2）连接器/中心均 422 `ingest.unsupported_classification`。
- **6 检索**：无 q 排序（updated_at desc + project_id）与字段完整；keyword（`收入`、`收入 人员` 仅项目摘要命中 matched_files=[]、无关词）；snippet=前 200 rune+“…”；semantic（`收入周报`/`回款`）与 hybrid（`回款`/`周会`、默认 hybrid）matched_by；embedding 停服时 semantic 503、keyword 仍可用；过滤组合（connector_id/tag 计数/classification/path/project_name/updated_from/to/access_status）与非法参数 422；分页不重不漏/越界空页/total；restricted（view 授权 pending→active、hidden 阻断、恢复 restricted 旧授权生效、撤销后不可见、恢复 public）与 hidden（bob 不可见、owner/admin 可见、admin 检索含 hidden）。
- **7 授权/取数**：未授权 L2 403+deny；L1 直接取数（字节/hash/Content-* /CORS 头）；申请→待办可见性→批准→access_status/access_summary；ticket 5 分钟、一次性、并发仅一次成功、绑定不符 401 且不消费、重放 409 `ticket.used`；`CLOCK_OFFSET=6m`→401 `ticket.expired`；`CLOCK_OFFSET=8m`+停连接器→online=false、409 `connector.offline`、旧/新取数失败、重启连接器/恢复时钟后成功且数据保留；hidden 文件（旧 ticket 401、新 ticket 404、恢复后成功）；撤权后旧 ticket 401 `ticket.invalid`、新 ticket 403；移除/恢复 L2 文件后原授权继续生效；组授权动态（离组失效/重入恢复/撤销失效）；批量同密级/跨 owner/`fetch_raw` 对 L1 422；普通用户越权申请 403；owner 自申 422；管理权（L2 审批、管理普通授权/改摘要/标签、不可改 discoverability、不可转授、admin 强制撤销后失权）；admin 不能读 L2 原文/不能自授权/不能审批自己为受益人；拒绝申请与撤回；`CLOCK_OFFSET=192h` 待审批过期（`grant.expire` 审计、expired 状态、批准 409）；`fetch_raw` 对 L1 拒绝。
- **8 越权与审计**：普通用户管理端点 403 `auth.forbidden`；可见但无权改文件摘要 403 `access.denied`+`file.update` deny；不存在项目 404；审计范围（bob 仅自己/受益相关，alice 仅自己资源/操作，admin 全部）；字段完整、倒序、过滤/分页、时间窗；审计事件敏感扫描 0 命中；`search.execute` 不记 q；取数仅 `ticket.issue`/`ticket.redeem`、无下载回执；无审计更新/删除端点且数量不变。
- **9 连接器离线/恢复/重启**：见 7 与 5.4；重启后项目/授权/文件保留；连接器本地 `blobs/`、`current/` 存在。
- **10 账户安全**：停用 bob→PAT/session/access token/refresh 立即失效、已发 ticket 核销 401 `ticket.invalid`、重新启用后原授权恢复并可取数；管理员重置密码→旧密码/旧 session 失效、PAT 被强制改密拦截（`/auth/me` 例外）、新密码登录强制改密、弱密码拒绝、改密后可用；admin 不可被停用。
- **11 日志扫描**：`docker compose logs`、`tmp/e2e/connector.log`、打包冒烟日志、`.browser-tmp/out/*.log`（Web 状态/测试连接器）、步骤日志；8 类秘密字面量 + `fspat_`/`fsc_`/`fst_` 前缀模式；0 命中；只输出类别/数量。
- **12 产物**：`tmp/e2e/e2e-state.json`、`tmp/e2e/connector.json`、`tmp/e2e/scan-secrets.json`（均 `0600`）、`tmp/e2e/report.json`、`tmp/e2e/logscan.json`；state 字段与 T08 约定一致（`base_url`、`ca_cert`、`admin`、`users`、`groups`、`connectors`、`projects`、`files`、`connector_config`、`storage_dir`；密码为结束时当前有效密码、无强制改密；bob 无 active `fetch_raw`、项目均 public，供 Web 自行申请/验证）。

### 连接器包与构建耗时

- 打包：T03 `npm run package`（含 verify-package 自检）+ 我方脚本复制/解压/`--help`/`--version`/启动/在线/CLI 接入冒烟，共 14s；产物 `tmp/connector-package/feedstock-connector-linux-x86_64.tar.gz`（43,926,654 字节，sha256=`7fccd59a6f8b8aa21a5df33e5eaaafebf67ee0d8b999949df9888b8c54ca9fe3`；内含 `bin/feedstock-connector` wrapper、`runtime/bin/node`、`dist/`、示例配置、README/docs/BUILD-INFO）。冒烟：解压包启动→中心 online=true→包内 CLI 对 `研发知识库` 接入 `unchanged`（独立 storage，未改中心快照）→停止。
- 构建耗时（本机实测）：embedding 镜像首次 52.1s（含 uv 依赖 + 模型经 hf-mirror 预下载/重试）；center Go 阶段单独探针 17.5s（下载 Go 1.23.6 + 模块）；完整 center 镜像（含 Web 构建）首次 9.1s（层缓存已暖）；`dev-up.sh --build` + 启动 + 健康 11s（全缓存）/14.2s（Web 层变更）；从零首次构建预计约 1–2 分钟（取决于网络）。
- 环境注意：本机 `~/.docker` 只读导致 buildx 写活动时间失败 → 脚本自动把 `DOCKER_CONFIG` 指向 `tmp/docker-config`（`lib.sh`/`logscan.py` 已处理，文档已写）。

### 发现的问题/不一致与处理（均未改业务实现）

1. **证书权限导致 center 非 root 启动失败（平台侧，已修）**：`gen-certs.sh` 的 `umask 077` 使 `tmp/certs` 目录 0700、私钥 0600，center 以 uid 10001 运行时 `open /certs/center.crt: permission denied` 并重启循环。修复：目录 0755、证书 0644、私钥 **0640**（组可读、不 world-readable），复用旧证书时自动修正权限；`compose.yaml` center 改为 `user: "10001:${HOST_GID:-1000}"`；`dev-up.sh` 自动写 `HOST_GID=$(id -g)` 并保留；`docs/deployment.md` 增补权限/`HOST_GID`/故障排查。修复后 T04 非 root 运行正常。
2. **Web E2E 首轮 12/1/2 失败（T08 侧，已由 T08 修复）**：`06-users-groups-audit.spec.cjs` 等 `waitToast('已移出')`，而 UI 文案为 `已将 <display_name> 移出「…」`；已核实后端 `group.member_remove` 成功并留审计（charlie，`recorded/ok`），非后端缺陷。T08 提交 `a3d2aa9` 修正断言（并移除硬编码显示名）后 15/15 通过。
3. **`CLOCK_OFFSET=8d` 非法**：T04 使用 Go duration 解析，`d` 不支持；E2E 改为 `192h`（8 天），文档同步。**行为注记**：center 启动即扫 + 每 10s 后台过期扫描，推进时钟后 pending 可能已被持久化为 `expired`，随后 `approve` 返回 409 `grant.invalid_state`（非 pending）；若尚未扫描则由 `approve` 惰性过期返回 409 `grant.expired`。两者均符合 notes（“已过期先持久化 + grant.expire 审计”；“非 pending → invalid_state”）。E2E 接受两码并校验 `grant.expire` 审计、`expired` 状态且未变 active。
4. **`/auth/me` 与强制改密/密码重置语义**：密码重置撤销 session/refresh、保留 PAT，并置 `password_change_required=true`；`/auth/me` 属豁免端点仍返回 200，PAT 访问非豁免端点返回 403 `auth.password_change_required`。E2E 按此断言（非缺陷，符合 notes 3.1/3.8）。
5. **nil UUID 查询参数**：`00000000-…` 被 T04 `queryUUID` 判为非法 UUID → 422 `validation.failed`；不存在的资源测试改用非 nil 随机 UUID 以验证 404。属实现约定，非缺陷。
6. **Web 测试临时第二个连接器占随机空闲端口**：T08 global-setup 为下载测试在随机端口启动第二个真实连接器（测试期存在、结束即停，非常驻服务；固定服务端口仍只有 8443/9443）。已在 `docs/deployment.md` 记录；如环境有严格端口策略需知悉。
7. **`scripts/e2e.sh` 与 T08 dist 校验**：默认 `--build` 时设置 `WEB_E2E_SKIP_DIST_CHECK=1`（刚用当前源码重建，避免本地遗留旧 `web/dist` 误报）；`--no-build` 时保留 `run.sh` 一致性检查并在不一致时退出 5。`e2e.sh --with-gates` 固定“Go 测试 → contract-check（清理 `tmp/sdk-gen`）→ embedding → web check”顺序。
8. **审计/E2E 夹具自身问题（已修）**：classification 过滤按“存在可见文件该密级”（运营周会同时含 L1/L2 文件）；audit 精确匹配 `resource_id`；并发/过期/重置等断言按实现语义修正；`tests/e2e/backend.py --self-test` 覆盖快照固定向量/PKCE/脱敏。

### 遗留与风险

- 仅在 Linux/WSL2 验证；Windows/macOS 连接器、Edge 人工导入证书、systemd 服务化未自动化验证（范围外，沿用 ADR-0007）。
- 无备份/恢复/自动清理；`e2e.sh` 默认重置数据卷（会丢数据）；`tmp/e2e/*` 含当前有效密码/凭据（0600，勿提交/外传）。
- E2E 用时钟偏移覆盖 ticket 5 分钟、连接器离线 60s、待审批 7 天；**90 天 active 授权过期**与 30 分钟 access/8 小时 refresh TTL 未在真实栈用时间旅行覆盖（由 T04/T06 单测/集成测试覆盖）。
- 语义检索断言依赖真实模型 `BAAI/bge-small-zh-v1.5`（默认阈值 0.45）；更换模型/版本或阈值后需复核 E2E 查询断言。
- 真实业务语料/检索质量（L5）、MCP/检索 CLI/项目 ZIP/Range/回执/字段级脱敏/L3-L4 等不在本轮范围。
- T07 代码评审/加固可能带来行为或脚本调整；最终验收记录由 T10 汇总（`docs/acceptance-record.md`）。
- 证书/非 root：`HOST_GID` 必须与运行 `gen-certs.sh` 的宿主机用户主组一致；换用户或 `--force` 后重跑 `dev-up.sh`（脚本会修正权限）。
