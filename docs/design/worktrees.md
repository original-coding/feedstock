# Worktree 与分支推进规则

[返回技术设计](README.md)

## 1. 目标

feedstock MVP 的系统工作流需要并行推进，同时避免：

- 多个系统在主工作区争用同一批文件。
- 接口字段先到先得，导致中心、连接器和 Web 各自发明协议。
- 合并时出现大面积冲突，尤其是共享 schema、生成物和迁移。
- 并行分支互相包含未评审的半成品。

因此按系统建立独立 worktree，契约先行、写入范围明确，并通过 `main` 集成。

## 2. 当前已创建的 worktree

本地 worktree 统一放在 `.worktrees/` 下，分支从 `main` 创建，创建时基线为 `f969682`。

| 工作流 | worktree 路径 | 分支 | 说明 |
| --- | --- | --- | --- |
| 技术设计 | `.worktrees/design` | `design/mvp-tech` | 设计文档与 ADR；评审合入后不作为长期开发分支 |
| 契约 | `.worktrees/spec` | `spec/mvp-v1` | 拥有 `spec/`、生成客户端、契约测试 |
| 检索中心 | `.worktrees/center` | `feat/mvp-center` | 拥有中心服务和数据库迁移 |
| 连接器 | `.worktrees/connector` | `feat/mvp-connector` | 拥有 TypeScript/Node 连接器 |
| Embedding | `.worktrees/embedding` | `feat/mvp-embedding` | 拥有 Python embedding 服务、模型对比和评测 |
| Web | `.worktrees/web` | `feat/mvp-web` | 拥有浏览器前端 |
| 平台 | `.worktrees/platform` | `chore/mvp-platform` | 拥有 Compose、本地测试脚本和 E2E 脚手架 |

`.worktrees/` 不纳入版本控制；设计分支同时更新了 `.gitignore`。如果克隆环境还没有该忽略项，先在本地检查，避免把 worktree 目录提交进去。

技术设计分支已记录本轮已确认决策和待验证事项；实现 worktree 当前仍在创建时的基线，待设计分支合入 `main` 后变基。

## 3. 写入范围

| 工作流 | 主要写入范围 | 不应修改 |
| --- | --- | --- |
| 契约 | `spec/`、`src/sdk/`、`tests/contract/` | 中心的业务实现、连接器实现、数据库迁移 |
| 中心 | `src/core/`、`src/surfaces/http/`、`tests/center/`、中心迁移 | `spec/`、`src/connector/`、`src/embedding/`、`web/`、E2E 脚手架 |
| 连接器 | `src/connector/`、`tests/connector/` | 中心实现、`spec/`、`web/`、embedding |
| Embedding | `src/embedding/`、`tests/embedding/` | 中心检索/授权实现、`spec/`、连接器、Web |
| Web | `web/`、`tests/web/` | 中心实现、连接器实现、`spec/` |
| 平台 | `docker/`、`tests/e2e/`、`scripts/`、部署文档 | 各系统业务实现、`spec/` |

共享高冲突点：

- `spec/` 与生成物：由契约工作流统一修改；其他工作流只消费。
- 依赖文件（`go.mod`/`package.json`/`pyproject.toml` 等）：各系统尽量小步更新依赖，合并前先变基；平台工作流负责命令一致性。
- 数据库迁移：只由中心工作流新增；迁移序号不能在不同分支并行占用。
- E2E 场景：由平台工作流维护；各系统行为变化时同步更新。

## 4. 依赖与集成顺序

```text
design/mvp-tech
        │ 评审确认并合入
        ▼
     main ◄──── spec/mvp-v1（契约、生成物、契约测试）
      │                 │
      ├── feat/mvp-center
      ├── feat/mvp-connector
      ├── feat/mvp-embedding
      ├── feat/mvp-web
      └── chore/mvp-platform（可与 spec 并行）
```

- `spec` 是其他实现工作流的前置。契约 v1 合入前，实现工作流只做不依赖接口的脚手架、构建配置和本地夹具。
- `platform` 可以与 `spec` 并行准备 Compose、本地测试脚本和 E2E 环境。
- `center`、`connector`、`embedding`、`web` 基于契约 v1 并行实现；它们之间不直接合并彼此的分支。
- 跨系统变更通过“契约变更 + 各实现变更 + E2E 更新”交付；不能只在一个分支改协议并让其他方适配。
- 本轮不建 MCP、检索 CLI/SKILL 的分支或表面；连接器包内的本机接入 CLI 属于连接器工作流。

## 5. 日常工作流

开始工作前：

1. 确认目标 worktree 的分支和状态；不要在未提交改动上继续叠加别人的修改。
2. 更新 `main` 并变基/合并到当前分支；合并前先解决冲突。
3. 明确改动落在契约、中心、连接器、embedding、Web 还是平台；跨层的先改契约。

开发与提交：

- 一个 worktree 同一时间只由一个写入者或一组明确拆分范围的写入者使用。
- 提交信息与文档用中文；代码标识符和对外协议字段用英文。
- 新增运行时依赖需说明用途与替代方案；不把凭据、测试原文或生产数据提交进仓库。
- 契约变更必须在同一批变更中更新 schema、生成客户端、示例和契约测试。
- 新系统行为需要在 `docs/` 有对应说明；变更完成后更新验收记录。

合并前：

- 变基到最新 `main`。
- 跑与改动相关的本地命令：格式化、lint、类型检查、相关测试；契约变更跑契约测试和生成物检查；涉及跨系统行为时跑相关 E2E。全量测试和异常边界在集成节点或全量验收时执行，不要求每次常规迭代全量运行。
- 确认写入范围之外没有意外修改。
- 使用提交到 `main` 的方式集成；不在功能分支之间互相合并。若使用 PR，至少需要系统负责人评审；契约和鉴权变更需要更严格评审。

合并后：

- 删除已合并分支对应的 worktree 时，先确认没有未提交修改，再执行 `git worktree remove <path>`。
- 其他仍在进行的分支变基到新的 `main`。
- `main` 必须保持可构建；合并的改动需要有关联测试通过记录；全量契约/E2E 在集成节点或全量验收时运行。

## 6. 创建/清理命令

```bash
# 查看已有 worktree
git worktree list

# 从 main 创建新的系统 worktree
git worktree add .worktrees/<name> -b <branch> main

# 一个工作流结束后清理（确认路径和未提交状态后）
git worktree remove .worktrees/<name>
```

设计评审后，`design/mvp-tech` 合入 `main`，其 worktree 即可移除。其他 worktree 在对应工作完成并合入后移除。

## 7. 与其他并行工作的关系

主工作区可能同时在进行整体方案/场景文档的编写。系统 worktree 基于 `main` 的已提交内容创建，不包含主工作区未提交的文件；主工作区提交后，各 worktree 及时变基即可。不要从别人的主工作区复制未提交内容到系统分支，除非该内容已被明确纳入本次设计。

## 8. 验收关联

每个 worktree 的完成定义沿用 [acceptance.md](acceptance.md)：

- 与改动相关的系统测试、必要的 E2E 通过；全量契约/异常边界在集成节点或全量验收时运行。
- 受影响的越权请求被拒绝并留下审计。
- 行为变化有文档和验收记录。
- 没有把未确认的业务规则或协议字段写死在实现中。

MVP 的部署与验证只走本地脚本和真实环境冒烟（[ADR-0007](../adr/0007-mvp-deployment-and-verification-scope.md)）；不要求 GitHub Actions 或 CI 门禁。
