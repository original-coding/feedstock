Status: done
Type: task
Area: integration
Blocked by: 01, 03
Write scope: `src/mcp/**`（删除）、`scripts/package-mcp.sh`（删除）、`scripts/e2e-mcp.sh`（删除）、`tests/mcp/**`（删除）、`docs/mcp.md`、`spec/README.md`、`docs/README.md`、`README.md`、`AGENTS.md`、`docs/current.md`、`docs/deployment.md`、`docs/connector.md`、`docs/connector-container.md`、`docs/connector-setup.md`、`docs/windows-connector-acceptance.md`、`docs/data-governance.md`、`docs/design/**`、`docs/adr/**`、`docs/backlog.md`、`src/connector/README.md`、`tests/connector/README.md`、`.scratch/connector-embedded-mcp/issues/04-retire-standalone-mcp-docs.md`；`docs/acceptance-record.md` 由 T05 负责

# 04 旧独立 MCP 退役与文档/ADR/入口收口

## 背景

按 `.scratch/connector-embedded-mcp/spec.md`（先完整阅读）§3.5，MCP 改为连接器内嵌本地 MCP：三工具、同端口 `/mcp`、loopback、连接器 PAT、下载走全局 CLI；旧独立 `feedstock-mcp` Go 进程/stdio/共享 HTTP/发布包/测试/文档全部退役，不再保留兼容层。

前置：T01（新 `spec/mcp` 契约与实现）和 T03（CLI `download`/`mcp config`）已合并；T02（容器 ingest 临时目录/移除 direct/锁）已合并。先读 01/02/03 的 Comments 与 `spec/mcp`。

## 交付

1. 删除旧独立 MCP 资产：
   - `src/mcp/**`、`scripts/package-mcp.sh`、`scripts/e2e-mcp.sh`、`tests/mcp/**`、`src/mcp/README.md`；清理仓库中仍引用这些路径/命令的脚本、README、文档、测试、CI/验收命令（保留 `.scratch/` 历史工单/spec；搜索 `feedstock-mcp`、`package-mcp`、`e2e-mcp`、`tests/mcp`、`src/mcp`、`feedstock_download_file`、`stdio` MCP、独立 MCP 进程等）。
   - 旧 `docs/mcp.md` 重写为“连接器内嵌本地 MCP 使用指南”：MCP 由连接器提供；同机 agent；`feedstock-connector mcp config [--json]` 获取 URL/PAT/CA/下载命令；`/mcp` 认证/loopback；三工具；`feedstock-connector download` 下载闭环；示例配置（通用 `mcpServers` + PAT header）；限制（仅本地、单用户、无 stdio/远程）；旧独立 MCP 不再存在。
   - 新增 ADR（建议 `docs/adr/0013-connector-hosted-local-mcp.md`）：记录连接器内嵌本地 MCP、单用户连接器 PAT、三工具、CLI 下载、容器 ingest 任务临时目录/移除 `--direct` 与跨进程锁的决策及后果；修订/取代 ADR-0010 的相关决策（保留 ADR-0010 历史文件但更新状态/引用/范围说明；按仓库 ADR 惯例处理），更新 ADR/设计文档索引。
