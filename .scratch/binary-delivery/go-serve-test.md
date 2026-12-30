# Go 连接器 serve/fetch 真实集成验证（对冻结 Node 基线环境）

> 结果：**PASS**（无失败点；测试结束基线已恢复在线）。验证时间：2026-12-30T08:28:31Z–08:29:31Z（北京时间 16:28:31–16:29:31）。
> 本报告不记录密码、PAT/连接器凭据、ticket 明文；ticket 仅在测试进程内存中使用并在使用后即失效。

## 1. 测试对象与版本

| 项目 | 值 |
| --- | --- |
| 基线环境 | `/home/lightning/work/feedstock/tmp/baseline/feedstock-baseline`（中心 `https://localhost:8643`，固定测试 CA `app/docker/certs/test-ca.crt`） |
| 被测连接器 | wangqiang：`connector_id=da4b0f19-c3c7-4a18-874d-ba9269983667`，HTTPS `9644`，本地 MCP `127.0.0.1:9646` |
| 基线 Node 容器 | `feedstock-baseline-connector-wangqiang`（容器 ID `ebc850e174a4`，`restart=unless-stopped`） |
| 使用的配置与存储 | Node 基线同一配置 `app/tmp/demo/connector-wangqiang.json`（未复制/未修改）；同一存储 `app/tmp/demo/storage/wangqiang`（22 个文件） |
| Go 构建来源 | worktree `/home/lightning/work/feedstock/.worktrees/engineering-binary-delivery`，构建时 HEAD `82b332ad1e639dc23e547b29c1a7c67b9363d7c7`（`test(connector): 补全 MCP 契约与传输测试`） |
| Go 构建命令 | `bash scripts/build-connector-binaries.sh --out-dir <test>/bin --goos linux --goarch amd64 --version 0.2.0-82b332ad1 --commit 82b332ad1e639dc23e547b29c1a7c67b9363d7c7` |
| Go 二进制 | `feedstock-connector 0.2.0-82b332ad1`，7,352,472 bytes，SHA-256 `1a8ae8469e566220930731186683b8348ee9bff3d358acdc1b4460102dffb2c8` |
| 测试目录 / 证据 | `tmp/baseline/go-serve-test/`：`run_go_serve_test.py`、`run.log`、`summary.json`、`build.log`、`logs/go-serve.log`、`download.bin`、`bin/` |

> 说明：构建时 worktree 有其他并行任务未提交改动（`git status --porcelain` 共 56 项），本次验证构建包含这些工作区状态；构建日志与 `summary.json` 记录了这一事实。本任务未修改 worktree 源码，仅新增 `tmp/baseline/GO-SERVE-TEST.md` 与 `tmp/baseline/go-serve-test/` 测试目录。

## 2. 执行命令（敏感值已占位）

完整自动化流程封装在 `tmp/baseline/go-serve-test/run_go_serve_test.py`，以下为等价的关键命令（密码从 `app/tmp/demo/demo-info.json` 运行时读取，ticket 仅存内存）：

