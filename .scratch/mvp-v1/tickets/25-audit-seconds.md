# T25 审计时间精确到秒

> Status: done（2026-12-16 实现、验证并部署演示）
> Blocked by: 24
> 写入范围：`web/src/lib/format.ts`、`web/src/pages/AuditPage.tsx`、`web/test/format.test.ts`、`tests/web/e2e/06-users-groups-audit.spec.cjs`、`docs/web.md`、本 ticket。

## 需求

审计记录的发生时间需要精确到秒（原界面只显示到分钟）。

## 实现

- `formatDateTimeSeconds`：本地时间 `YYYY-MM-DD HH:mm:ss`；空/非法回退 `—`；保留原 `formatDateTime`（分钟精度）供其他页面使用。
- 审计页发生时间列改用 `formatDateTimeSeconds`，单元格加 `data-testid=audit-occurred-at`；悬停 title 仍为原始 RFC3339 时间。
- 文档 `docs/web.md` 审计行注明时间精确到秒。

## 验证

- `web/test/format.test.ts` 新增秒级格式化测试（含毫秒截断、空/非法）。
- Web E2E 审计断言：发生时间列匹配 `YYYY-MM-DD HH:mm:ss`。
- `npm run check`、`bash scripts/e2e.sh --with-gates` 全绿；部署演示人工核对审计页秒级时间。
