# T11 代码评审复核遗留修复（验收证据 + 日志扫描 + 部署细节）

> Status: in-progress
> Blocked by: 07, 10
> Branch: `t11-review-followup`（worktree `.worktrees/11-review-followup`，基于 `integration/mvp-v1` = `52b4b44`）
> 写入范围：`src/core`/`tests/center`（仅测试/必要小修）、`tests/e2e/backend.py`、`tests/e2e/logscan.py`、`tests/web`（仅如需登记秘密）、`scripts/lib.sh`、`docker/compose.yaml`、`docs/deployment.md`、`.scratch`；不改 `docs/current.md`、ADR、`spec/`。**不重写架构**：只做下列精确修补。

## 背景

首轮 code-review 与最终复核（见 T07 与最终复核报告）确认 A1–A5、B6–B7 已修复；剩余几项验收证据与运维细节需补齐，确保验收记录中的断言真实覆盖规则：

1. **失败接入保持授权不变（验收 `docs/design/acceptance.md:53,89` / `docs/current.md:92,97`）**：现有 E2E §4.8 只断言快照/文件不变，未在失败前建立有效授权并断言授权保持不变；Go `tests/center/ingest_test.go` 同类缺口。补齐：
   - E2E：在 §4.8 负向校验前为 bob 建立 `收入/周报.md`（L2）的有效 `fetch_raw` 授权（申请→alice 批准）；记录 grant_id/state/expires_at；在密级变更、空列表等失败后断言项目快照/文件/updated_at 不变、授权仍为 active 且 `expires_at` 不变、bob 仍可 `fetch-ticket` 成功（可再取数或仅 ticket 200）；测试结束撤销该授权（恢复后续用例前置状态），并更新用例标题/描述。
   - Go：为 ingest 负向（密级变更/空列表）增加“已有 active 授权保持不变”断言（seed grant → 失败接入 → 授权行/生效状态不变 → 可签发 ticket 或按 SQL 断言），可扩展既有 `tests/center/ingest_test.go` 或新增测试；避免依赖执行顺序。
2. **日志敏感扫描补强**：`tests/e2e/logscan.py`
   - 增加通用 JWT 模式（`eyJ...` 三段）作为兜底类别（如 `pattern:jwt`），不依赖已知字面量；
   - 增加 Web 阶段秘密来源：自动读取 `tmp/e2e/web-e2e-setup.json`（若存在）收集初始密码、Web 夹具文件内容（raw markers）、连接器配置中的凭据（`connector.config` JSON 的 `credential`），并把 Web 测试生成的合成密码前缀（`NewPass-`/`ResetPass-`/`BlkPass-`）作为兜底模式；可选支持 `--web-setup`/`--extra-secrets` 参数（默认路径即可）。保证现有日志扫描仍 0 命中且输出不泄露秘密；同步 `tests/e2e/logscan.py` 文档字符串与 `docs/deployment.md` 扫描说明（若有）。
3. **Compose 最小挂载**：`docker/compose.yaml` center 不再整体挂载 `../tmp/certs:/certs:ro`（会把 `ca.key`/`connector.key` 也挂进容器），改为只挂载 `ca.crt`、`center.crt`、`center.key` 到 `/certs/...`；确认 `docker compose config`、health、E2E 正常。
4. **`scripts/lib.sh` 连接器停止更安全**：`stop_e2e_connector` 的 `pgrep -f "$E2E_DIR/connector.json"` 可能误杀编辑器/tail 等；改为仅匹配连接器进程（校验 `/proc/$pid/cmdline` 含 `server.js` 且 `--config` 指向该 connector.json，或先 pidfile 再精确匹配），不误杀其他进程。
5. **部署文档/脚本修正**：
   - `docs/deployment.md:111` 示例 `CENTER_PORT=9443` 与连接器固定 9443 冲突 → 改为 `8444`（并确保 `scripts/dev-up.sh` 同类示例一致）；
   - `docs/deployment.md:352` `CLOCK_OFFSET=8d` 非法（Go duration）→ `192h`（与 :185、E2E 一致）；全文检查无其他 `8d`/冲突端口示例；
   - `tests/e2e/backend.py` 5.1 用例标题编辑残留（`省略新文件密级默认 L2? 不，显式 L1`）可顺手清理；
   - 可选：`scripts/package-connector.sh` 冒烟 PAT 结束后撤销（若简单）；`--help` 输出 `set -euo pipefail` 小瑕疵（若简单）；不强制。
6. **不做**：不重构 `backend.py`/`ManagePage.tsx`；不统一 audit actor fallback（保留现状并记录）；不新增接口/字段/错误码；不改业务规则。

## 验收

- 上述 1–5 完成；`tests/center` 全绿（含新增断言）；`bash -n scripts/*.sh`；`go vet ./...`；`gofmt -l src tests`。
- 最终必须实际运行 `bash scripts/e2e.sh --with-gates` 全绿（后端应 60 passed 或按新增用例数递增、Web 15/15、日志扫描 0 命中、Go/契约/embedding/Web 门禁）；记录结果与证据路径。
- 更新 ticket `Status: done` + `## Comments`（逐项修复、文件、测试/全量结果、遗留），提交（中文提交信息），工作树干净。

## Comments

（实现者填写）