```bash
# 1) 构建当前 Go 连接器（worktree）
cd /home/lightning/work/feedstock/.worktrees/engineering-binary-delivery
bash scripts/build-connector-binaries.sh \
  --out-dir /home/lightning/work/feedstock/tmp/baseline/go-serve-test/bin \
  --goos linux --goarch amd64 \
  --version 0.2.0-82b332ad1 --commit 82b332ad1e639dc23e547b29c1a7c67b9363d7c7

# 2) 用 wangqiang 演示账号登录基线中心（cookie 会话；口令来自 demo-info.json，不落日志）
curl --cacert <CA> -c <cookie> -H 'Content-Type: application/json' \
  -d '{"username":"wangqiang","password":"<redacted>"}' \
  https://localhost:8643/api/v1/auth/login
curl --cacert <CA> -b <cookie> -X POST \
  'https://localhost:8643/api/v1/projects/detail?project_id=239ba465-4719-44ae-8852-cb1769c0149e'
# 3) 在 Node 仍在线时签发一次性 ticket（不打印 ticket 值）
curl --cacert <CA> -b <cookie> -X POST \
  'https://localhost:8643/api/v1/files/fetch-ticket?file_id=25fbe44b-3611-42a3-90d4-cfc5dd01cadd'

# 4) 停止 Node 连接器容器（不删除容器/卷）；等待中心显示 offline
docker stop -t 10 feedstock-baseline-connector-wangqiang

# 5) 用同一配置启动 Go serve
/home/lightning/work/feedstock/tmp/baseline/go-serve-test/bin/feedstock-connector \
  serve --config /home/lightning/work/feedstock/tmp/baseline/feedstock-baseline/app/tmp/demo/connector-wangqiang.json

# 6) 用 ticket 从 Go 连接器取数（Bearer ticket 不落日志、不写报告）
curl --cacert <CA> -sS -D headers.txt -o download.bin -X POST \
  -H 'Authorization: Bearer <ticket>' \
  -H 'Accept: application/octet-stream' -H 'Accept-Encoding: identity' \
  'https://127.0.0.1:9644/v1/files/content?file_id=25fbe44b-3611-42a3-90d4-cfc5dd01cadd'

# 7) 停止 Go（SIGTERM），重启 Node 容器并确认在线
#    由测试脚本发送 SIGTERM 并等待退出
docker start feedstock-baseline-connector-wangqiang
```

复跑方式：`python3 tmp/baseline/go-serve-test/run_go_serve_test.py`（会临时停止 wangqiang Node 容器并在结束时恢复；会通过中心 API 新增 ticket/审计记录）。

## 3. 执行结果与时间线（UTC）

| 时间 | 步骤 | 结果 |
| --- | --- | --- |
| 08:28:31 | 预检 | 中心 `/api/v1/health` → HTTP 200 `{"status":"ok"}`；Node 容器 `ebc850e174a4` 运行中；9644/9646 监听；快照配置 + 22 个存储文件并备份（备份目录 0700、配置 0600，结束已删除） |
| 08:28:31–32 | 构建 Go 连接器 | 三二进制构建成功；`feedstock-connector --version` → `feedstock-connector 0.2.0-82b332ad1` |
| 08:28:32 | 账号/可见文件 | wangqiang 登录成功（`password_change_required=False`）；`研发知识库`（public）→ 文件 `规范/编码规范.md`，`file_id=25fbe44b-3611-42a3-90d4-cfc5dd01cadd`，`access_status=owner`，L1，`content_hash=62073763aae6abe6f3687e6e24896bdd780d8c92c7b648fb113b3cda16cd537e`；本地 blob 409 bytes 且 SHA-256 与中心一致 |
| 08:28:32 | 签发 ticket（Node 在线） | `POST /api/v1/files/fetch-ticket` → HTTP 200；`connector_url=https://127.0.0.1:9644/v1/files/content`，`file_hash` 与所选文件一致，`expires_at=08:33:32Z`，ticket 长度 47（值仅在内存，未记录） |
| 08:28:33 | 停止 Node 容器 | `docker stop -t 10` 成功；9644/9646 立即释放（0.0s） |
| 08:29:29 | 等待中心 offline | 中心 `connectors/list` 在 **56.2s** 后显示 `online=false`（`last_seen_at=08:28:29Z`，基线 `CONNECTOR_OFFLINE_AFTER=60s`） |
| 08:29:29 | 启动 Go serve | `feedstock-connector serve --config <同一配置>`，PID 722；`ss` 显示 `*:9644` 与 `127.0.0.1:9646` 均属 `feedstock-conne`（PID 722）；启动后 **0.0s** 内中心显示 `online=true`，`last_seen_at=08:29:29Z`，`fetch_url` / `software_version` 与配置一致 |
| 08:29:29 | 取数（Go 连接器） | `POST https://127.0.0.1:9644/v1/files/content?file_id=...` → **HTTP 200**（12ms，Go 日志 `request completed status=200 duration_ms=9`）；响应 `Content-Type: application/octet-stream`、`Content-Length: 409`、`X-Feedstock-Content-Hash: 62073763…`、`X-Request-Id: req_3af8baf1…`；下载 409 bytes；SHA-256 `62073763aae6abe6f3687e6e24896bdd780d8c92c7b648fb113b3cda16cd537e` |
| 08:29:29 | 停止 Go | SIGTERM 后退出码 0；9644/9646 释放；Go 日志 `connector stopping` → `connector stopped` |
| 08:29:30 | 重启 Node 容器 | `docker start` 成功；同一容器 ID `ebc850e174a4`；9644/9646 重新监听（0.5s）；中心 **0.0s** 内显示 `online=true`（`last_seen_at=08:29:30Z`） |
| 08:29:31 | 完整性检查 | 配置 + 22 个存储文件内容/大小/权限/mtime 与测试前 **完全一致**（diff=0；未触发备份回滚）；备份目录已删除 |
| 08:30:00 | 收尾复查 | 容器 `ebc850e174a4` 仍运行；只读查 DB 得 `last_seen_at=08:30:00Z`（心跳持续）；中心健康检查 HTTP 200；`zhangwei` 连接器与 center/db/embedding 容器均未受影响 |
| 08:30:26 | 最终 API 复查 | wangqiang 登录后 `POST /api/v1/connectors/list` → `online=true`，`last_seen_at=08:30:15Z`，`fetch_url=https://127.0.0.1:9644/v1/files/content`；容器 `ebc850e174a4` Up |

