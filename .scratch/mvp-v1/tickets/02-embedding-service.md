# T02 Embedding 推理服务

> Status: ready-for-agent
> Blocked by: 无
> Branch: `t02-embedding`（worktree `.worktrees/02-embedding`，从 `integration/mvp-v1` 创建）
> 写入范围：`src/embedding/`、`tests/embedding/`、`docs/embedding*.md`；不改中心/连接器/Web/spec（embedding 契约由 T01 落 spec，按 `notes/implementation.md` 第 2、5 节实现）。

## 背景与指针

- 先读：`notes/implementation.md` 第 0、2、5 节；`docs/adr/0008-feedstock-own-embedding-service.md`、`docs/design/systems/embedding.md`、`docs/design/acceptance.md`（L5/检索质量部分）。
- 环境已验证：`fastembed` 支持 `BAAI/bge-small-zh-v1.5`（512 维，L2 归一化），模型经 `HF_ENDPOINT=https://hf-mirror.com` 可下载（缓存在 `tmp/toolchain/hf-cache`，可用 `source tmp/toolchain/env.sh`）；`uv` 可用。

## 交付物

1. `src/embedding/` 服务实现：
   - FastAPI + uvicorn + fastembed；按 `notes/implementation.md` 第 2 节第 5 条与第 5 节实现 `GET /healthz`、`POST /v1/embed`、错误模型（problem+json）、配置项、批量上限、文本长度校验、L2 归一化、模型 ID/版本/维度返回。
   - 模型加载在启动时完成；加载前 `/healthz` 返回 503；请求日志不记录文本/原文/凭据；错误 detail 不回显文本。
   - 确定性测试后端（`EMBEDDING_BACKEND=deterministic`，固定 64 维）仅用于测试。
   - 依赖管理：`pyproject.toml`（或 `requirements.txt` + `uv.lock`），安装/测试命令写清楚；提供 `src/embedding/README.md`。
2. `src/embedding/Dockerfile`：`python:3.12-slim` 基础；安装依赖；构建期预下载默认模型到 `/models`（`HF_ENDPOINT` 可覆盖）；非 root 运行；`HEALTHCHECK`（python urllib 调 `/healthz` 或由 compose 覆盖）；`EXPOSE 8080`；启动 uvicorn。确保 `docker build -f src/embedding/Dockerfile .` 在本机可成功（可缓存模型下载；构建时间控制在合理范围）。
3. 测试（`tests/embedding/`）：pytest 覆盖：
   - `/healthz` 就绪/未就绪；`/v1/embed` 批量、维度、单位范数、顺序对应、texts 数量/长度边界、非字符串、空列表、缺失字段、未知字段、错误 schema_version、超大批量；错误响应符合 problem schema 且不回显文本。
   - 真实模型用例：中文相似度（如 `收入` 更接近 `收入周报` 而非 `项目计划`）、同义/简称查询（如 `回款` vs `收入周报`、`周会`）、英文标识符/中英混合至少一组；记录模型 ID/版本/维度，可跳过条件明确（无模型缓存时给出清晰 skip 原因，但本机验收必须实际跑过）。
   - 确定性后端测试。
4. 模型对比与评测：
   - `src/embedding/eval/` 脚本（可重复）：固定小型中文回归集（含语义召回、同义/简称/英文标识符查询、延迟、内存/体积、许可证说明），对比 `BAAI/bge-small-zh-v1.5` 与 `sentence-transformers/paraphrase-multilingual-MiniLM-L12-v2`；输出结果表到 `docs/embedding-eval.md`（含模型版本、运行时间、指标、结论：MVP 默认 bge-small-zh；明确真实业务语料验收未完成）。实际运行并填写真实结果。
5. `docs/embedding.md`：服务职责、接口、配置、模型版本与索引重建语义（中心只比较同模型版本；换模型需重新接入/重建）、本地运行与测试命令、评测结论链接、日志与最小披露。

## 验收

- `uv run pytest`（或文档命令）全绿，包括真实模型用例（本机实际执行并记录结果）。
- `docker build -f src/embedding/Dockerfile .` 成功；启动容器（或本地 uvicorn）后 `/healthz` 与 `/v1/embed` 可用，中文查询返回合理向量。
- 日志抽查无输入文本、无敏感信息。
- 不修改中心/连接器/Web/spec 文件；如发现契约缺口，在 Comments 说明并通知 lead。

## 完成后

- 更新 ticket `Status: done`，Comments 写分支/提交/命令与结果/评测摘要/遗留。
