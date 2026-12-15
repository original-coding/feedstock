# 内容 hash 与快照 hash

> 状态：草案，待评审 · 2026-12-15

## 1. 内容 hash

- 算法：SHA-256。
- 对文件的原始字节计算；结果编码为 64 位小写十六进制字符串。
- 连接器在写入本地存储和提交中心前校验内容 hash；中心不接收文件字节，只接收元数据。

## 2. 快照 hash

快照 hash 用于幂等、版本和审计。算法标识：`sha256-jcs-v1`。

### 2.1 进入 hash 的内容

规范化快照由且仅由以下内容组成：

- 项目：`name`、`summary`、排序后的 `tags`。
- 文件列表：按 `path` 排序；每个文件包含 `path`、`content_hash`、`summary`、解析后的 `classification`（L1/L2）。

不进入 hash 的内容：

- `schema_version`、`snapshot_hash`、`snapshot_hash_algorithm`。
- 连接器 ID、请求 ID、请求时间、认证信息。
- 文件提交顺序、标签输入顺序、任何表单/JSON 的原始排版。

### 2.2 规范化规则

- 文本值按输入原样使用：不 trim、不改大小写、不做 Unicode 归一化。
- 标签按 UTF-8 字节序升序排序；不自动去重。
- 文件按 `path` 的 UTF-8 字节序升序排序。
- JSON 对象按 [RFC 8785 JSON Canonicalization Scheme (JCS)](https://www.rfc-editor.org/rfc/rfc8785) 规范化；UTF-8 编码。
- 快照 hash = SHA-256(canonical_json 的 UTF-8 字节)，编码为 64 位小写十六进制字符串。

### 2.3 结构

规范化前的逻辑快照结构：

```json
{
  "project": {
    "name": "alpha",
    "summary": "Alpha project",
    "tags": ["a", "b"]
  },
  "files": [
    {
      "path": "docs/a.md",
      "content_hash": "b6a98d9ce9a2d9149288fa3df42d377c3e42737afdcdaf714e33c0a100b51060",
      "summary": "Alpha doc",
      "classification": "L1"
    }
  ]
}
```

快照清单在提交中心时还携带 `schema_version`、`snapshot_hash` 和 `snapshot_hash_algorithm`，但它们不参与 hash。

### 2.4 固定测试向量

见 [fixtures/snapshot-hash-v1.json](fixtures/snapshot-hash-v1.json)。当前包含：

| 向量 | 说明 | 期望 hash |
| --- | --- | --- |
| `snapshot-v1-alpha` | 英文项目，输入标签/文件乱序 | `b3d7fdba5b5848d8c8de350546db737484f711d0249e725f1bde6ec4e2a34ad2` |
| `snapshot-v1-cn` | 中文项目与路径 | `93632766e6c9ea85276812fa3e36ecbcb1b9852aa62904ede4442353f940d258` |

各实现必须同时通过这两组向量；不得只比较“结构相同”或只比较文件 hash。

## 3. 字段约束草案

以下约束进入 JSON Schema，评审时确认：

- `project.name`：非空、最长 200 字符、不得包含 `/` 或 NUL；不得是 `.` 或 `..`。
- `project.summary`、文件 `summary`：非空、最长 4096 字符。
- `project.tags`：后端最多 128 个，连接器本机接入接口最多接受 10 个；每个非空、最长 64 字符；允许重复，排序后保留重复值。
- 文件 `path`：使用 `/` 分隔的相对 POSIX 路径；不得以 `/` 开头或结尾，不得包含空段、`.`、`..` 或 NUL；最长 4096 字符。
- 文件 `path` 不包含本地磁盘路径；本地磁盘路径只出现在连接器本机接入请求中，不提交中心。
- `classification`：只允许 `L1`、`L2`。
- `content_hash`：64 位小写十六进制 SHA-256。

这些限制属于校验规则，不属于 hash 输入；不合法输入应在接入时拒绝，并给出字段原因，不得被静默归一化、截断或跳过。