## 4. 关键校验

| 校验项 | 期望 | 实测 |
| --- | --- | --- |
| ticket 文件绑定与哈希 | `file_id` / `file_hash` 匹配所选文件 | 匹配（`file_hash == content_hash`） |
| 取数 HTTP 状态 | 200 | **200**（12ms） |
| 响应媒体类型 | `application/octet-stream` | 符合 |
| 响应头哈希 | `X-Feedstock-Content-Hash == content_hash` | 符合 |
| `Content-Length` | 与实际字节数一致 | 409 == 409 |
| 下载内容 SHA-256 | `62073763…d537e` | **一致** |
| 下载字节与基线本地 blob | 完全一致 | `bytes_match_blob=true` |
| ticket 一次性消费 | 已使用且绑定 wangqiang 连接器 | 只读查 DB：`tickets.used_at IS NOT NULL`，`used_by_connector_id=da4b0f19…` |
| 中心审计 | `ticket.issue` / `ticket.redeem` allow | `ticket.issue|allow|ok|user|08:28:32Z`；`ticket.redeem|allow|ok|connector|08:29:29Z` |
| 基线数据/配置 | 不改动 | 配置 + 22 个存储文件 inventory diff = 0；配置 mtime 仍 `16:11:28`、blob mtime 仍 `16:11:32` |
| 基线连接器恢复 | 在线 | 同一容器运行；API `online=true`（08:29:30Z）；DB `last_seen_at=08:30:00Z`；端口 9644/9646 恢复由 Node 监听 |

只读 DB 核对（不修改数据）：

```sql
SELECT connector_id, last_seen_at, software_version FROM connectors WHERE connector_id='da4b0f19-…';
SELECT file_id, action, used_at IS NOT NULL AS used, used_by_connector_id FROM tickets WHERE file_id='25fbe44b-…';
SELECT action, decision, reason, actor_type, occurred_at FROM audit_events
 WHERE action IN ('ticket.issue','ticket.redeem') ORDER BY occurred_at DESC LIMIT 6;
```

## 5. 失败点与观察