2. 更新共享入口与范围文档：
   - `README.md`、`AGENTS.md`、`docs/README.md`：MCP 描述改为连接器内嵌本地 MCP + CLI 下载；移除 `feedstock-mcp` 独立包/`package-mcp.sh`/`e2e-mcp.sh`/`tests/mcp` 命令与导航；更新测试命令（连接器 MCP 测试、`tests/connector/test-*.sh`）；保持 README≤120、AGENTS≤180 行与 `check-docs` 通过。
   - `docs/current.md`：当前范围改为连接器内嵌 MCP（三工具、本地 loopback、PAT、CLI 下载）；不再包含独立 agent 侧 MCP/stdio/共享 HTTP；明确不提供数据治理 MCP、检索 CLI；MCP 不改变权限/审批等。不要把“远端 MCP/远端文件系统/远端下载”列为未完成或待办。
   - `docs/deployment.md`：移除 MCP 独立打包/stdio/HTTP 共享部署命令/门禁；更新连接器部署后 `mcp config`/`download`/本地 MCP 配置与验收命令；§8.4 与实际脚本一致。
   - `docs/connector.md`、`docs/connector-container.md`、`docs/connector-setup.md`：补充内嵌 MCP 端点/认证/三工具/CLI 下载/`mcp config`；更新容器 ingest（任务临时目录复制+路径改写，无宿主挂载/`--direct`/跨进程锁；存储不再有 `locks/`）；下载容器任务临时目录+宿主复制；删除旧 direct/锁/挂载描述；保持命令/路径/端口一致。
   - `docs/windows-connector-acceptance.md`：新增 Windows 下本地 MCP（`/mcp` loopback/PAT）、`mcp config`、`download`（宿主路径/覆盖/原子性）、容器无（Windows 独立包）、旧 skills/旧 MCP 无残留等人工验收项；明确未实机验证。
   - `docs/data-governance.md`：如引用检索/下载，更新为 MCP 检索/申请 + CLI 下载（数据治理仍 SKILL+CLI）；保持业务规则与 `docs/current.md` 一致；若修改需重跑 `bash scripts/package-skills.sh` 并记录摘要。
   - `docs/design/**`（systems/connector/platform/contract、acceptance、README 等）、`docs/adr/**`（ADR-0010 引用/状态、新 ADR、ADR 索引）、`docs/backlog.md`、`docs/design/windows-connector-tray.md`、`src/connector/README.md`、`tests/connector/README.md` 等：清理独立 MCP/旧下载/旧锁/旧 direct 描述；补充新测试/结构/命令。
   - `docs/acceptance-record.md` 由 T05 更新；本任务不要改该文件。
3. 验证：`bash scripts/check-docs.sh` 必须通过（链接、README/AGENTS 预算、历史词）；`grep` 确认旧 MCP 资产/命令/文档残留（允许 `.scratch` 历史）；`bash scripts/package-skills.sh`（若改 data-governance）；与 T01/T03 的契约/CLI 输出逐项核对一致。运行 `bash tests/connector/test-*.sh` 确认删除旧 MCP 后无坏引用（T05 会再全量跑）。
4. Comments 记录：删除/修改文件清单、ADR 路径与决策、文档一致性检查、残留说明、给 T05 的测试/验收记录要点（哪些 MCP 测试/命令被删、新测试入口/门禁、未完成项）。

## 验收

- 仓库中旧独立 MCP（`src/mcp`、`package-mcp`、`e2e-mcp`、`tests/mcp`、独立 stdio/共享 HTTP 文档/命令、`feedstock_download_file`、`--direct`/跨进程锁/宿主挂载说明）不再作为当前实现/待办出现；历史 `.scratch` 可保留。
- 文档准确描述：连接器内嵌本地 MCP、三工具、`/mcp` 认证/loopback、`mcp config`、CLI `download`、容器 ingest 临时目录；不把远端 MCP/远端文件系统/远端下载写成未完成项。
- 新 ADR 记录决策并更新索引/引用；`check-docs.sh` 通过；README/AGENTS 预算满足；无秘密/本机路径泄漏。

## 验证

- `bash scripts/check-docs.sh`
- `bash scripts/package-skills.sh`（如涉及 `docs/data-governance.md`）
- `grep -rn` 残留检查（`src/mcp`、`package-mcp`、`e2e-mcp`、`tests/mcp`、`feedstock_download_file`、`--direct`、`storage/locks`、`远端 MCP`、`stdio` MCP、`共享 HTTP` 等）
- `bash tests/connector/test-global-cli.sh`、`test-control-entry.sh`、`test-container-install.sh`、`test-standalone-install.sh`、`test-windows-files.sh`、`test-skill-package.sh`（若受影响）
- 在 Comments 记录结果、残留/例外、给 T05/lead 要点。

## Comments

## Comments

### 实现记录（E04）

