# T07 集成加固：跨系统联调、E2E 修复与代码评审修复

> Status: ready-for-agent
> Blocked by: 02, 03, 04, 05, 06, 08, 09
> Branch: `t07-integration-fixes`（worktree `.worktrees/07-integration-fixes`，从**集成分支当前 tip**（全部实现已合入）创建）
> 写入范围：按发现的问题定位；优先修复 E2E/Web/契约/日志扫描暴露的跨系统缺陷；可修改 `src/`、`web/`、`scripts/`、`docker/`、`tests/`、`docs/` 中必要处；不改 `docs/current.md`、ADR（除非 lead 确认）。
> 说明：本 ticket 在 T05/T06/T03/T02/T08/T09 都合入并完成首次集成后由 lead 启动；具体清单以集成运行的失败项与 `code-review` 发现为准（启动时 lead 会补充/更新本文件）。

## 背景

- 首次集成运行 `scripts/e2e.sh`、`scripts/contract-check.sh`、Go/连接器/embedding 测试、Web 测试；记录失败项。
- 运行 `code-review`（Standards + Spec）对 `integration/mvp-v1` 相对 `main` 的改动做评审；把评审发现与集成失败合并成修复清单。

## 交付物

1. 修复集成失败：后端 E2E、Web Playwright、契约校验、连接器/embedding 测试、日志敏感扫描全部通过。
2. 修复 `code-review` 发现的问题（Standards 与 Spec；若评审指出实现与 `docs/current.md`/ADR/spec 不符，按上游修正；若指出契约缺口，先通知 lead）。
3. 回归：相关测试通过；全量 `scripts/e2e.sh`、`scripts/contract-check.sh` 通过；必要的文档同步（行为变化写 `docs/`）。
4. Comments：修复清单（问题 → 改动 → 验证），最终测试输出摘要，剩余风险/未完成项。

## 验收

- `scripts/e2e.sh`、`scripts/contract-check.sh`、`go test ./...`、连接器测试、embedding 测试、Web 构建全绿；评审问题关闭或有明确记录。
- 不引入范围外功能；不泄露秘密；不破坏已通过的行为。

## 完成后

- 更新 ticket `Status: done`；通知 lead 做验收记录与最终集成检查。
