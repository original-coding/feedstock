# 审计动作命名表（v1 初始）

> 状态：草案，待评审 · 2026-12-15
> 审计事件结构：[schemas/audit-event.json](schemas/audit-event.json)

## 1. 约定

- 动作名使用小写英文和下划线，格式为 `domain.verb`。
- `resource.type` 使用 [audit-event.json](schemas/audit-event.json) 中定义的类型。
- 下表的 `decision` 是典型值；实际事件可以是 `allow`、`deny`、`pending`、`recorded` 或 `expired`。
- 未列出的动作不得在没有更新本表的前提下加入 v1。新增动作需要同批更新本表、事件 schema、示例和契约测试。
- 审计事件仍然不得包含原文、凭据、ticket 明文或未脱敏个人信息。
- 审计查询响应按当前用户/组记录补充 `actor.username`（仅 `user` actor）与 `resource.group_name`（仅 `group` 资源）；二者是可选查询期字段，不写入事件存储、不保存名称快照；只对查询方可见的事件补充。

## 2. 动作表

| 动作 | 触发 | 典型 resource.type | 典型 decision |
| --- | --- | --- | --- |
| `auth.login` | 登录成功或失败 | `session` | allow / deny |
| `auth.logout` | 退出登录 | `session` | recorded |
| `auth.password_change` | 用户修改自己的密码 | `user` | allow / deny |
| `user.create` | 管理员创建用户 | `user` | recorded |
| `user.update` | 管理员修改用户显示名等资料 | `user` | recorded |
| `user.disable` | 管理员停用用户 | `user` | recorded |
| `user.enable` | 管理员启用用户 | `user` | recorded |
| `user.password_reset` | 管理员重置用户密码 | `user` | recorded |
| `group.create` | 管理员创建用户组 | `group` | recorded |
| `group.update` | 管理员修改用户组名称或 owner | `group` | recorded |
| `group.member_add` | 管理员或组 owner 添加成员 | `group` | recorded |
| `group.member_remove` | 管理员或组 owner 移除成员 | `group` | recorded |
| `pat.create` | 用户创建 PAT | `pat` | recorded |
| `pat.revoke` | 用户撤销 PAT | `pat` | recorded |
| `connector.create` | 用户创建连接器 | `connector` | recorded |
| `connector.credential_reset` | 所有者或管理员重置连接器凭据 | `connector` | recorded |
| `connector.credential_revoke` | 所有者或管理员撤销连接器凭据 | `connector` | recorded |
| `ingest.submit` | 连接器提交项目快照 | `project` | allow / deny |
| `search.execute` | 用户执行检索 | `catalog` | allow / deny |
| `project.view` | 用户查看项目详情 | `project` | allow / deny |
| `file.view` | 用户查看文件描述符 | `file` | allow / deny |
| `project.update` | 所有者/管理员修改项目摘要、标签或 discoverability，或项目管理者修改摘要/标签（成功 allow、失败 deny） | `project` | allow / deny |
| `file.update` | 所有者/管理员修改文件摘要或 discoverability，或管理者修改摘要（成功 allow、失败 deny） | `file` | allow / deny |
| `ticket.issue` | 中心签发取数 ticket | `file` | allow / deny |
| `ticket.redeem` | 连接器向中心核销 ticket | `file` | allow / deny |
| `grant.request` | 用户为自己申请访问 | `grant` | pending |
| `grant.create` | 所有者或管理者主动发起授权 | `grant` | pending |
| `grant.approve` | 所有者批准授权 | `grant` | allow |
| `grant.reject` | 所有者拒绝申请 | `grant` | deny |
| `grant.revoke` | 申请人撤回，或所有者/管理者/管理员撤销 | `grant` | recorded |
| `grant.expire` | 授权或待审批申请到期 | `grant` | expired |

## 3. 暂不在 v1 的动作

- 连接器心跳、在线/离线状态：高频运行状态，不作为逐条审计事件。
- 系统配置更新：当前业务规则没有定义配置项和操作，待规则明确后再加入。
- 审计查询本身：当前规则未要求审计查询产生审计事件。
