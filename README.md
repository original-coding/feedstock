# feedstock

本仓库构建一个面向 LLM 与 agent 的数据供给层：原始数据留在本域、受控访问；中心侧只用摘要描述完成集中检索；通过统一接入标准与 SDK（API / CLI / MCP / SKILL）把治理后的数据精确、安全地交给 agent。

技术迭代方向见 [docs/roadmap.md](docs/roadmap.md)。

## 核心概念

- **数据源（Source）**：原始数据的拥有者与存储域。数据源保留原始字节，并决定谁能读。
- **描述符（Descriptor）**：原始数据的摘要与契约，包含语义摘要、结构、定位方式、访问策略、版本与新鲜度、质量信号。中心只索引描述符。
- **目录（Catalog）**：描述符的集中索引与检索面。
- **检索服务（Retrieval）**：按查询返回候选描述符，并在授权后组装上下文包。
- **上下文包（Context Package）**：交给 LLM 的最终输入，含摘要、片段或引用、出处、时效与权限标记。
- **连接器（Connector）**：实现接入标准、把数据源注册进目录的适配器。
- **表面（Surface）**：HTTP API、CLI、MCP、SKILL 四种调用形态，共享同一核心。

## 不变量

1. **原始数据不出域**：目录只收描述符、定位指针与策略允许的片段，整份原文留在 Source。
2. **单一核心，多表面**：检索、策略、组装逻辑只在 core 实现一次；表面只做协议适配与参数校验。
3. **服务端裁决**：每次检索与取数都由服务端按策略判定，客户端传来的角色或权限声明不可信。
4. **结果可追溯**：每条结果携带 source id、locator、version 或 hash、freshness、policy 标记；缺任一项即视为不合格结果。
5. **契约先行**：`spec/` 中的接入标准是唯一事实源。改契约时同批更新 schema、SDK、示例与契约测试。
6. **最小披露**：默认返回摘要与引用；原文按需、按范围、按权限获取，并记录审计。

## 目标布局

本节按 MVP 实际落地结构调整；与初始布局的差异见本节末尾，调整目录时同步更新本节。

```
AGENTS.md        指向 README.md 的符号链接（仓库约定与入口）
.agents/skills/  项目专用 SKILL 预留目录（MVP 未新增）
spec/            数据接入标准：OpenAPI、JSON Schema、错误码、审计动作、固定向量
src/             实现源码
  cmd/center/    中心可执行入口（migrate / serve / health）
  core/          中心核心：账户、组、连接器、目录、接入、检索、授权、ticket、审计、策略等
  surfaces/http/ HTTP 协议适配层（MVP 唯一表面；cli/、mcp/ 后续再建）
  sdk/           面向接入方与调用方的 SDK（Go/TS 生成物与无漂移检查）
  connector/     连接器（TypeScript/Node；含本机接入 CLI 与打包脚本）
  embedding/     feedstock 自有 embedding 服务（Python/FastAPI + fastembed）
web/             管理与发现界面（React + TypeScript + Vite SPA，由中心同源提供）
docker/          Compose、center Dockerfile、入口脚本
scripts/         证书、启动/停止、验收、连接器打包与测试库脚本
tests/           契约、中心、连接器、embedding、后端 E2E 与 Web Playwright 测试
docs/            业务规则、部署与实现文档、技术设计、ADR、验收记录
```

与初始布局的差异：

