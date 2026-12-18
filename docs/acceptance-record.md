# feedstock 当前验收记录

> 验收日期：2026-12-18（Asia/Shanghai）
> 验收基线：`main@71d4e77ea`
> 自动化验收环境：本地 Compose 栈（https://localhost:8443）；本轮已重建验收数据
> 人工验收环境：项目 `tmp/acceptance/feedstock-demo`（https://localhost:8543），与自动化验收栈隔离；仅在明确要求时创建或更新，不随本次自动验收更新
> 人工初步验收：**通过**（2026-12-18，版本 `main@e4b5eea`，Git tag `manual-acceptance-2026-12-18`）；详见第 5 节。
> 验收对象：检索中心、连接器、Embedding、Web、平台与验收脚本
> 验收命令：`bash scripts/e2e.sh --with-gates --no-build`（复用当前提交构建的镜像）
> 结论：**通过**。真实业务语料检索验收（L5）、Windows/macOS 连接器、真实 CA/Edge、跨设备取数和 systemd 服务化仍未完成。

## 1. 本次结果

| 阶段 | 结果 |
| --- | --- |
| 后端 E2E | 60 passed/0 failed |
| 契约测试 | 212 passed |
| 连接器测试 | 97 tests passed |
| Embedding 测试 | 74 passed |
| Web 单元测试 | 74 passed；typecheck 与 build 通过 |
| Web E2E | 15 passed/0 failed/0 skipped/0 flaky |
| 日志敏感扫描 | 0 命中 |
| 连接器打包与冒烟 | Linux 包构建、启动、上线与 CLI 接入通过 |
| 文档检查 | 通过 |

全量门禁还覆盖：Go 测试、契约生成物无漂移与跨语言快照向量、Embedding 测试、Web 类型检查/单测/构建、文档链接与入口预算。

## 2. 当前验收范围

- 账号、登录、强制改密、个人访问令牌、用户组与访问控制。
- 连接器申请、凭据、状态上报、离线判定与取数。
- 项目快照接入、幂等、失败回滚、原子切换、密级与可见性规则。
- 精确过滤、关键词检索、语义检索与混合检索；当前语义仅覆盖中文。
- 访问申请、审批、授权、撤销、过期、批量授权与授权管理权。
- 一次性取数凭证的签发、核销、直连连接器下载与完整性校验。
- Web 管理台、待办、授权、连接器、用户组、个人令牌与审计页面。
- 审计记录、来源网络、日志脱敏与敏感信息扫描。
- Docker Compose 本地栈、独立演示部署和本地验收脚本。

## 3. 当前未完成项

- **L5 真实业务语料检索验收**：尚未使用真实业务语料完成检索质量验收，不宣称领域检索验收通过。
- **连接器跨平台运行**：Windows/macOS 连接器的启动、接入与取数尚未验证。
- **真实环境验证**：Windows 浏览器真实 CA 信任、Edge 人工路径、跨设备取数和 systemd 服务化尚未完成人工验收。
- **当前版本不包含**：MCP、检索 CLI/SKILL、L3/L4 密级、SSO/MFA、字段级脱敏、项目 ZIP、断点续传、HTTP Range、取数回执、备份恢复、登录失败锁定、连接器 IP 白名单、数据删除。

## 4. 复跑方式

```bash
# 全量验收，会重置本地 Compose 数据卷与 tmp/e2e
bash scripts/e2e.sh --with-gates

# 或分项运行
bash scripts/dev-up.sh
bash scripts/e2e-backend.sh
bash tests/web/run.sh
bash scripts/contract-check.sh
```

验收产物位于 `tmp/e2e/`、`tmp/connector-package/`、`.browser-tmp/out/`；其中可能包含一次性凭据与夹具，权限为 0600，不提交、不外传。复跑前先关闭旧的演示连接器，避免占用测试端口。


## 5. 人工初步验收

- 日期：2026-12-18。
- 版本：`main@e4b5eea`（Git tag：`manual-acceptance-2026-12-18`）。
- 环境：人工验收环境 `tmp/acceptance/feedstock-demo`（https://localhost:8543），基于 API 进行。
- 结果：**通过（初步）**。
- 覆盖链路：数据接入、项目/文件检索、所有者取数下载与 SHA-256 校验、取数凭证一次性校验、非所有者 L1/L2 权限边界、L2 申请与所有者批准、授权后取数、撤销授权后旧 ticket 与新 ticket 均被拒绝、连接器本地存储目录与 manifest 检查。
- 范围说明：这是 API 版本核心链路的人工初步验收，不等同于 L5 真实业务语料验收；第 3 节未完成项仍然有效。
