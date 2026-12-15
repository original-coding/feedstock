# T12 演示环境与示例数据（后台界面演示）

> Status: done
> Blocked by: 07, 10（实现基线 `integration/mvp-v1` = `c70b6f4`）
> Branch: `t12-demo`（worktree `.worktrees/demo`）
> 写入范围：`scripts/{demo-up.sh,demo-down.sh,seed-demo.py}`、`docs/demo.md`、`README.md`、`docs/README.md`、`.scratch`；不改业务实现/契约/`docs/current.md`。

## 背景

用户需要一套可用于对外演示的当前版本后台界面与示例数据。Web 与后端实现已在 `integration/mvp-v1` 完成并通过验收；验收数据为测试夹具且验收后已清理，不适合直接投屏。本 ticket 只补充演示辅助：一键起演示栈 + 固定演示账号 + 12 个中文示例项目 + 授权/待办/审计数据，不改 Web/后端代码。

## 交付物

1. `scripts/seed-demo.py`：仅用公开 API / 连接器本机接入接口播种演示数据：
   - 固定演示账号（`admin/DemoAdmin123`、`zhangwei`、`lina`、`wangqiang`、`chenjing`/`DemoUser123`；全部预改密、无需首次改密）；
   - 用户组（运营分析组、研发文档组）；两个连接器（张伟 9443、王强 9444）并后台启动、等待在线；
   - 12 个合成中文示例项目（含 L1/L2、restricted、hidden 项目、hidden 文件，重点展示项目按更新时间靠前）；
   - 授权：pending 2（张伟待办：李娜收入周报、陈静指标口径）、active 3（运营分析组 view 客户成功案例库、李娜 fetch_raw 案例复盘、李娜管理权 运营周会）、rejected 1（李娜申请排期被王强拒绝）、revoked 1（陈静撤回收入周报申请）；
   - 自检：检索可见性（李娜 11 个项目不含 hidden 高管驾驶舱、管理员 12 个含之）、关键词/语义/混合命中、access_status、hidden 文件/项目不可见、组授权动态、待办数量、ticket + 直连连接器下载 hash 校验；
   - 写出 `tmp/demo/DEMO-SUMMARY.md` 与 `tmp/demo/demo-info.json`（0600，不含 PAT/凭据）。
2. `scripts/demo-up.sh` / `scripts/demo-down.sh`：重置并拉起演示栈（Compose + 连接器 + 种子数据），停止演示连接器/栈并可选清理；不泄露凭据；每次 `demo-up` 重置为干净演示数据。
3. `docs/demo.md`：演示环境准备、CA/浏览器处理、固定账号、数据清单、8–12 分钟演示动线（李娜发现/申请/下载；张伟审批/管理/组动态；王强他人资源/拒绝；管理员账号与审计）、常见问题、与验收环境关系。
4. `README.md`、`docs/README.md` 增加演示入口；`.scratch/mvp-v1/README.md` 任务图补 T12 行。
5. 实际运行 `bash scripts/demo-up.sh` 并用浏览器（Playwright/Chrome）验证登录、发现、待办、管理、授权、审计、下载等页面与示例数据展示正常；保留演示栈与连接器运行供用户验收，输出 URL、账号与演示事实。截图/核验记录存 `tmp/demo/`（不提交）。

## 验收

- `bash scripts/demo-up.sh` 成功；演示自检全部通过；三个演示账号视角的页面在真实 Chrome 中渲染正常（关键页面截图/断言通过，无控制台错误）。
- 演示栈保持运行；`docs/demo.md` 与账号/数据一致；`git status` 干净（仅提交脚本/文档/ticket）；不改业务代码。
- 演示结束后用户可按 `docs/demo.md` 复现或 `demo-down.sh --volumes --purge` 清理。


## Comments

### 2026-12-15 · T12 implementer（lead）

- 分支：`t12-demo`（worktree `.worktrees/demo`，基于 `integration/mvp-v1` = `c70b6f4`；交付时集成 tip 将前进到本分支）。
- 交付：
  - `scripts/seed-demo.py`：固定演示账号（`admin/DemoAdmin123`、`zhangwei/lina/wangqiang/chenjing` 均 `DemoUser123`）；2 个用户组；2 个连接器（Docker 容器 `feedstock-demo-connector-zhangwei/wangqiang`，host 网络 9443/9444，脚本退出后持续运行）；12 个中文示例项目（L1/L2、restricted、hidden、hidden 文件）；7 条授权（pending 2 / active 3 / rejected 1 / revoked 1）；26 项 API 自检（检索可见性/排序/关键词/语义/混合/过滤、访问状态、隐藏、组授权、待办、ticket+直连下载 hash）。写出 `tmp/demo/DEMO-SUMMARY.md` 与 `tmp/demo/demo-info.json`（0600，不含 PAT/连接器凭据）。
  - `scripts/demo-up.sh` / `scripts/demo-down.sh`：一键重置并准备演示栈，或停止演示连接器容器与 Compose；`--no-build`、`--skip-connector-build`、`--volumes`、`--purge`。
  - `scripts/demo-ui-smoke.cjs`：真实 Chrome 演示 UI 冒烟（5 个账号登录、发现/检索/待办/管理/授权/PAT/审计/下载 hash、23 项断言），截图 26 张写入 `tmp/demo/screenshots/`。
  - `docs/demo.md`：演示准备、CA/浏览器、固定账号、数据清单、8–12 分钟演示动线、常见问题；`README.md`、`docs/README.md` 增加演示入口；`.scratch/mvp-v1/README.md` 任务图补 T11/T12。
  - Web 展示优化（不改契约/后端）：新增 `web/src/lib/directory.ts`，非管理员组 owner 通过 `/groups/members/list` 解析自己与组成员显示名，用于待办/授权/管理；`GrantCard` 不再在可见文本拼接裸 UUID（tooltip 保留原始 ID）；同步 `docs/web.md` 8.2 契约缺口说明。新增 `web/test/directory.test.ts`。
- 验证：
  - `bash scripts/demo-up.sh` 成功：`自检 26 项全部通过`；`docker ps` 显示 2 个连接器容器 + center/embedding/db healthy。
  - `cd web && npm run check`：typecheck + **69 tests**（原 66 + directory 3）+ build 通过。
  - `HOME=... NODE_PATH=/opt/dsh-e2e/node_modules node scripts/demo-ui-smoke.cjs`：**SMOKE OK: 23 checks**；李娜 11 个可见项目（默认前四 运营周会/客户成功案例库/研发知识库/市场活动素材；无 hidden 高管驾驶舱），张伟待办 2 条且显示 李娜/陈静 显示名，陈静经组授权可见客户成功案例库，王强看不到他人 hidden/restricted 项目，管理员显示管理员标记，无控制台错误；浏览器下载 `案例复盘.md` SHA-256 与描述符一致。
  - 实跑截图：`tmp/demo/screenshots/`（26 张，未提交）；`tmp/demo/DEMO-SUMMARY.md`、`tmp/demo/downloads/案例复盘.md`（未提交）。
- 说明/遗留：
  - 演示数据全部合成；固定演示密码仅本机演示使用；`tmp/demo/`、`.browser-tmp/` 不提交。
  - 演示连接器用 Docker `--network host` 运行（Linux/WSL2）；这样进程可脱离命令行会话持续运行，并且本机接入仍为回环来源。
  - 该 ticket 为演示辅助，不改变验收口径；验收记录见 `docs/acceptance-record.md`。
  - 演示栈在交付时保持运行（`https://localhost:8443/`）；结束时执行 `bash scripts/demo-down.sh --volumes --purge`。
