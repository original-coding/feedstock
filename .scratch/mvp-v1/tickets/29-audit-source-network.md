# T29 审计来源网络信息（network.ip / network.port）

> Status: done（2026-12-17 实现、验证并部署演示）；**端口展示已由 T30 修正：来源网络仅保留 IP，不采集/存储/展示端口**
> Blocked by: 28
> 写入范围：`src/core/model/model.go`、`src/core/audit/audit.go`、`src/surfaces/http/server.go`、`src/core/migrations/0001_init.sql`、`spec/schemas/audit-event.json`、`spec/audit-actions.md`、`tests/center/audit_test.go`、`tests/contract/test_audit_actions.py`、`tests/e2e/backend.py`、`src/sdk/*` 生成物、`web/src/types.ts`、`web/src/lib/format.ts`、`web/src/pages/AuditPage.tsx`、`web/src/styles.css`、`web/test/format.test.ts`、`tests/web/e2e/06-users-groups-audit.spec.cjs`、`docs/current.md`、`docs/web.md`、`docs/backlog.md`、本 ticket。

## 需求

审计内容里要有操作请求的来源网络信息。

## 口径

- 记录 HTTP 请求的 **TCP 对端 IP + 端口**：`network: {ip, port?}`（可选顶层字段，事件级非必填）。
- 不读取/不信任 `X-Forwarded-For`、`Forwarded`、`X-Real-IP` 等转发头（避免客户端伪造来源）；生产反代后的可信客户端 IP 策略记入 backlog。
- 后台/系统事件（如 `grant.expire`）无来源网络；不记录 User-Agent、请求体。
- 当前版本全新 schema，无历史兼容：`audit_events` 直接增加 `network_ip`/`network_port`（`0001_init.sql`），不加迁移/回填。

## 实现

- 契约：`spec/schemas/audit-event.json` 增加可选 `network`（`ip` 必填、`port` 可选 1..65535，`additionalProperties:false`）；`spec/audit-actions.md` 说明语义与信任边界；SDK 生成物同步。
- 后端：`model.AuditNetwork` / `AuditEvent.Network`；`audit.WithNetwork` + `NetworkFromContext`，`Writer.normalize` 从请求 context 自动补全并校验；INSERT/SELECT 读写 `network_ip`/`network_port`；HTTP 中间件从 `r.RemoteAddr` 解析 TCP 对端（IPv4/IPv6/IPv4-mapped 归一，解析失败缺省），不读转发头；审计查询返回 `network`。
- 前端：审计表新增「来源网络」列（位于操作者与资源之间），显示 `IP:port`（IPv6 展示 `[ip]:port`），无来源网络显示 `—`；页脚字段说明同步。
- 文档：`docs/current.md`、`docs/web.md`、`docs/backlog.md` 更新。

## 验证

- Go：`TestAuditNetworkSource`（真实 HTTP 请求的 user.create/group.member_add/越权 deny 带 127.0.0.1 + 端口；伪造 XFF/Forwarded/X-Real-IP 时仍记录 TCP 对端；后台 system 事件无 network；查询返回 network；非法 IP/端口拒绝）；既有审计测试通过。
- 契约：网络字段可选性断言；`contract-check` 全绿。
- 后端 E2E：HTTP 审计事件带合法 network；后台 `grant.expire` 不带；不出现转发头伪造 IP。
- Web E2E：审计表 9 列；来源网络列格式 `IP:port` 且非空；组资源列/请求 ID/事件 ID 索引同步。
- 全量 `bash scripts/e2e.sh --with-gates` 全绿（后端 60/60、Web 15/15、docs/Go/契约/embedding/Web 门禁全过）；演示部署后浏览器核对审计页「来源网络」列显示 `172.20.0.1:<port>`（Docker 端口映射下为 bridge 网关，即中心看到的 TCP 对端），控制台无错误。
