# Domain Docs

工程类 skill 在探索代码库时应如何消费本仓库的领域文档。

## 探索之前先读

- 仓库根目录的 **`GLOSSARY.md`**；或
- 若存在 **`GLOSSARY-MAP.md`**：它指向每个 context 的 `GLOSSARY.md`，读取与当前主题相关的那些。
- **`docs/adr/`**：读取与即将改动区域相关的 ADR。多 context 仓库还要检查 `src/<context>/docs/adr/` 下的 context 级决策。

如果这些文件不存在，**静默继续**。不要提示缺失，也不要主动建议创建。`/domain-modeling` skill（经 `/grill-with-docs` 与 `/improve-codebase-architecture` 到达）会在术语或决策真正确定时按需创建。

## 文件结构

单 context 仓库（大多数仓库）：

```text
/
├── GLOSSARY.md
├── docs/adr/
│   ├── 0001-event-sourced-orders.md
│   └── 0002-postgres-for-write-model.md
└── src/
```

多 context 仓库（根目录存在 `GLOSSARY-MAP.md`）：

```text
/
├── GLOSSARY-MAP.md
├── docs/adr/                          ← 系统级决策
└── src/
    ├── ordering/
    │   ├── GLOSSARY.md
    │   └── docs/adr/                  ← context 级决策
    └── billing/
        ├── GLOSSARY.md
        └── docs/adr/
```

## 使用术语表中的词汇

当输出命名领域概念时（issue 标题、重构提案、假设、测试名），使用 `GLOSSARY.md` 定义过的术语，不要漂移到术语表明确回避的同义词。

如果需要的概念还不在术语表中，这是一个信号：要么你在发明项目不使用的语言（重新考虑），要么存在真实缺口（记录下来交给 `/domain-modeling`）。

## 标记 ADR 冲突

如果你的输出与现有 ADR 矛盾，显式指出，不要静默覆盖：

> _与 ADR-0007（event-sourced orders）矛盾，但值得重新讨论，因为……_
