# T24 审计展示：操作者用户名 + 用户组资源组名

> Status: done（2026-12-16 实现、验证并部署演示）
> Blocked by: 23
> 写入范围：`src/core/model/model.go`、`src/core/audit/audit.go`、`spec/schemas/audit-event.json`、`spec/audit-actions.md`、`spec/openapi/center-v1.yaml`（引用 schema）、SDK 生成物、`web/src/types.ts`、`web/src/pages/AuditPage.tsx`、`web/src/styles.css`、`tests/center/audit_test.go`、`tests/contract/test_audit_actions.py`、`tests/e2e/backend.py`、`tests/web/e2e/06-users-groups-audit.spec.cjs`、`docs/current.md`、`docs/web.md`、本 ticket。

## 需求

审计界面操作者列应显示用户名，不应只有用户 ID；对用户组的操作应显示组名，不应只有组 ID。

## 实现

- **查询期补充字段**（不改变事件存储，不存名称快照；只对查询方可见事件补充）：
  - `actor.username`：仅 `actor.type=user`，按 `users` 当前记录解析；系统/连接器 actor 不返回。
  - `resource.group_name`：仅 `resource.type=group`，按 `groups` 当前记录解析；其他资源不返回。
  - `audit.Writer.Query` 通过 LEFT JOIN 当前 users/groups 记录补充；原有 scope/过滤/排序/分页不变。
- **契约**：`spec/schemas/audit-event.json` 将 `actor.username`、`resource.group_name` 定义为可选字符串；`spec/audit-actions.md` 说明查询期语义；SDK 生成物同步。
- **前端**：审计页操作者列显示用户名（`data-testid=audit-actor-username`）+ 原 ID；资源列在组资源前显示「组名：…」+ 原 ID；页脚字段说明同步。
- **文档**：`docs/current.md` 审计规则、`docs/web.md` `/audit` 行与非管理员解析限制说明同步。

## 验证

- Go：新增 `TestAuditQueryEnrichesActorUsernameAndGroupName`：group.create/group.member_add 的 admin 与组 owner 查询均返回用户名与组名；user.create 的 admin 用户名；非 group 资源无 `group_name`；system actor 无 username；原有审计范围/过滤测试保持通过。
- 契约：`tests/contract/test_audit_actions.py` 新增可选字段测试；`bash scripts/contract-check.sh` 全绿。
- 后端 E2E：8.3 增加断言——所有 user actor 事件带 username、所有 group 资源事件带 group_name、非 user actor 不带 username、非 group 资源不带 group_name。
- Web E2E：admin 的 user.create 行展示 `admin` 用户名；`group.member_add` 行资源列含「组名：WebE2E组-…」且操作者为 admin/charlie 用户名；alice 查看 ticket.issue 时可见 bob 用户名（非管理员无需 `/users/list`）；bob 查看 grant.approve 可见 alice 用户名。
- `bash scripts/e2e.sh --with-gates` 全绿；部署演示并人工核对审计页展示用户名/组名。
