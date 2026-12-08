# ADR-0001：用户鉴权与资源密级模型

- 状态：已接受（MVP）
- 日期：2026-12-08
- 范围：账户、用户组、资源密级、发现性、授权、审批、访问判定、token、审计。
- 非范围：SSO/MFA、OAuth/OIDC、字段/行级脱敏、多租户、break-glass、双人审批、审计防篡改。

## 背景

feedstock 是内部数据治理与流通工具。用户需要先发现数据，再在受控条件下获取原始数据；目录侧可以展示描述符，原始数据留在 Source。roadmap 初稿把“密级”和“用户组”混在一起，L2/L3/L4 的默认授权与显式授权存在歧义。

本 ADR 用标准权限体系（用户、用户组、角色属性、资源授权）承载业务，把密级作为内置的访问策略维度：密级与权限是 OR 关系，不是 AND。

## 决策

### 1. 核心原则

```text
允许 = 资源所有者
     OR clearance >= resource.classification
     OR 存在有效权限（L2 组内默认、显式 grant）
```

资源所有者访问自己的资源不属于“授权给他人”，不受自身 clearance 低于资源密级的限制，也不走审批。

### 2. 主体与角色

- 用户：账号密码登录；`clearance` 是 L1–L4 的系统角色属性，不是普通用户组。
- 用户组：普通组织组；用户可加入多个组；组有 `group_owner`。
- 资源所有者：创建资源的接入人，记录为 `owner_user_id`。
- `group_owner`：管理组员；默认拥有本组资源的 `manage_grants`；不自动获得 L3/L4 原文。
- 系统管理员：管理系统用户、组、连接器与策略配置；不默认读取 L3/L4 原文；不能给自己授权。
- `grant_approver`：审批授权人 clearance 低于资源密级的授权申请；自身 clearance 必须 ≥ 资源密级。

### 3. 资源模型

- `classification`：L1–L4；未打标视为私有，仅所有者可见。
- `discoverability`：`public` / `restricted` / `hidden`。
  - 默认：L1–L3 `public`，L4 `restricted`，未打标 `hidden`。
  - `public`：所有登录用户可看到描述符和搜索结果。
  - `restricted`：仅所有者、clearance 足够、或有 `view` 授权的人可见。
  - `hidden`：仅所有者和管理员可见。
- 密级只保护原始数据，只控制 `fetch_raw`；不保护描述符字段。MVP 不对描述符做脱敏。L4 所有者可将资源改为 `public`，改后描述符全字段显示。

### 4. 访问规则

| 资源 | 默认访问路径 | 显式授权 |
| --- | --- | --- |
| L1 | 所有启用用户 | 不需要 |
| L2 | `owner_group` 成员默认 `fetch_raw` | 可授权给个人或组 |
| L3 | `clearance >= L3` | 可授权给个人或组 |
| L4 | `clearance >= L4` | 只能授权给个人 |

补充：

- L2 的组内默认权限是 L2 的生效方式；组员即使 clearance 为 L1，也可 `fetch_raw` L2 原文。
- 组内默认权限只对 L2 生效；L3/L4 不走组默认，必须靠 clearance 或显式 grant。
- 用户加入多个组时，权限取并集。
- L3/L4 用户可跨团队直通对应密级；团队边界只约束 L2 的普通组员。

### 5. 动作

- `view`：看到描述符和搜索结果。
- `fetch_raw`：获取原文/片段；自动包含 `view`。
- `manage_grants`：新增/撤销该资源的授权。

### 6. 授权与审批

