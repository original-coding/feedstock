# MVP 部署、验证与范围边界

> 状态：已接受 · 2026-12-15

只考虑 Docker Compose 单机部署，不引入 Kubernetes、裸机编排或高可用方案。验收测试由本地脚本驱动；自动化只以 Linux 为主，Windows 连接器实机按人工清单验收，macOS 不提供包，不把 GitHub-hosted runner 或 CI 设为硬门槛。Web 以 Chrome 自动化和 Edge 人工验收。账户管理（用户、组、连接器凭据、PAT、初始密码与改密、停用即时生效、管理员保护）纳入验收；单元测试保持聚焦，不追求复杂或全覆盖。MCP 表面、数据治理 SKILL（独立交付，连接器操作只调用全局 CLI）、连接器全局 CLI `feedstock-connector` 与统一实例控制入口（Linux 容器/独立包与 Windows 安装/升级/卸载，连接器包不含技能）、中心 Linux 安装器与部署 CA/连接器证书签发、连接器终端 `setup` 由 [ADR-0013](0013-connector-hosted-local-mcp.md)（取代 [ADR-0010](0010-mcp-surface.md) 的 MCP 表面决策）、[ADR-0011](0011-deployment-ca-and-connector-enrollment.md) 及 [docs/current.md](../current.md) 纳入当前版本；不包含数据检索 CLI、数据治理 MCP、备份与恢复、登录失败锁定、systemd/Windows Service、CRL/OCSP、取数结果回传与 L5 真实业务语料验收。

**后果**

- 无高可用与备份，数据丢失风险由部署方承担并需在运维说明中明示。
- 数据检索 CLI、数据治理 MCP、备份恢复等进入范围前需要重新改规则；MCP 表面与安装部署能力按 ADR-0013/0011 的验收要求执行。
- 自动化验证以 Linux 为主；Windows 连接器支持保留，实机按人工清单验收；macOS 不提供包；CI 不是门禁。
- 账户管理和安全负向用例仍必须通过，不能因“单元测试不复杂”而省略行为验收。