- 新增 `src/cmd/center/` 作为中心可执行入口；`src/core/` 按领域拆成多个包（`auth`、`catalog`、`ingest`、`search`、`grants`、`tickets`、`policy`、`audit` 等）。
- `src/surfaces/` 在 MVP 只落地 `http/`；检索 CLI 与 MCP 表面不在本轮范围，未建 `cli/`、`mcp/`。
- `web/` 为 React 18 + TypeScript + Vite 手写 CSS 的 SPA（无重型 UI 库），构建产物 `web/dist` 由中心同源提供；Playwright 规格在 `tests/web/`。
- 平台能力落在 `docker/`（`compose.yaml`、`center.Dockerfile`、`center-entrypoint.sh`）、`scripts/` 与 `tests/e2e/`；embedding 镜像由 `src/embedding/Dockerfile` 构建。
- `spec/` 实际分为 `openapi/`、`schemas/`、`fixtures/`；`tests/` 按契约、中心、连接器、embedding、后端 E2E、Web 分组。
- 初始布局中的 `GLOSSARY.md` 尚未单独建立（按 `docs/agents/domain.md` 约定可缺省；术语与业务规则以 `docs/current.md` 与 `docs/design/` 为准）；`.agents/skills/` 目前仅有占位文件，MVP 未新增专用 SKILL。
- 实现期 worktree/分支模式（集成分支 + 每 ticket worktree）见 [docs/design/worktrees.md](docs/design/worktrees.md)。

## 接入标准必须回答的问题

每个描述符至少覆盖：

- 身份与出处：source id、owner、原始 locator。
- 语义摘要：面向 LLM 的高质量摘要，以及适用与不适用场景。
- 结构：字段、类型、粒度、脱敏样例。
- 访问：认证方式、策略、可返回字段、脱敏规则。
- 时效：版本、更新时间、过期语义。
- 质量：可信度、覆盖范围、已知缺口。

## 改动流程

1. 判断改动落在哪层：契约、核心、表面、SDK 或文档。
2. 契约变更先改 `spec/`，再改 core，最后改表面与 SDK。
3. 新增表面时复用 core，只写协议适配与参数映射。
4. 提交前跑与改动相关的测试：契约变更跑契约测试和生成物一致性检查，功能变更跑相关集成/E2E；全量测试、异常边界和完整 HTTP 检索在集成节点或全量验收时执行，不随每次常规迭代全量运行。MCP 表面进入范围后再增加 MCP 端到端检索。

完成标准：与改动相关的测试通过，且新增行为在 `docs/` 有对应说明；全量验收时再全部通过完整门禁。

## 命令与验证

### 前置环境

| 依赖 | 要求 | 说明 |
| --- | --- | --- |
| 操作系统 | Linux（WSL2 可用） | 本轮在 Ubuntu 22.04 / WSL2 验证；Windows/macOS 连接器未验证 |
| Go | 1.23+（验证 1.23.6） | 中心与 Go 测试 |
| Node / npm | Node 20 或 22（验证 22.22.2） | 连接器、Web、SDK 生成物 |
| Python / uv | Python 3.12（embedding；由 uv 管理）、uv | embedding 与契约测试（`contract-check.sh` 优先用 uv 建 `tmp/contract-venv`） |
| Docker + Compose | Docker 29+、Compose v5（`docker compose`） | 真实开发/验收栈（db/embedding/center）；本机已有 `pgvector/pgvector:pg16`、`node:20-slim`、`python:3.12-slim` |
| 其他 | `openssl`、`curl`、`tar`、`python3` | 证书、验收脚本、打包 |
| 浏览器（Web E2E） | 系统 Chrome + 全局 Playwright（本机 `/opt/dsh-e2e/node_modules`） | 仅 Web 界面验收；Edge 人工验收见 [docs/web.md](docs/web.md) 第 7 节 |
| 端口 | 8443（center）、9443（连接器）；`db`/`embedding` 不发布 | 同一时间只运行一个 `feedstock` Compose 项目 |

- 工具链：本仓库开发环境的 Go/Node/uv 与镜像源位于主工作区 `tmp/toolchain/env.sh`；在 bash 中先 `source` 它（worktree 内脚本会自动回退加载主工作区该文件）。系统已自带上述工具时可跳过。
- 首次构建需要网络（Go 模块、npm、PyPI、embedding 模型）；镜像、代理与模型下载参数见 [docs/deployment.md](docs/deployment.md) 第 2.1、6.3 节。
- 所有验收状态写在仓库内 `tmp/`、`.browser-tmp/`（已 gitignore），不依赖系统 `/tmp`。

### 本地验收快速路径