分支 `e04-retire-docs`（基于 `integration/connector-embedded-mcp@70d81b1`）；按 lead 补充范围一并删除 `src/cmd/feedstock-mcp/**`。旧 MCP 的 Go 依赖均为标准库与仓库内部包，`go.mod`/`go.sum` 无变化（`go mod tidy` 无 diff）。`docs/acceptance-record.md`、`tests/deploy/**`、e2e 脚本未改（T05 负责）。

#### 1. 删除的旧独立 MCP 资产

- `src/mcp/**`（全部 Go 实现、测试、`assets/`、README）。
- `src/cmd/feedstock-mcp/main.go`、`main_test.go`。
- `scripts/package-mcp.sh`、`scripts/e2e-mcp.sh`。
- `tests/mcp/**`（README、`run.sh`、harness、`test_*.py`、`e2e_real.py`）。
- 仓库中已无 `src/mcp`、`feedstock-mcp`、`package-mcp.sh`、`e2e-mcp.sh`、`tests/mcp` 当前引用（历史 `.scratch` 与旧 ADR-0010 按要求保留）。

#### 2. ADR 与索引

- 新增 `docs/adr/0013-connector-hosted-local-mcp.md`：记录连接器内嵌 `POST /mcp`（同端口/TLS/CA、仅 loopback、拒绝 Origin、连接器 PAT、三工具、无下载工具）、`mcp config` 离线配置输出、宿主机 CLI `download`（目标路径/覆盖/原子写/容器 `.download-tmp`）、容器 `ingest`（`.ingest-tmp` 复制+路径改写、移除 `--direct`/跨进程锁、恢复 serve 进程内锁）、旧独立 MCP 退役与不回退兼容；含后果与限制（单用户、本地、无 stdio/远端/共享 HTTP）。
- `docs/adr/0010-mcp-surface.md`：保留历史文件，状态改为“已被 ADR-0013 取代”，顶部说明当前实现并指明历史决策不再实现；`docs/adr/0007-mvp-deployment-and-verification-scope.md` 的 MCP 引用改为 ADR-0013（并标注取代 ADR-0010）。
- ADR/设计索引更新：`docs/README.md`（0001–0013、本地 MCP 指南与连接器文档描述）、`docs/design/README.md`（系统划分/图/基线/未定稿/ADR 索引）、`docs/design/systems/contract.md`、`platform.md`、`connector.md`、`systems/README.md`。
- `spec/README.md` 与 `spec/mcp/README.md`：前者改为连接器内嵌本地 MCP、三工具、loopback/PAT、`mcp config`/CLI 下载、ADR-0013 与连接器测试入口；后者仅最小同步 ADR 链接为 0013（未改契约正文）。`spec/versioning.md` 做了最小同步：将“MCP 表面/二进制版本/发布包”改为“连接器内嵌本地 MCP/连接器版本”（不改变版本策略）。

#### 3. 重写与修改的文档