- **失败点：无。** 当前 Go 连接器（构建时 worktree HEAD `82b332ad1`）能用 Node 基线的原始 `connector-wangqiang.json` 与存储启动 `serve`、通过基线中心心跳上线、正确核销基线中心 ticket 并完成取数；`serve`/`fetch` 主链路通过真实集成验证。
- 中心 offline 判定需要等待基线 `CONNECTOR_OFFLINE_AFTER=60s`（实测 56.2s）；ticket 有效期 300s，签发至使用约 57s，未过期。
- Go 日志有一条 `http: TLS handshake error ... EOF`（16:29:29），来自测试脚本用纯 TCP 连接探测端口就绪，不是连接器故障；无心跳/取数错误日志。
- 中心显示的 `software_version` 仍为 `0.1.0-demo`：因为按要求使用未修改的基线配置；中心记录的是配置值而非 Go 二进制版本。Go 二进制真实版本为 `0.2.0-82b332ad1`（构建日志/`summary.json`）。
- MCP 端口 9646 已验证监听（与 9644 同 PID 722），但本次未验证 MCP 工具调用；基线 demo 配置目录下没有 `secrets/pat.txt`，如直接调用 MCP 会按设计返回 503（属测试范围外，不影响 serve/fetch）。
- 本次未使用 PAT：使用 wangqiang 演示账号登录后的 cookie 会话签发 ticket；连接器配置中的凭据仍用于心跳与 ticket 核销（未打印）。
- 按要求通过基线中心 API 签发了 1 张 ticket 并核销，因此中心 DB 正常新增了该 ticket 行及 `ticket.issue`/`ticket.redeem` 审计记录（真实 API 使用的固有副作用）；基线本地数据文件与配置文件未改动。
- 测试期间 worktree 由其他并行任务持续推进/修改；本次在 08:28Z 构建时 HEAD 为 `82b332ad1`，构建产物已记录 SHA-256，可追溯。

## 6. 清理与恢复情况

- Go `serve` 已停止（SIGTERM，退出码 0，端口释放；无残留 Go 进程）。
- Node 容器 `feedstock-baseline-connector-wangqiang` 已用 `docker start` 恢复，容器 ID 未变（`ebc850e174a4`），`Up` 状态；9644/9646 恢复监听；中心显示在线且心跳持续（`last_seen_at=08:29:45Z`、`08:30:00Z`；08:30:26Z 最终 API 复查 `online=true`、`last_seen_at=08:30:15Z`）。
- 基线配置与存储未改动（inventory diff=0）；未执行 `demo.sh up/down`、未重置数据卷、未触碰 `tmp/acceptance/feedstock-demo` 与开发栈 `feedstock`。
- 测试备份（含配置凭据副本）已删除；测试日志/`summary.json`/`download.bin` 中不含密码、PAT/连接器凭据或 ticket 明文（脚本执行了精确值扫描并通过；`download.bin` 仅为 409 字节演示文件）。
- 保留的测试产物：`tmp/baseline/go-serve-test/{run_go_serve_test.py,run.log,summary.json,build.log,download.bin,logs/go-serve.log,bin/*}`。`bin/` 为本次构建的三二进制，可按需删除。
- 本报告 `tmp/baseline/GO-SERVE-TEST.md` 不含密码/PAT/ticket 明文。

## 7. 后续复跑（统一实例控制后）

> 2026-12-30T08:32Z–08:33Z · worktree HEAD `b6ecacf57`（统一全局 CLI/实例控制，`instance.Run` 接管 serve）· 同一基线环境。

在 `main` 改为由 `instance.Run` 统一分派后，使用同一脚本 `tmp/baseline/go-serve-test/run_go_serve_test.py` 复跑，结果 **PASS**：

- 构建产物 `feedstock-connector 0.2.0-b6ecacf57`，7,721,112 bytes。
- 用同一 wangqiang Node 配置启动 Go `serve`，0.0s 内中心 `online=true`；ticket 取数 HTTP 200、12ms、409 bytes，SHA-256 与基线 blob 一致。
- Go 以 SIGTERM 退出码 0 停止；Node 容器恢复并重新在线；基线配置与 22 个存储文件 inventory diff=0。
- 结论：统一实例控制后的 serve 路径仍满足真实中心/真实 ticket/真实存储取数。