```bash
source /home/lightning/work/feedstock/tmp/toolchain/env.sh   # 如本机尚未加载工具链（路径按实际环境调整）
bash scripts/dev-up.sh             # 生成 env/证书 → 构建镜像 → 启动 → 等健康（https://localhost:8443）
bash scripts/e2e.sh --with-gates   # 全量验收：重置 → 后端 E2E → 连接器打包 → Web E2E → 日志扫描 → 代码门禁
bash scripts/dev-down.sh --volumes # 结束并清理数据卷；加 --purge 同时清理 tmp/e2e 与连接器包
```

- **`scripts/e2e.sh` 默认重置 `feedstock` Compose 项目**：删除 `pgdata`、`center-data` 数据卷与 `tmp/e2e`（保留 `tmp/compose.env` 与 `tmp/certs`）；不要在有价值数据上运行。运行前确保 8443/9443 空闲，同一台机器不要并行跑多个栈。
- `--with-gates` 追加代码门禁：Go 测试（临时 PG 默认 55439）→ `contract-check.sh`（含连接器测试）→ embedding pytest → Web `npm run check`。仅做行为验收时可省略 `--with-gates`；其余开关与失败诊断见 [docs/deployment.md](docs/deployment.md) 第 8.1 节。
- 产物：`tmp/e2e-run/summary.log`（各阶段 passed/耗时、日志扫描、连接器包）、`tmp/e2e-run/*.log`、`tmp/e2e/report.json`、`tmp/e2e/logscan.json`、`.browser-tmp/out/`、`tmp/connector-package/`。本次实测见 [docs/acceptance-record.md](docs/acceptance-record.md)。
- `tmp/e2e/e2e-state.json` 等文件含当前有效密码/凭据（权限 0600），仅限本机验收，不提交、不外传。

### 演示环境（示例数据）

**长期演示 / 与开发解耦（推荐）**：一键部署到仓库外的独立目录，默认 `https://localhost:8543/`，与开发栈（8443/9443/9444、Compose 项目 `feedstock`）并存且互不影响；继续开发/跑 E2E 不会影响演示：

```bash
bash scripts/demo.sh --help                         # 单脚本帮助：访问地址、账号、命令与选项
bash scripts/demo.sh deploy --dir /home/lightning/work/feedstock-demo
# 部署后：cd /home/lightning/work/feedstock-demo && ./demo.sh --help | info | eval | status | up | down | logs | windows
# 访问 https://localhost:8543/ ；更新重部署：提交后重新执行 scripts/demo.sh deploy --dir <目录>
```

- 单脚本：部署与日常管理都在 `scripts/demo.sh`（部署后在目标目录内为 `<目录>/demo.sh`）；访问地址、演示账号、端口、CA 与全部命令见 `--help`，也可用 `./demo.sh info` 单独输出访问地址与演示账号。
- 隔离：目标目录 `app/` 为 `main` 提交快照；独立 Compose 项目/网络 `feedstock-demo`、端口 8543/9543,9544、镜像 `feedstock-demo-*:<sha>`、卷 `feedstock-demo_*`、连接器 `feedstock-demo-connector-*`。部署只依赖 Docker/git/bash/openssl/curl/python3（不依赖开发 Go/Node/uv 工具链）。详见 [docs/demo-deploy.md](docs/demo-deploy.md)。
- Windows：在部署目录运行 `./demo.sh windows`（同一固定测试 CA，无需重装信任）；打开 `https://localhost:8543/`，如之前开过旧页面请完全重启浏览器。
- 语义召回：`./demo.sh eval` 运行项目级召回评测（Recall@1/3/5/10、strict@5、MRR、nDCG@10、候选 Recall@100、反例与权重/k/floors 参数扫描；T22 多路加权 RRF 实测基线以 [docs/semantic-recall.md](docs/semantic-recall.md) 为准），设计与公开集结果见 [docs/design/semantic-recall.md](docs/design/semantic-recall.md)。

**开发内置演示（本地迭代/验收）**：

