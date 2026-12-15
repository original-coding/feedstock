# T03 连接器（TypeScript/Node）

> Status: ready-for-agent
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
