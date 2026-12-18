Status: done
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

## Comments

- 2026-12-18 · implementer · 分支 `t04-mcp-packaging`
  - 实现提交：`b695b0d`（修正 `src/mcp/stdio_test.go` 注释以通过 check-docs）、`4f5d1e8`（打包脚本与 README/接入文档）；合并 `integration/post-acceptance-capabilities` 的提交为 `c8ad3ed`（含任务 15 的连接器 setup 交付，无冲突）。
  - 本次构建对应提交：`c8ad3ed9bae8bbc9a904e22a27d7e7875ee400d0`（工作区干净，`BUILD-INFO.json` 的 `source_dirty=false`）。
- 交付文件：
  - `scripts/package-mcp.sh`：交叉构建 `linux/amd64`、`windows/amd64`、`linux/arm64`（`CGO_ENABLED=0`、`-trimpath -buildvcs=false -mod=readonly -ldflags="-s -w"`）；版本取自 `src/mcp/assets/server.json` 并与 `spec/mcp/server.json`、`--version` 校验；产物为 Linux tar.gz / Windows zip，包含二进制、`README.md`（`src/mcp/README.md` 打包时改写仓库链接）、`BUILD-INFO.json` 与 `examples/{stdio.env.example,http.env.example,mcp-client.example.json}`；不含源码、测试、构建缓存、PAT、CA 私钥、原文或测试夹具。
  - `src/mcp/README.md`：包结构/安装/源码构建、全部参数与环境变量、stdio 与 HTTP 模式、CA 信任与指纹、下载目录/权限/文件落盘、工具与协议版本、退出码、日志与最小披露、排查表、已知限制。
  - `docs/mcp.md`：本地 agent stdio 配置、HTTP 部署（含反向代理/直接 TLS/共享下载目录约束）、四工具说明与示例、权限申请/下载校验/最小披露语义（业务规则只链接 `docs/current.md`）、已知限制与验证清单。
  - 共享索引（`README.md`、`AGENTS.md`、`docs/README.md`、`spec/README.md`）未改动，留给任务 19 接入；`docs/center-install.md` 当前分支尚不存在，未写死链接。
- 脚本用法：
  - `bash scripts/package-mcp.sh [--out-dir <dir>] [--targets <list>] [--skip-smoke]`；默认输出 `tmp/mcp-package/`，默认目标 `linux/amd64,windows/amd64,linux/arm64`；`--help` 输出同说明。
  - 依赖：bash、Go 1.23+、Python 3.8+；默认冒烟另需 OpenSSL 生成临时自签证书（仅打包验证用，未引入产品运行时依赖）。`--skip-smoke` 跳过 fake 中心工具调用冒烟，仍做结构/哈希、`--help`/`--version` 与离线 stdio `initialize`/`tools/list`。
  - 开始前清理旧 `.stage`/`.build`/`unpacked`/`.smoke`/旧归档/摘要/冒烟日志，避免脏文件；失败非零退出；不打印秘密。产物与摘要保留在 `tmp/mcp-package/`（gitignore，不入库）。
- 产物与校验摘要（2026-12-18T09:59:13Z 构建；`package-info.txt` 与各包 `BUILD-INFO.json` 为准）：
  - `tmp/mcp-package/feedstock-mcp-0.1.0-linux-amd64.tar.gz`：2,844,022 字节，sha256 `0f6968718268c19312d4d287d2f5720c95d3c1fb4c0f7ef1fb4dd59ddf192fb2`；二进制 sha256 `283576e5c88665bc0f3543d96fcb63b18431421a392b6f3a488021ee7c931b6b`；结构/哈希/ELF 架构/README/示例/秘密扫描通过；`--help`/`--version`、配置退出码、离线 stdio `initialize`+`tools/list`+`ping` 通过；fake 中心四工具冒烟通过。
  - `tmp/mcp-package/feedstock-mcp-0.1.0-windows-amd64.zip`：2,923,234 字节，sha256 `1dc0db1b2c0d95c9996eaf62239e3fae4062792fde19ea7f511a96789f5c98f1`；`feedstock-mcp.exe` sha256 `3b28219ae8234fe446b81664f55a9f2f70c48542b90a9d4090c7cc53ec68cf0f`；结构/哈希/PE 架构（MZ + PE amd64）/README/示例/秘密扫描通过；运行期检查按平台跳过，实际 Windows 运行与证书/ACL 行为待平台验证。
  - `tmp/mcp-package/feedstock-mcp-0.1.0-linux-arm64.tar.gz`：2,610,368 字节，sha256 `0da8989adf4af3d67f347067b2da51e9788df515628f6d344bc483d2b0558286`；二进制 sha256 `7fe457bd2f44dfb378a5f6ae05b80196da42159f96e87aa3d003fc937f6701e3`；结构/哈希/ELF arm64 校验通过；运行期检查因主机为 amd64 跳过。
  - fake 中心冒烟（打包后的 `linux/amd64` 二进制，stdio）：`feedstock_search_projects`、`feedstock_get_project`、`feedstock_request_access`、`feedstock_download_file` 均成功；下载 36 字节合成夹具，sha256 `de98af86da4944280a2fed6ced8d85804acd865991907341931864b0968c0d29`；校验了 `saved_path` 位于专用下载目录、文件 `0600`/目录 `0700`、无临时文件残留；中心请求只带 PAT、连接器请求只带 ticket（PAT 未发往连接器）；`request_id` 关联中心/连接器请求；MCP stdout/stderr 与日志未出现 PAT、ticket、原文标记或本机路径；日志见 `tmp/mcp-package/smoke-mcp.log`（`0600`）。fake 中心/临时证书/下载文件在成功后清理。
