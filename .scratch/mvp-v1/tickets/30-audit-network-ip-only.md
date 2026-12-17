# T30 审计来源网络仅保留 IP（移除端口）

> Status: done（2026-12-17）
> Blocked by: 29
> 写入范围：见 task-17 写入范围（后端/契约/SDK/E2E）+ `web/src/types.ts`、`web/src/lib/format.ts`、`web/src/pages/AuditPage.tsx`、`web/test/format.test.ts`、`tests/web/e2e/06-users-groups-audit.spec.cjs`、`docs/current.md`、`docs/web.md`、`docs/backlog.md`、本 ticket。

## 需求

产品反馈：审计来源网络“不需要显示端口”。按最小披露原则，来源网络只保留 TCP 对端 IP：不采集、不存储、不返回、不展示端口。

## 实现

- 契约：`network` 仅 `{ip}`（`additionalProperties:false`，required `["ip"]`；删除 `port`）；`spec/audit-actions.md` 同步。
- 存储/模型：`model.AuditNetwork` 仅 `IP`；`audit_events` 仅 `network_ip`（删除 `network_port`，全新 schema 无迁移）；`audit` 包、HTTP 中间件只解析 IP；仍不信任转发头；后台/系统事件无 network。
- 前端：来源网络列仅展示 IP（IPv6 不加端口/方括号），无来源网络显示 `—`；页脚与文档同步。
- 测试：Go 审计网络用例改为仅 IP；契约测试断言无 port；后端 E2E 8.3 断言 network 仅含 ip；Web E2E 断言来源网络列为纯 IP（不含端口）。

## 验证

- `go build ./...`；`TestAudit*` 通过；`contract-check` 全绿。
- `bash scripts/e2e.sh --with-gates` 全绿；演示部署后审计页来源网络仅显示 IP；冒烟通过。
