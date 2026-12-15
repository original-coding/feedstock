# T03 连接器（TypeScript/Node）

> Status: done
> Blocked by: 无
> Branch: `t03-connector`（worktree `.worktrees/03-connector`，从 `integration/mvp-v1` 创建）
> 写入范围：`src/connector/`、`tests/connector/`（可放 `src/connector/test/` 并由 `tests/connector/README.md` 指向）、`docs/connector.md`、`scripts/` 下仅连接器打包脚本（如 `scripts/package-connector.sh`，若 T09 已占用同名脚本则放 `src/connector/scripts/` 并在 Comments 说明）。

## 背景与指针

- 先读：`notes/implementation.md` 第 0、3.4、4 节；`spec/openapi/connector-v1.yaml`、`spec/schemas/{ingest-request,ingest-result,ticket-redemption-request,ticket-redemption,problem,heartbeat}.json`、`spec/canonicalization.md`、`spec/errors.md`、`spec/auth.md`、`spec/fixtures/snapshot-hash-v1.json`、`docs/adr/0004`、`docs/adr/0005`、`docs/design/systems/connector.md`。
- 零运行时 npm 依赖；仅 Node 内置模块。开发依赖：`typescript`、`@types/node`、`tsx`。

## 交付物

1. `src/connector/` 完整实现，按 `notes/implementation.md` 第 4 节：
   - 配置加载与校验（JSON，`--config`）；HTTPS 服务单端口；`POST /v1/projects/ingest`（本机来源校验、PAT+连接器凭据、密级继承/变更、hash 校验、blob 原子写入、规范化快照与 JCS hash、项目串行/冲突、中心提交与重试语义、清单/当前指针/pending 恢复、原子切换）；`POST /v1/files/content`（ticket 核销、本地 blob 校验、流式返回、CORS、无 Range/ZIP）；错误 problem+json + `X-Request-Id`。
   - 心跳：启动即报、每 15 秒（可配置）上报 `fetch_url`/版本/磁盘容量占用到中心 `/api/v1/connector/heartbeat`；失败重试；不影响取数。
   - 本机接入 CLI：`ingest --config --request <path|->`，PAT 从 `FEEDSTOCK_PAT`（或 `--pat`），只封装本机接入；`--help`/`--version`；无 fetch/status/远端管理命令。
   - 日志 JSON lines，无凭据/ticket/原文。
   - 打包脚本：`npm run package`（产物在 `src/connector/dist-package/`，不提交）把 `dist/`、当前 Node 运行时、wrapper、示例配置、README 打包；Linux 验证，Windows/macOS 说明未验证。
2. 测试（`cd src/connector && npm test` 可跑全部）：
   - 固定向量：读取 `spec/fixtures/snapshot-hash-v1.json` 两个向量（与运行时同一套规范化实现），校验 tags/files 排序、请求时间/ID/文件顺序不影响 hash。
   - 本机来源：回环允许；非回环拒绝（即使伪造 `X-Forwarded-For`/`Forwarded`）；可注入 peer 地址或通过监听非回环地址实测。
   - 接入正向：创建/更新/unchanged；密级继承（省略沿用旧、新文件默认 L2）；移除文件隐藏、重新出现恢复同一文件；中心提交失败时当前快照不变、可重试；中心成功但本地切换前“崩溃”后的恢复（模拟 pending 状态重启）；原子写无半成品；并发同项目冲突、不同项目并行。
   - 接入负向：空列表、L3/L4、密级变更、高于项目最高密级、hash 不匹配、文件缺失、缺 PAT/凭据、错误凭据、路径/标签/重复 path 校验、中心 409/422/503 透传。
   - 取数：ticket 核销成功并流式返回完整字节；中心拒绝时映射错误且不返回数据；ticket 过期/已用/绑定不符由中心返回时透传；本地 blob 缺失或篡改时失败；并发核销（由模拟中心保证一次成功）；无 Range/ZIP；不向中心回传下载结果（可用 fake center 断言请求路径/体）。
   - 心跳：字段与周期（测试可缩短）、失败重试不崩溃。
   - CLI：端到端调用本机接入；确认只提供 ingest 命令；错误退出码。
   - 敏感信息：日志/错误不出现 PAT、连接器凭据、ticket 明文与文件内容。
   - 用本地 fake center（HTTPS 自签，证书可临时用 openssl 生成到 `tmp/`）与临时存储目录；测试不依赖真实中心。
3. `docs/connector.md`：职责、配置项、存储布局与原子性/恢复语义、端口与 CORS、错误码映射、CLI 用法、打包/安装（Linux 验证；Windows/macOS 未验证）、运行/测试命令、与中心的边界（不回传下载结果、不裁决全局授权）。
4. `tests/connector/README.md` 说明测试所在位置与运行命令（若测试放 `src/connector/test/`）。
5. Comments 记录：测试命令与结果、打包验证结果、契约/实现偏差、遗留风险。

