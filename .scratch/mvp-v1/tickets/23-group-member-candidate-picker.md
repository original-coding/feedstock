# T23 组成员添加：可搜索候选用户下拉（按名称/用户名/用户 ID，无匹配回退全部）

> Status: done（2026-12-16 实现、验证并部署演示）
> Blocked by: 22
> 写入范围：`web/src/components/UserCombobox.tsx`、`web/src/lib/userPicker.ts`、`web/src/lib/api.ts`、`web/src/pages/GroupsPage.tsx`、`web/src/styles.css`、`tests/web/e2e/06-users-groups-audit.spec.cjs`、`src/core/groups/groups.go`、`src/surfaces/http/groups_routes.go`、`tests/center/users_groups_test.go`、`spec/openapi/center-v1.yaml`、SDK 生成物、`docs/current.md`、`docs/web.md`、本 ticket。

## 需求

添加用户到某个组时使用输入框：候选用户按输入内容匹配（名称/用户名或用户 ID）；若没有任何匹配，则下拉框展示全部可添加用户，可下滑选择。管理员与组 owner 使用同一交互。

## 实现

- **后端候选 API**：`POST /api/v1/groups/members/candidates?group_id=<uuid>`，仅管理员或该组 owner；返回启用、**非系统管理员**且尚未在组内的用户（username/user_id 升序）；不写审计；非授权 403、非法 group_id 422、组不存在 404。`AddMember` 同步拒绝系统管理员（422 field=user_id）。契约/OpenAPI/SDK 同批更新。
- **前端**：
  - `UserCombobox`：输入框 + 可滚动候选下拉；匹配 `display_name`、`username`、`user_id`（大小写不敏感、trim）；输入无匹配时保留全部候选并提示“未找到匹配…已显示全部可添加用户”；空输入/回显已选用户聚焦时展示全部候选。
  - 支持鼠标点击、方向键上下/Enter/Esc、点击外部关闭；选中后回显 `显示名（@用户名）`，`添加成员` 仅在选中候选后可用。
  - 管理员与组 owner 统一使用候选 API；移出成员/添加成员后重新拉取成员与候选；候选为空显示“所有启用用户已在组内或没有可添加用户”。
- **文档**：`docs/current.md` 3.1 补候选查询权限；`docs/web.md` 更新 `/groups` 交互、API 与限制说明。

## 验证

- `go test ./...` 全绿；`tests/center/users_groups_test.go` 新增 `TestGroupMemberCandidates`（admin/owner、仅启用非成员、排序、无密码字段、403/401/422/404、无审计、移出后可再次成为候选）。
- `bash scripts/contract-check.sh` 全绿（契约测试 210、生成物无漂移、连接器 97）。
- `bash scripts/e2e.sh --with-gates` 全绿：后端 E2E 60/60、Web Playwright（06 覆盖：无匹配回退全部候选且下拉可滚动、按显示名匹配、组 owner 按用户 ID 匹配、非 owner 无添加入口与 API 403）、连接器包、日志扫描 0、Go/契约/embedding/Web 门禁。
- 人工浏览器核对：无匹配时下拉 6 个候选、`scrollHeight 344 > clientHeight 230`、`overflowY=auto`；无控制台错误。
- 说明：首次带门禁 E2E 中连接器测试 `different projects ingest in parallel` 出现一次时序抖动（2212ms，阈值 600ms）；单独重跑 contract-check 与第二次完整 E2E 均全绿。

## 备注

- 候选排除已在组成员、已停用用户与系统管理员；组 owner 若不自动为成员，也会出现在自己的候选列表中（与既有 AddMember 语义一致）。
- 后续修正（2026-12-16）：按反馈将系统管理员（`is_admin=true`）从候选列表排除，并在 `AddMember` 拒绝把系统管理员加入用户组；候选 API 与 E2E 同步断言 admin 不出现。
- 不涉及历史兼容/迁移；新增端点与前端交互均为当前版本能力。