```bash
bash scripts/demo-up.sh            # 重置并启动开发演示栈（8443/9443/9444）+ 两个连接器 + 示例数据
# 访问 https://localhost:8443/ ；演示账号与密码、数据清单、演示动线见 docs/demo.md
bash scripts/demo-down.sh --volumes --purge   # 演示结束并清理
```

- 演示环境复用同一份 Web/后端实现，仅额外提供 `scripts/seed-demo.py` 与 `scripts/demo-up.sh`/`demo-down.sh`；全部为合成示例数据，固定演示密码仅本机使用。
- 演示账号（两种部署相同）：`admin / DemoAdmin123`、`zhangwei / DemoUser123`、`lina / DemoUser123`、`wangqiang / DemoUser123`、`chenjing / DemoUser123`；浏览器需信任仓库固定测试 CA `docker/certs/test-ca.crt`（安装一次、长期有效）。Windows 一键配置（CA 信任 + WSL 端口/HTTPS 检查）：`powershell -NoProfile -ExecutionPolicy Bypass -File "\\wsl.localhost\Ubuntu-22.04\home\lightning\work\feedstock\scripts\windows-demo-setup.ps1"`，然后完全重启 Chrome/Edge；详见 [docs/demo.md](docs/demo.md) 第 2 节。
- 开发内置演示与开发栈共用 8443/9443/9444 和 Compose 项目 `feedstock`；不要与独立演示混淆。演示前不要运行 `scripts/e2e.sh`（会重置开发数据）；详细演示动线、数据清单与常见问题见 [docs/demo.md](docs/demo.md)。

### 分项命令

```bash
# 契约与生成物（先于 go test ./... 运行也不会因 tmp/.sdk-gen 干扰；跑完可 rm -rf tmp/.sdk-gen）
bash scripts/contract-check.sh

# Go 中心/集成测试（自管临时 pgvector，默认 55432；并行时用 PG_PORT 指定不同端口）
bash tests/center/run.sh -count=1 ./...
PG_PORT=55439 bash tests/center/run.sh -count=1 ./...
bash scripts/test-db.sh                 # 等价通用入口：临时 pgvector + go test ./...

# 后端 E2E（要求干净栈/干净 E2E 状态；--fresh 先重置）
bash scripts/e2e-backend.sh --fresh
bash scripts/e2e-backend.sh --skip-dev-up   # 栈已由 dev-up 启动时

# 连接器、embedding、Web
cd src/connector && npm test            # pretest 先构建；含固定快照向量
cd src/embedding && uv run pytest       # 含真实模型用例；首次先 uv run python -m feedstock_embedding.predownload
cd web && npm run check                 # typecheck + 单测 + build

# Web E2E（需栈运行且已有 tmp/e2e/e2e-state.json；否则退出码 2，不伪造通过）
bash tests/web/run.sh

# 连接器打包 + 解压验证 + 冒烟（冒烟需后端 E2E 产出的 state）
bash scripts/package-connector.sh --smoke
```

- 环境变量、证书信任、故障排查与各脚本细节见 [docs/deployment.md](docs/deployment.md)；Web 测试细节见 [docs/web.md](docs/web.md) 第 6 节。
- 向量方案或 embedding 模型/版本变化：当前版本不保留旧版本/旧数据兼容，不提供回填或重建工具；重置数据卷并重新接入（见 [docs/deployment.md](docs/deployment.md) 第 6.4 节）。
- 顺序提示：`scripts/contract-check.sh` 的生成物临时目录为 `tmp/.sdk-gen`（点目录，不被 `go test ./...` 扫描），因此可以先跑契约检查再跑 Go 测试；`scripts/e2e.sh --with-gates` 已固定“先 Go 后 contract-check 并清理临时目录”的顺序。
- 日常迭代只跑与改动相关的测试；全量测试、异常边界与完整门禁在集成节点或全量验收时执行（[docs/design/acceptance.md](docs/design/acceptance.md) 第 6 节）。

### 范围边界（不承诺）