## 验收

- `cd src/connector && npm test` 全绿；`npm run build` 成功；打包脚本产出 tar.gz 并解压后能启动/执行一次 `--help` 与接入（可用 fake center 或本地 TLS 验证）。
- 与 `spec/fixtures/snapshot-hash-v1.json` 一致。
- 不修改中心/Web/embedding/spec 文件；发现中心接口缺口在 Comments 说明并通知 lead。

## 完成后

- 更新 ticket `Status: done`。

## Comments

### 实现（2026-12-15）

- 分支：`t03-connector`（worktree `.worktrees/03-connector`，基于 `integration/mvp-v1`）
- 实现提交：`acfa54addc8182bc4d67395782019c479999fbf3`（`feat(connector): 实现连接器 HTTPS 单端口服务、本机接入 CLI 与打包`）；本 ticket 状态/Comments 更新在其后单独提交（`docs(ticket): 更新 T03 ...`）。
- 交付：`src/connector/`（TypeScript/Node，零运行时 npm 依赖；devDependencies 仅 `typescript`、`@types/node`、`tsx`）、`src/connector/test/`、`src/connector/scripts/{package.mjs,verify-package.ts}`、`tests/connector/README.md`、`docs/connector.md`、`src/connector/README.md`、`src/connector/config.example.json`、`package-lock.json`。
- 未改动 `spec/`、中心/Web/embedding 源码与其他 ticket；打包脚本放在 `src/connector/scripts/`，未占用 T09 的 `scripts/package-connector.sh`。

### 测试与构建结果

- `cd src/connector && npm test`：**97 tests / 97 pass / 0 fail**（约 7.0s；`pretest` 先执行 `npm run build`）。`npm run build`、`npm run typecheck` 均成功。
- 覆盖 ticket 清单：固定向量（`spec/fixtures/snapshot-hash-v1.json` 两向量 + tags/files 乱序、请求 ID/顺序/格式不影响 hash）；本机来源（回环允许、真实非回环 IP 拒绝且伪造 `X-Forwarded-For`/`Forwarded`/`X-Real-IP` 无效、回环忽略转发头）；接入正向（创建/更新/幂等；密级继承与新文件默认 L2；L1 项目拒绝更高密级；移除隐藏、重新出现恢复同一 `file_id` 且历史密级继承；中心失败当前快照不变可重试；中心成功但切 `current` 前“崩溃”重启恢复且不重复提交；并发读者验证原子切换；同项目 409 立即冲突/不同项目并行/失败释放锁）；接入负向（结构/版本/空列表/L3/L4/字段/路径/标签/重复 path/hash 不匹配/文件缺失/凭据组合/密级变更/高于最高密级/中心 409·422·401·403·503 透传/畸形成功响应与快照 hash 不一致 fail closed）；取数（核销成功流式完整字节与全部响应头/CORS；invalid/expired/used/凭据/503 透传且不返回数据；blob 缺失或篡改 503；并发核销仅一次成功；核销响应不匹配/畸形 503；Range 忽略与无 ZIP/多文件；合法/非法来源 CORS；更新后仅返回当前版本；fake center 断言无下载回执、ticket 不在 URL）；心跳（启动即报、字段、可配置周期、失败日志与重试、期间接入/取数可用、中心宕机恢复）；CLI（仅 ingest/help/version、文件/stdin/`--pat`/`FEEDSTOCK_PAT`、退出码 0/1/2、错误不泄密）；敏感信息（日志/problem/响应头不含 PAT、连接器凭据、ticket、请求体、文件内容、本地路径；请求 ID 注入无效）。非回环用例仅在主机无非回环 IPv4 时跳过（本机未跳过）。
- 测试不依赖真实中心：证书由 `openssl` 临时生成在 `src/connector/tmp/`；fake HTTPS center 实现 heartbeat/ingest/redeem 三端点；临时存储/证书均在 `tmp/` 下并在用例结束清理。

### 打包验证

- `npm run package` 成功：产出 `src/connector/dist-package/feedstock-connector-0.1.0-linux-x64.tar.gz`（43,926,653 字节；sha256 `528b03e19549842da9cd94738a1095b7c6481b1fbae51621f9e00fd175e96e8d`；含构建时间戳，重打包 hash 会变化）。
- 包内容：`dist/`、`runtime/bin/node`（当前 Node v22.22.2 真实二进制）、`bin/feedstock-connector`（wrapper：`serve` → `dist/server.js`，其余 → `dist/cli.js`）、`config.example.json`、`README.md`、`docs/connector.md`、`BUILD-INFO.json`。
- 解压后自动端到端验证（`scripts/verify-package.ts`，使用包内 Node 运行时与 wrapper）：`--help`/`--version`/`ingest --help`；`serve` 启动并心跳成功；CLI ingest created + 重复 unchanged；ticket 核销 + HTTPS 取数（字节、hash、CORS）；SIGTERM 优雅退出与 JSON 日志脱敏检查；全部 PASS。Linux 已验证；Windows/macOS 未验证（文档已写明）。