- **`docs/mcp.md` 重写**为《本地 MCP 使用指南（连接器内嵌）》：能力与边界（无 stdio/独立进程/共享 HTTP/远端、无下载工具/治理 MCP）、前置条件（连接器运行、loopback、PAT、CA）、`mcp config [--json]` 字段/示例/敏感提示、客户端配置与 CA 信任（`ca_file`、`NODE_EXTRA_CA_CERTS` 或系统信任、多实例/容器/Windows）、`curl` 验证与 HTTP 错误表、三工具参数/示例/错误、CLI `download` 闭环（目标规则/`--force`/原子写/容器任务目录/`--json` 六字段/退出码/排障表）、安全边界、已知限制与相关文档。
- **入口与范围**：`README.md`（≤120 行，实际 87）与 `AGENTS.md`（≤180，实际 100）删除旧 MCP 概念/命令/导航，改为连接器内嵌本地 MCP、`mcp config`、`download`、新测试命令与范围边界；`docs/README.md` 更新 ADR/指南/连接器/测试入口。
- **`docs/current.md`**：当前范围改为连接器内嵌本地 MCP（三工具、loopback、PAT）与宿主机 CLI 下载；明确不提供下载工具/数据治理 MCP/检索 CLI/独立进程/stdio/共享 HTTP/远端 MCP/远端下载；`stage` 业务规则不变（连接器单端口同时承载接入、本地 MCP 与取数；下载与 Web/API 共用 ticket 流程）。
- **`docs/deployment.md`**：移除 `package-mcp`/`tests/mcp`/`e2e-mcp`/MCP 独立打包与共享 HTTP/stdio 命令；补充本地 MCP、`mcp config`、`download`、容器任务临时目录与验收命令；`§8.4`/`§14` 命令与现有脚本一致；§12 增加 MCP/download 排障；§13 范围与未完成项更新（远端能力列为范围外、不列为待办）。
- **`docs/connector.md`**：职责/边界加入内嵌 `/mcp`、CLI 下载与 `mcp config`；存储移除 `locks/`、补 `.ingest-tmp`/`.download-tmp`；`§4.1` 改为 serve 进程内锁；新增 `§4.6` 本地 MCP 协议要点；`§6.2` 改为 `dist/cli.js` 含内部 `download`、移除 `--direct`；`§6.3/§6.4` 命令表、`--json` 白名单（`status|info|download|mcp config`）、各形态、`ingest`（复制/改写/清理/权限）、`download`/`mcp config` 语义全部重写；`§8` 偏差、`§9` 测试覆盖、`§10` 遗留同步。
- **`docs/connector-container.md`**：数据布局加 `.ingest-tmp`/`.download-tmp`；host 网络下 `/mcp` 与本地访问；`connector.sh` 命令表加 `download`/`mcp config`；`ingest` 改为任务目录复制+路径改写（无宿主挂载/`--direct`/跨进程锁，serve 进程内锁，清理/陈旧清理/root UID 权限）；新增 `download` 任务目录/宿主校验复制、`mcp config` 离线字段；限制同步。
- **`docs/connector-setup.md`**：PAT 同时用于 ingest、`/mcp`、`download`；`mcp config` 命令与提醒、容器 `ingest` 复制语义、Windows 入口支持 `download`/`mcp config`、测试覆盖更新。
- **`docs/windows-connector-acceptance.md`**：新增人工验收项：无旧 MCP/skills 残留；本地 `/mcp`（loopback/非 loopback、PAT 缺失/错误/为空、Origin、方法、三工具、无下载、instructions）；`mcp config`（离线/字段/CA 指纹/PAT 缺失/人读敏感）；`download`（宿主目标、已存在/`--force`/目录/符号链接不写穿、原子性、`--json` 六字段、连接器未运行/PAT 缺失、无敏感输出）；结果模板补对应行；明确 Windows 原生未实机验证。
- **`docs/data-governance.md`**：容器 `local_disk_path` 只读挂载说明改为 `.ingest-tmp` 复制+改写；自检脚本说明同步。同步更新 `.agents/skills/feedstock-data-governance/`（SKILL.md、assets/README、commit-checklist、check_ingest_request.py）中的容器挂载措辞，避免打包 SKILL 继续指导旧行为；`bash scripts/package-skills.sh` 通过（9 文件，53042 字节，sha256 `82f1f296b4b570b5eb561dd38fec1b752939d5659ba7102c9a6c1f81e8c83b90`）。
- **设计文档**：`docs/design/README.md`、`acceptance.md`、`systems/{contract,platform,connector,README}.md`、`windows-connector-tray.md`；`docs/backlog.md` 仅更新当前已提供能力描述（保留尚未提供的数据治理 MCP/检索 CLI 候选；不把远端 MCP/远端文件系统/远端下载列为待办）。
- **连接器说明**：`src/connector/README.md`（包内/全局 CLI、`download`/`mcp config`、容器任务目录、本地 MCP、测试覆盖）；`tests/connector/README.md`（删除 `ingest-lock.test.ts` 行，新增 `mcp-*.test.ts` 行，更新容器 `ingest`/`download`/`mcp config` 覆盖说明）。

#### 4. 与 T01/T02/T03 输出核对

