Status: ready-for-agent
Type: task
Area: agent-access
Blocked by: 01, 02
Write scope: `scripts/package-mcp.sh`, `src/mcp/README.md`, `docs/mcp.md`

# 04 MCP 打包与接入文档

## 背景

MCP 服务需要能被 agent 运行时直接启动或通过 HTTP 接入；交付前要有可识别、可校验、可复制的二进制包和面向使用者的文档。

## 范围

- 新增 `scripts/package-mcp.sh`：
  - 用 Go 交叉构建至少 Linux/amd64 与 Windows/amd64 的 `feedstock-mcp`（可按需加其他架构）；
  - 产出压缩包（Linux tar.gz、Windows zip 或等价形式），包含二进制、README、版本/BUILD-INFO、必要示例配置；
  - 校验包结构、`--help`/`--version`、stdio initialize + tools/list（不依赖真实中心即可完成的协议检查）；如可行，再对 fake 中心做一次工具调用 smoke；
  - 产物放 `tmp/mcp-package/`（或仓库约定目录），不包含 PAT、CA 私钥、原文、测试夹具。
- `src/mcp/README.md`：包的安装/启动、环境变量、stdio 与 HTTP 模式、CA 信任、下载目录/权限、退出码和排查。
- `docs/mcp.md`：面向使用者的接入说明（如何为本地 agent 配置 MCP、如何以 HTTP 模式部署、工具说明与示例、权限/访问申请/下载校验语义、已知限制）；不得复制中心业务规则，只链接 `docs/current.md`。
- 不在本任务修改 `README.md`/`docs/README.md`/`spec/README.md` 等共享索引；由任务 19 接入。

## 验收

- 打包脚本可重复执行，构建产物含目标平台二进制，验证输出不含敏感信息。
- 用户能按文档从零配置 stdio 和 HTTP 两种入口，理解下载目录、CA 信任和服务端权限裁决。
- 文档明确 HTTP 共享模式下载路径约束、非回环 TLS 要求和不具备中心代理原文能力。
- Linux 包冒烟通过；Windows 包完成结构与哈希检查，实际运行验证留给任务 18/19 的平台范围处理。

## 验证

- 运行 `bash scripts/package-mcp.sh`，记录产物大小/哈希与协议冒烟结果；在本地用解压后的 Linux 包启动一次 tools/list。