### 与 notes / 契约的偏差与实现说明（详见 `docs/connector.md` §8）

1. `project_id` 不落本地：`snapshot-manifest.json` 无该字段，`current`/`pending` 按 notes 只存 `snapshot_hash`；取数按核销返回的 `project_name + path + content_hash` 定位当前清单，`project_id` 不参与本地匹配。
2. 中心 problem 透传时保留 `status`/`code`/`title`/`detail`/`errors`，`type` 按 code 重新生成，`request_id`/`instance` 始终用连接器自己的请求 ID（并转发给中心）。非 problem 的 5xx/未识别状态回退为 `503 service.unavailable`；合法 problem 的 500 按原样透传 500。
3. `Content-Disposition` 的 `filename*` 使用路径末段文件名（RFC 5987），不携带目录部分。
4. 无 Range：带 `Range` 的请求被忽略并返回 `200` 完整文件（无 `206`/`Content-Range`，`Accept-Ranges: none`）；无 ZIP/多文件端点，重复 `file_id` → `422`。
5. 本地错误码按 notes 第 4 节：字段/路径/标签/重复 path → `validation.failed`；结构/缺 `schema_version` → `ingest.invalid_snapshot`；本地源文件缺失/不可读 → `validation.failed`；L3/L4/未知/高于最高密级 → `ingest.unsupported_classification`；本地 hash 不符 → `ingest.hash_mismatch`。中心仍独立校验。
6. 密级历史与项目最高密级由本地**已确认清单**推导（含已移出快照的路径）；`pending` 顺序为：写 `prepared` → 提交中心 → 成功后写 `submitted` → 写清单 → 切 `current` → 删 `pending`；启动恢复：`prepared` 丢弃、`submitted` 切 `current`（清单缺失则丢弃）、清理 `tmp/`；进程内每次接入前也会先 reconcile 该项目 pending。
7. ticket 在本地 blob 校验前已由中心核销；本地缺失/篡改返回 `503`，调用方需重新签发 ticket（不回传失败，符合 ADR-0005）。
8. 项目锁为进程内按 `projectKey` 的立即失败锁（409 + `Retry-After: 1`）；单 `storage_dir` 假设单进程独占，不支持多进程共享。
9. `allowed_origins` 规范化为 `URL.origin`；未知 `Origin` 不服务端拒绝、仅不返回 CORS 头；取数错误响应（含 404/方法错误）对允许来源带 CORS 头。
10. 额外响应头：`Cache-Control: no-store`、`X-Content-Type-Options: nosniff`、`Accept-Ranges: none`、`Retry-After`（本地冲突）等。
11. 心跳成功不逐条记日志，失败记 `warn`（状态码/错误码，无响应体）；`X-Request-Id` 每次心跳重新生成；磁盘统计来自 `storage_dir` 的 `statfs`（失败回退 `0/0`）。
12. `serve` 只是打包 wrapper 的入口（`serve --config`）与 `dist/server.js`；`dist/cli.js` 命令集严格只有 `ingest`/`--help`/`--version`。CLI 退出码：0 成功；1 请求/API/网络错误（stderr problem+json 或错误说明）；2 用法/配置错误。

### 与并行任务/中心的边界

- 未修改 `spec/`、中心、Web、embedding；未发现需要 T01/T05/T06 修改接口的缺口。已读取 `09-platform` 的 E2E 脚本核对对连接器的契约期望（配置项、本地错误码、下载响应头/CORS、CLI 退出与输出、打包产物布局、fresh-storage 冒烟 unchanged、日志脱敏），与实现一致；未在该分支运行真实中心 E2E（待 T09 合入后执行）。
- T09 的 `scripts/package-connector.sh` 会调用本 ticket 的 `npm run package` 并收集 `src/connector/dist-package/*.tar.gz`；产物名称/目录与 wrapper 布局已按该脚本的查找逻辑对齐。

### 遗留风险

- Windows/macOS 未验证；服务化、安装/升级、反向代理/NAT 后的 `public_fetch_url` 未验证。
- 本地锁与 `pending`/`tmp` 恢复假设单进程独占存储目录；多实例共享 `storage_dir` 不受支持。
- 不自动清理历史 blob/manifest；大文件取数读两遍 blob（校验 + 流式发送），未做超大文件压测。
- `current` 切换失败（I/O）时返回 500 并保留 `pending(submitted)` + 清单，由重启/下次接入恢复（测试用故障注入覆盖）；正常路径不会触发。
- 真实中心（T09 全量 E2E/冒烟、跨设备、浏览器 CORS/TLS）待合入后验证；若中心 problem/结果字段偏离 `spec/schemas`，连接器按 §5 映射或返回 503。