- `/mcp` 契约/错误码/认证/loopback/Origin/405/406/413/415、三工具与 `serverInfo.name=feedstock_mcp`/版本/instructions：按 E01 Comments 与 `spec/mcp/`、`src/connector/src/mcp-contract.ts`、`scripts/connector-control.sh` 当前帮助核对；文档未恢复已移除的 `mcp.origin_forbidden`/`mcp.connector_*`/`mcp.download_*` 为 MCP 契约错误码（`mcp.download_*` 仅作为 CLI 内部错误码在 `docs/mcp.md` 下载排障表出现）。
- `download`：`--project-id/--file-id/--out/--force/--json`、退出码 0/1/2、六字段（无 `saved_path`）、目标规则、容器 `.download-tmp/<任务>/payload` 宿主校验/原子复制/清理、`start`/`setup` 陈旧清理：按 E03 Comments 与 `scripts/connector-control.sh`/`src/connector/src/download.ts` 核对。
- `mcp config`：字段与示例、端口优先级、`ca_file`/`ca_fingerprint`、容器 `/data` 映射、PAT 缺失退出 2、离线不调用 Docker、人读敏感提示：按 E03 Comments 与 `scripts/connector-control.sh` 实现核对。
- 容器 `ingest`：`.ingest-tmp/task.XXXXXXXX`、`0700`/`0600`、根目录 UID `chown`、相对路径/`/data`、唯一文件名、清理/1 小时陈旧清理、无宿主挂载/`--direct`：按 E02 Comments 与当前 `connector-control.sh` 帮助核对。
- 独立包/Windows 行为、`--json` 白名单、`status --json` 8 字段、`online` 三态等保持原文档所述。

#### 5. 残留扫描与例外

- 扫描覆盖 `feedstock-mcp`、`package-mcp`、`e2e-mcp`、`tests/mcp`、`src/mcp`、`feedstock_download_file`、`--direct`、`acquireProjectLock`、`storage/locks`、`远端 MCP`、`remote MCP`、`独立 MCP`、`共享 HTTP`、`stdio`、`四工具`、`直连下载`、`宿主路径挂载`、`只读挂载`、`MCP 表面`、`二进制版本`。
- 保留项均为**当前边界/负向断言**，不是旧实现描述：`AGENTS.md`/`README.md`/`docs/current.md`/`docs/deployment.md`/`docs/design/acceptance.md`/`docs/connector*.md`/`docs/mcp.md` 的“不提供独立 MCP 进程/stdio/远端/共享 HTTP/多用户”；`tests/connector/test-*.sh` 与 `src/connector/test/cli.test.ts` 的 `--direct`/`storage/locks` 负向断言；`src/connector/test/mcp-*.test.ts` 的 `feedstock-mcp` realm 与 `feedstock_download_file` 未知工具负向断言；旧 ADR-0010 历史内容（已标注被取代）；`docker/`/`install-center.sh` 的 CA 材料只读挂载（非 MCP 宿主源文件）。
- **T05 范围（未改，待 T05 更新）**：`docs/acceptance-record.md`、`tests/deploy/README.md`、`tests/deploy/run_deploy_verification.py`、`tests/deploy/run_offline_package_verification.py` 仍含旧 `--direct`/宿主只读挂载/`locks`/独立 MCP 验收描述与断言；`scripts/e2e-installers.sh`/`e2e-offline-packages.sh`/`e2e.sh` 的门禁需由 T05 更新为本地 `/mcp`、`mcp config`、`download`、`.ingest-tmp`/`.download-tmp` 与无 `storage/locks` 断言。
- `spec/mcp/README.md` 中“不提供独立 MCP 进程、独立端口、stdio 或共享 HTTP 部署”为契约边界（保留）；`spec/versioning.md` 已最小同步。

#### 6. 验证（worktree `tmp/worktrees/e04-retire-docs`）