- 验证命令与脱敏结果：
  - `bash scripts/package-mcp.sh` → rc 0；三平台包结构/哈希/格式/README/示例/秘密扫描通过；`linux/amd64` 运行期与 fake 中心冒烟通过。
  - `bash scripts/package-mcp.sh --help` → 列出输出目录、目标、`--skip-smoke` 与依赖；错误参数/不支持目标/重复目标 → 非零（未知参数 rc 2，目标校验 rc 2）。
  - 边界验证：`--targets windows/amd64 --out-dir tmp/mcp-package-win` → 仅结构/哈希通过并明确跳过冒烟；同目录改跑 `--targets linux/amd64 --skip-smoke` → 旧 Windows zip 被清理、仅剩目标产物；负向测试（临时向 README 注入 PAT 形态字符串）→ rc 1，报“疑似包含 PAT 形态”且不回显匹配内容，随后恢复文件。
  - 手工复核：用系统 `tar` 解压 Linux 包执行 `--version`（`feedstock-mcp 0.1.0`）、`--help`，并以 `--pat-file` 运行 stdio `initialize`/`tools/list`（stdout 恰 2 行，4 个工具顺序与 `spec/mcp/tools.json` 一致）；Windows zip `unzip -t` 通过，解压后 `.exe` 哈希/大小与 `BUILD-INFO` 一致；归档内无 `src/`、`tests/`、`.go`、`go.mod`、缓存或冒烟文件。
  - `bash scripts/check-docs.sh` → OK（79 个 Markdown，564 条相对链接；README 61/120 行，AGENTS 76/180 行）。
  - `go test ./src/mcp/... ./src/cmd/feedstock-mcp/... -count=1` → 通过；`gofmt -l src/mcp src/cmd/feedstock-mcp` → 空；`git diff --check` → 通过。
- 给任务 19 的接入要点：
  - 更新共享索引与范围描述：`README.md`、`AGENTS.md`、`docs/README.md`、`spec/README.md` 增加 `docs/mcp.md` / `src/mcp/README.md` / MCP 表面入口；同步 `docs/current.md`、`AGENTS.md` 范围边界、`docs/deployment.md` 第 13 节中“不提供 MCP”的旧表述，并确认 `docs/current.md` 仍为业务规则唯一来源。
  - 任务 14 合入后若存在 `docs/center-install.md`，建议在 `docs/mcp.md` 第 2 节与 `src/mcp/README.md` 第 5 节补充链接（当前未链接，避免失效）；中心公开 `GET /api/v1/ca` 与 `X-Feedstock-CA-SHA256` 已按契约/现有实现写入文档。
  - 可选：在 `scripts/e2e.sh` 最终门禁或验收记录中纳入 `bash scripts/package-mcp.sh`（或打包后二进制的 stdio/冒烟结果；产物不入库）；`tests/mcp`/`scripts/e2e-mcp.sh` 由任务 03 交付后与本脚本的 fake 中心冒烟互补（后者不依赖真实栈）。
  - Windows 实际运行、证书信任与 ACL 行为由任务 18/19 结论补入；`docs/mcp.md` 第 7 节当前如实写为“需在 Windows 环境确认”；`linux/arm64` 当前只做结构与哈希校验。
- 遗留/风险：
  - 打包脚本的 fake 中心冒烟只覆盖 stdio；HTTP 传输（Bearer 鉴权、版本头、Origin、无会话/SSE）由 `src/mcp` 测试与任务 03 实栈验证覆盖，打包层仅验证非回环缺 TLS 的配置拒绝。
  - 额外改动范围说明：`src/mcp/stdio_test.go` 第 312 行注释含 check-docs 禁用词“此前”，导致集成分支 `scripts/check-docs.sh` 失败；本任务仅将该注释改为“已成功初始化后重复 initialize”，未改任何产品代码，并在自动化测试中复测通过。
  - 构建产物中的 `BUILD-INFO.json` 记录构建时提交与时间；源码不变时二进制可复现（`-trimpath -buildvcs=false`），归档哈希随 `commit`/`built_at` 变化；重新运行脚本会刷新 `tmp/mcp-package/`。
  - 默认冒烟依赖 OpenSSL；无 OpenSSL 的环境需安装或使用 `--skip-smoke`。
  - 同一 `--out-dir` 不支持并发打包（会清理已知产物/临时目录）；并行运行请使用不同 `--out-dir`。