MVP 不含 MCP、检索 CLI/SKILL、项目 ZIP、HTTP Range/断点续传、取数回执、字段级脱敏、L3/L4、备份恢复、登录失败锁定、SSO/MFA、连接器 IP 白名单。语义检索仅覆盖中文（不考虑英文、不承诺英文语义召回），不做 rerank/LLM 重排、正文 chunk、中文分词，不新增匹配原因字段（`matched_by` 沿用 keyword/semantic/both，`matched_files` 可为空）。Windows/macOS 连接器、Edge 人工验收、真实 CA 浏览器信任与 systemd 服务化未完成；真实业务语料检索验收（L5）未完成，不宣称领域检索验收通过。详见 [docs/acceptance-record.md](docs/acceptance-record.md) 的未完成项与 [docs/deployment.md](docs/deployment.md) 第 13 节。

## 文档索引

完整索引见 [docs/README.md](docs/README.md)。常用入口：

- 业务规则与范围：[docs/current.md](docs/current.md)、[docs/roadmap.md](docs/roadmap.md)、[docs/backlog.md](docs/backlog.md)
- 部署与验收：[docs/deployment.md](docs/deployment.md)（部署/证书/连接器/脚本/排查）、[docs/acceptance-record.md](docs/acceptance-record.md)（本次验收记录）
- 演示：[docs/demo-deploy.md](docs/demo-deploy.md)（独立演示部署：指定目录、与开发栈隔离、长期可用）、[docs/demo.md](docs/demo.md)（演示环境、固定演示账号、示例数据、演示动线与证书处理）、[docs/semantic-recall.md](docs/semantic-recall.md)（语义检索召回率评测：`./demo.sh eval`）
- 实现说明：[docs/connector.md](docs/connector.md)、[docs/catalog-search.md](docs/catalog-search.md)（含 T22 8 通道 RRF 与查询参数）、[docs/embedding.md](docs/embedding.md)、[docs/embedding-eval.md](docs/embedding-eval.md)、[docs/web.md](docs/web.md)
- 技术设计与决策：[docs/design/README.md](docs/design/README.md)、[docs/design/semantic-recall.md](docs/design/semantic-recall.md)（描述符多向量与加权 RRF 语义召回设计）、[docs/design/acceptance.md](docs/design/acceptance.md)、[docs/design/worktrees.md](docs/design/worktrees.md)、[docs/adr/](docs/adr/)（0001–0009，含 [ADR-0009 描述符多向量与加权 RRF](docs/adr/0009-descriptor-multivector-rrf-recall.md)）

## 约定

- 文档与提交信息用中文；代码标识符与对外协议字段用英文。
- 安全默认拒绝：未声明可访问的资源一律不可访问。
- 日志与错误信息不出现原始数据、凭据或未脱敏的个人信息。
- 新增运行时依赖需在变更说明中写明用途与替代方案。
- 兼容性策略：**发布稳定版本之前不做历史版本/旧数据兼容**——不保留兼容层、旧参数别名、旧数据迁移/回填工具；破坏性变更直接重置数据卷并重新接入。稳定版本发布后再定义版本兼容窗口、迁移与旧客户端支持策略。

## 技术设计

技术设计见 [docs/design/](docs/design/README.md)，已确认的架构决策记录在 [docs/adr/](docs/adr/)，当前 MVP 的业务范围以 [docs/current.md](docs/current.md) 为准；本次验收结论与未完成项见 [docs/acceptance-record.md](docs/acceptance-record.md)。

## Agent skills

### Issue tracker

Issues live as markdown files under `.scratch/<feature-slug>/`. See `docs/agents/issue-tracker.md`.

### Triage labels

Five canonical roles using the default label strings. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: current business rules in `docs/current.md`, system design in `docs/design/`, and ADRs in `docs/adr/`. Root `GLOSSARY.md` 尚未建立（缺失时按 `docs/agents/domain.md` 静默跳过；术语以 `docs/current.md` 与 `docs/design/` 为准）。See `docs/agents/domain.md`.