- L2/L3 的 grantee 可以是个人或组；L4 只能是个人。
- 授权人必须拥有该资源的 `manage_grants`。
- 授权人 `clearance >= resource.classification`：直接生效，审计兜底。
- 授权人 `clearance < resource.classification`：生成 `pending`，由 `grant_approver` 审批；审批人 clearance ≥ 资源密级，且不能是申请人或受益人。
- 非所有者不能给自己授权；所有者已有天然访问权。
- 有效期：L2/L3 默认 90 天，L4 默认 30 天；到期自动失效。
- 资源密级上调：已有 active grant 变为 `pending`，由新密级审批人复核后继续或撤销。
- 组 owner 可跨组授权；所有授权动作记录 `granted_by`、`approved_by`、`reason`、`expires_at`。

### 7. Token 与审计

- 网页：密码登录 + 会话。
- MCP/CLI：access token，默认 30 天，可修改期限、可撤销；MVP 不做细粒度 scope，权限等同用户。
- 审计事件：登录、检索/查看、取原文、授权申请、审批、撤销、拒绝。
- 审计记录不包含原始数据、凭据或未脱敏个人信息。

### 8. 数据模型（MVP）

| 表 | 关键字段 | 说明 |
| --- | --- | --- |
| `users` | `id`, `username`, `password_hash`, `status`, `clearance_level` | `clearance_level` 取值 1–4 |
| `groups` | `id`, `name`, `group_owner_user_id` | 普通组织组 |
| `group_members` | `group_id`, `user_id` | 多对多；权限取并集 |
| `resources` | `id`, `owner_user_id`, `owner_group_id`, `classification`, `discoverability`, `status` | `classification` 可为空，表示未打标/私有 |
| `resource_grants` | `id`, `resource_id`, `grantee_type`, `grantee_id`, `actions`, `status`, `granted_by`, `approved_by`, `reason`, `expires_at`, `created_at`, `revoked_at` | `status` 为 `pending` / `active` / `revoked` / `expired` |
| `audit_logs` | `id`, `actor_user_id`, `action`, `resource_id`, `decision`, `reason`, `request_id`, `created_at` | 不记录原文 |

MVP 可以用 `clearance_level` 字段加固定权限名实现，不必先引入通用 RBAC 引擎；对外保留 `resource:view`、`resource:fetch_raw`、`resource:manage_grants`、`resource:approve_grant` 等权限名，后续可替换为策略引擎。

### 9. 已明确接受的后果

- L1 clearance 的组员也能取 L2 原文，因为 L2 走组权限。
- L3/L4 的显式 grant 可以绕过 clearance；只有授权人本身低于资源密级时才需要审批。
- L4 所有者可以把 L4 授权给 L1 个人，不需要第二人审批，系统审计兜底。
- L4 可以被设为 `public`，描述符全字段可见；MVP 不做描述符脱敏。
- L3/L4 用户可跨团队直通对应密级，团队边界只约束 L2 普通组员。

## 备选方案

- **密级与权限取 AND**：用户必须同时满足 clearance 和组/授权条件。被拒绝，因为 L2 的组内公开和跨组授权会变得不可用。
- **只用 clearance**：L3/L4 用户可读所有对应密级数据。被拒绝，因为无法表达组内公开和向下授权。
- **只用 ACL**：每个资源都手写授权。被拒绝，因为 L1/L2 的默认路径无法维护，且会产生大量重复授权。

## 未决事项

- 内置 admin 的恢复方式与离线恢复凭据。
- 密码策略细节、会话时长、登录限流阈值。
- 访问申请的界面与通知方式。
- 审计日志保留期与查询权限。
- 字段/行级脱敏、描述符脱敏、多租户、SSO/MFA、OAuth/OIDC、break-glass、双人审批。
- 数据所有者离职、转组、资源交接与删除/匿名化。

## 验收

业务功能与逐项验收标准见 `docs/roadmap.md` 的“用户鉴权体系（MVP）”。契约测试至少覆盖：

- L1–L4 访问矩阵。
- L2 组内默认权限与多组并集。
- 授权人高于/低于资源密级的两条审批路径。
- L4 只能授权给个人。
- 密级上调后授权变 `pending`。
- token 撤销后立即失败。
- 越权访问被拒绝并留下审计记录。
