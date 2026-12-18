Status: ready-for-agent
Type: task
Area: deployment
Blocked by: 11
Write scope: `src/core/connectors/**`, `src/surfaces/http/connectors_routes.go`, `src/core/app/config.go`, `src/cmd/center/**`, `src/core/audit/**`, `tests/center/connector_certificate*_test.go`, `docker/compose.yaml`（仅中心配置环境变量）

# 12 中心连接器证书签发实现

## 背景

任务 11 给出部署 CA 和连接器证书签发契约。本任务在中心实现签发能力、配置、审计和测试，使自签部署模式下连接器安装器能通过认证接口获得同一部署 CA 签发的 TLS 证书。

## 范围

- 增加部署配置（名称可按代码风格调整，但需在 issue 说明并与任务 14 对齐）：
  - 连接器 CA 证书文件、CA 私钥文件（可选；两者都配置才启用签发）、证书有效期、允许签发的部署域名/网段/来源 IP 范围、`SAN` 数量/格式限制；
  - 未配置时接口不可用，按契约返回明确错误；不能启动失败或静默生成证书。
- 实现 `POST /connectors/certificate/issue`：校验 user 身份、连接器所有权/管理员、请求 schema 版本和字段、SAN（DNS/IP 合法、数量限制、无 NUL/控制字符、禁止不支持的格式，并且每个 SAN 必须落在部署允许的域名/网段/来源 IP/loopback 范围内，不得等于中心自身访问主机名/IP 或其他保留名）；调用 CA 签发短期服务器证书；返回证书/CA/指纹/有效期；写 `connector.certificate_issue` 审计（allow/deny，不记录私钥、PAT 或公钥全文之外的多余信息）。
- 私钥只在内存解析/签名，不打印、不写日志、不返回；不写 DB（无需新迁移）。证书不可吊销/查询；重启不影响已签发证书。
- 仅在配置开启时启用签发；确保组织 CA 模式（没有 CA 私钥）下不会误启用。
- 实现公开 CA 下载接口（按任务 11 契约）：只返回配置的部署 CA/信任链 PEM，不带私钥、不依赖 CA 私钥是否启用签发；响应对未认证调用可用，并避免缓存敏感内容。
- 测试：使用临时 CA 和 TLS 客户端覆盖成功、非所有者拒绝、管理员允许、SAN 非法、请求版本/字段非法、未配置拒绝、审计记录；验证返回的证书能通过 CA 验证且 SAN/EKU 正确。测试不得读取固定测试 CA 私钥作为生产依赖（测试可用临时 CA）。
- 不修改中心检索/授权/取数业务逻辑；不新增业务角色。

## 验收

- 带 CA 配置时接口按契约工作；无 CA 配置时明确失败；失败不写部分状态/不泄露私钥。
- 中心与生成物一致，相关测试全绿；审计动作/错误码与任务 11 一致。
- 配置通过现有环境变量/Compose 注入方式提供，不把 CA 私钥写入镜像或日志。

## 验证

- 运行新增 Go 测试与相关 `tests/center` 测试；可用 `openssl verify` 校验测试返回证书链。
