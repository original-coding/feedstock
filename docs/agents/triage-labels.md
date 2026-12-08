# Triage Labels

这些 skill 用五个 canonical triage 角色沟通。本文件把角色映射到本仓库 issue tracker 实际使用的字符串。

| mattpocock/skills 中的标签 | 本仓库使用的标签 | 含义 |
| --- | --- | --- |
| `needs-triage` | `needs-triage` | 维护者需要评估该 issue |
| `needs-info` | `needs-info` | 等待报告者补充信息 |
| `ready-for-agent` | `ready-for-agent` | 规格完整，可交给 AFK agent |
| `ready-for-human` | `ready-for-human` | 需要人类实现 |
| `wontfix` | `wontfix` | 不会处理 |

当 skill 提到某个角色（例如 “apply the AFK-ready triage label”）时，使用表中对应的字符串。

本仓库使用 local markdown tracker，因此这些字符串作为 issue 文件的 `Status:` 值。

需要换词表时，直接修改“本仓库使用的标签”列。
