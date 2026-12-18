Status: ready-for-agent
Type: task
Area: deployment
Blocked by: 11, 12, 13
Write scope: `scripts/install-center.sh`, `scripts/package-center.sh`（如产出发布包）, `docs/center-install.md`

# 14 中心 Linux 交互式部署与发布包

## 背景

当前启动中心主要依赖开发/验收脚本（固定测试 CA、默认端口、开发 Compose 项目）。部署到 Linux 主机需要一个终端交互入口：生成独立配置和自签 CA/证书、设置端口与访问主机、启动 Compose、交付管理员初始密码和 CA 信任方式，并保留可重复升级/运维的入口。

## 范围

- 新增 Linux 安装脚本（建议 `scripts/install-center.sh`），交互式，支持非交互参数供任务 17 自动化：
  - 检查 Linux、Docker/Compose、openssl、curl；缺少依赖时明确退出；
  - 询问/接收：安装目录、访问主机（DNS/IP，用于证书 SAN 与 `WEB_ORIGIN`）、HTTPS 端口、管理员用户名/初始密码（允许自动生成）、TLS 模式（生成自签部署 CA 或使用已有 CA 证书/私钥）、是否安装 CA 到系统信任、是否启用连接器证书签发、是否构建镜像；
  - 生成独立 Compose 项目/网络/数据卷/env 文件（`0600`）、随机 JWT/DB 密钥；使用任务 13 的 SANS 与 CA 配置；启用签发时用 `docker/compose.connector-ca.yaml` 覆盖并注入 CA 私钥只读挂载；
  - 启动 db/embedding/center，等待健康检查；输出访问地址、CA 文件路径/指纹、公开 CA 下载地址及供连接器 setup 核对指纹的提示、初始密码文件位置/读取方式（不打印明文）、管理命令；
  - 重复运行支持升级/重建镜像/重启并保留数据卷；只有显式要求时才重置数据（本任务可不提供重置开关，但文档要说明如何清理）；
  - 不默认使用固定测试 CA、不灌演示数据、不调用 E2E/E2E 重置。
- 提供轻量管理入口（可在安装目录生成脚本，支持状态/up/down/logs）或至少清晰命令说明；平台仅 Linux。
- 可选：新增 `scripts/package-center.sh` 产出包含源码快照/安装脚本/必要文档的可发布 tar.gz；若实现，安装脚本应能从解压包运行，构建产物和秘密不打包。
- 写 `docs/center-install.md`（交互步骤、非交互参数、CA/信任、证书签发开关、升级/清理、已知限制），不修改共享索引。

## 验收

- 在临时目录、独立 Compose 项目/端口上完成一次安装，健康检查通过；不触碰开发栈或人工验收环境。
- 生成的自签 CA/center 证书 SAN 包含访问主机；`WEB_ORIGIN` 与访问地址一致；CA 指纹/信任说明正确，初始密码不以明文输出。
- 启用连接器证书签发时，中心容器能读取 CA 私钥且签发接口可用（与任务 12 联调）；不启用时不会挂载私钥。
- 重复运行不丢数据，脚本不打印任何 secret；错误路径（端口占用、构建失败、健康超时）有可操作诊断。
- 仅 Linux；不实现 systemd 服务化。

## 验证

- 运行安装脚本完成临时安装；检查 `docker compose ps`/健康检查/证书 SAN/权限；停止并清理临时容器、卷、目录。记录脱敏结果。