- `bash scripts/check-docs.sh` → OK（79 Markdown / 780 相对链接；README 87/120、AGENTS 100/180）。
- `bash scripts/package-skills.sh` → OK（9 文件，53042 字节，sha256 `82f1f296...8c83b90`）。
- `cd src/connector && npm test` → **239 tests / 239 pass**；`npm run typecheck` → pass。（并行运行 shell 测试时曾出现 1 例偶发失败；单独复跑 239/239 通过。）
- shell 测试：`test-global-cli.sh` 757/757；`test-control-entry.sh` 745/745；`test-container-install.sh` 497/497；`test-standalone-install.sh` 318/318；`test-windows-files.sh` 107/107；`test-skill-package.sh` 通过。
- Go：`go build ./...` 通过；`go test -run '^$' ./...` 编译通过（未跑需临时 DB 的完整中心测试）；`go mod tidy` 在删除 `src/mcp`/`src/cmd/feedstock-mcp` 后无 diff（`go.mod`/`go.sum` 无 MCP 专属外部依赖）。
- `git -c core.whitespace=cr-at-eol diff --check` → 通过。
- 合并 `integration/connector-embedded-mcp`：`Already up to date`（无新提交）；复跑 `bash scripts/check-docs.sh` OK、`cd src/connector && npm test` 239/239 通过。

#### 7. 给 T05 的测试/验收要点

- 旧 `tests/mcp/run.sh`、`scripts/e2e-mcp.sh`、`scripts/package-mcp.sh` 已删除；不要再引用。连接器本地 MCP/下载单测在 `src/connector/test/mcp-*.test.ts`、`download.test.ts`（`cd src/connector && npm test`）。
- 需更新 `tests/deploy/**` 与 `scripts/e2e-installers.sh`/`e2e-offline-packages.sh`/`e2e.sh`：旧 `--direct`/宿主只读挂载/跨进程锁/`locks/` 断言全部改为：容器 `ingest` 复制宿主文件到 `<data>/.ingest-tmp/<任务>/` 并改写请求、无宿主源文件挂载、无 `--direct`、无 `storage/locks`、清理/陈旧清理；`download` 经 `.download-tmp/<任务>/payload` + 宿主校验/原子复制/清理；`mcp config` 离线字段与敏感提示；独立包/容器/Windows 静态的 `download`/`mcp config`。
- 实栈断言：`/mcp` 同端口、仅 loopback（本机 LAN IP 访问 403）、带 Origin 403、GET/DELETE/OPTIONS 405 + `Allow: POST`、无/错 PAT（含 initialize/tools/list）401 + `WWW-Authenticate: Bearer realm="feedstock-mcp"`、PAT 文件缺失/空 503、PAT 轮换即时生效；`initialize`/`tools/list` 与 `spec/mcp` 深度一致（三工具、固定顺序、无下载工具、instructions 含 CLI download）；三工具真实中心调用与 `request_id` 规则（不要断言传输 ID 为 UUID v4）；`download` 真实取数/覆盖/目录/原子性/六字段/无 PAT、凭据、ticket 输出与日志。
- `mcp config` 输出含 PAT 按设计，不得把整段输出判为泄漏；`download`/MCP 日志与输出禁止 PAT、ticket、`q`、`purpose`、原文、`connector_url`。
- `docs/acceptance-record.md` 需按最终门禁刷新，移除独立 MCP/`--direct`/宿主挂载/跨进程锁旧结论；Windows 实机、系统信任 root、L5 等未完成项如实标注；不要把“远端 MCP/远端文件系统/远端下载”列为未完成（设计不包含）。
- `scripts/package-connector.sh`/`scripts/package-connector-container.sh` 需在当前 HEAD 重建后做真实容器/独立包端到端；`verify-package` 尚未单独调用 `download`/`mcp config`（已在文档注明由连接器测试与部署实栈覆盖）。

#### 8. 未覆盖项

- Windows 原生实机未验证（仅静态检查 + 人工验收清单）；系统信任安装成功路径需 root/免密 sudo 环境；真实容器/独立包实栈与全量 `e2e.sh --with-gates` 由 T05 执行。
- 未重跑 `scripts/contract-check.sh`（不覆盖 `spec/mcp`，依赖 SDK/Go 环境；本次未改 OpenAPI/生成物）。
- 本地 MCP/下载的真实中心/连接器链路、跨设备取数与 NAT 等未由本任务验证。
