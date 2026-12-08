# Issue tracker: Local Markdown

本仓库的 issue 与 spec 以 markdown 文件形式存放在 `.scratch/`。

## 约定

- 每个功能一个目录：`.scratch/<feature-slug>/`
- spec 为 `.scratch/<feature-slug>/spec.md`
- 实现 issue 一票一文件：`.scratch/<feature-slug>/issues/<NN>-<slug>.md`，从 `01` 开始编号，禁止把所有 ticket 合并成一个文件
- triage 状态记录在每个 issue 文件顶部的 `Status:` 行（角色字符串见 `triage-labels.md`）
- 评论与讨论历史追加到文件底部 `## Comments` 标题下

## 当 skill 说 “publish to the issue tracker”

在 `.scratch/<feature-slug>/` 下新建文件（必要时创建目录）。

## 当 skill 说 “fetch the relevant ticket”

读取引用的文件。用户通常会直接给出路径或 issue 编号。

## Wayfinding operations

供 `/wayfinder` 使用。**map** 是一个文件，**child** 是每个 ticket 一个文件。

- **Map**：`.scratch/<effort>/map.md`（Notes / Decisions-so-far / Fog 正文）。
- **Child ticket**：`.scratch/<effort>/issues/NN-<slug>.md`，从 `01` 编号，问题写在正文。`Type:` 行记录类型（`research`/`prototype`/`grilling`/`task`）；`Status:` 行记录 `claimed`/`resolved`。
- **Blocking**：文件顶部附近写 `Blocked by: NN, NN`。当列出的文件全部为 `resolved` 时，该 ticket 解除阻塞。
- **Frontier**：扫描 `.scratch/<effort>/issues/`，取编号最小的 open、unblocked、unclaimed 文件。
- **Claim**：开始工作前先写 `Status: claimed` 并保存。
- **Resolve**：在 `## Answer` 标题下追加答案，写 `Status: resolved`，然后把 context pointer（要点与链接）追加到 `map.md` 的 Decisions-so-far。
