# T02 Embedding 推理服务

> Status: done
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

## Comments

### 实现提交

- 分支：`t02-embedding`（worktree `.worktrees/02-embedding`，基于 `integration/mvp-v1`）
- 实现提交：`5cba63429a459825a0c096aa9a033149eac5b490`（`feat(embedding): 实现 FastAPI+fastembed 推理服务、镜像与模型对比评测`）
- 集成同步：`00bdc46`（`Merge branch 'integration/mvp-v1' into t02-embedding`，合入 T01 契约补充与契约测试；无冲突）；本 ticket 状态/Comments 的更新提交为分支 tip（`git log -1`）。
- 写入范围：仅 `src/embedding/`、`tests/embedding/`、`docs/embedding.md`、`docs/embedding-eval.md` 与本 ticket；未修改 `spec/`、中心、连接器、Web、`docker/`、根 `.gitignore`。
- 契约对齐：T01 已落 `spec/openapi/embedding-v1.yaml`、`spec/schemas/embedding-{request,response,health}.json`，同步后在分支内可直接对照；实现字段与校验逐项核对一致（字段集合、`additionalProperties:false`、1..64/1..4096、health 无 `schema_version`、problem+json、错误码）。另用 T01 的 JSON Schema 对本服务真实响应（health/embed/422 problem）做 `jsonschema` 校验，全部通过；同步后 `bash scripts/contract-check.sh --skip-impl` → Python 契约测试 210 passed、生成物无漂移（见下）。未发现契约缺口。

### 交付物

- `src/embedding/feedstock_embedding/`：FastAPI + uvicorn + fastembed 服务。`GET /healthz`、`POST /v1/embed`、problem+json（`validation.failed`/`service.unavailable`/`internal.error`）、批量/长度校验、L2 归一化、`model_id`/`model_version`/`dimension`、启动期后台加载（就绪前 503、加载失败保持 503 不降级）、确定性 64 维测试后端、最小披露 JSON 行日志。另含 `python -m feedstock_embedding` 入口与 `predownload`。
- `src/embedding/pyproject.toml` + `uv.lock`（Python 3.12；fastapi/uvicorn/fastembed；dev: pytest/httpx）、`src/embedding/.gitignore`（venv/pycache 不入库）、`src/embedding/README.md`。
- `src/embedding/Dockerfile`：`python:3.12-slim`；uv 从 PyPI 安装；`uv sync --frozen --no-dev`；构建期经 `HF_ENDPOINT` 预下载模型到 `/models/fastembed`（3 次重试 + 60s hub 超时）；运行期 `HF_HUB_OFFLINE=1`；非 root（uid/gid 10001）；`EXPOSE 8080`；`HEALTHCHECK`（标准库 urllib 调 `/healthz`，start-period 60s）；uvicorn 入口关闭 access log。
- `tests/embedding/`：8 个测试文件 + conftest，共 **74 项**；真实模型用例只在本地缓存存在时运行并强制离线，无缓存时给出明确 skip 原因。
- `src/embedding/eval/`：`dataset.json`（16 文档 / 18 查询合成中文回归集）+ `run_eval.py`（每模型独立子进程，召回/延迟/内存/体积/许可证/缓存 revision）。
- `docs/embedding.md`（服务/接口/配置/版本与索引重建语义/运行测试/日志最小披露/偏差遗留）与 `docs/embedding-eval.md`（真实评测结果与分析）。

### 测试与验证结果（本机实际运行，2026-12-15）

```bash
source /home/lightning/work/feedstock/tmp/toolchain/env.sh
cd src/embedding
uv run pytest -q                         # 74 passed in 0.87s（0 skipped）
uv run pytest -q -m real_model -v        # 5 passed, 69 deselected in 0.43s
```

- 真实模型用例（`BAAI/bge-small-zh-v1.5`，model_id/model_version/dimension = `BAAI/bge-small-zh-v1.5` / `bge-small-zh-v1.5-1` / 512，实际推理）：中文相似度“收入”对“收入周报”0.7879 > 对“项目计划”0.4799；同义/简称“回款”→“收入周报”、“周会”→“运营周会纪要”；英文/中英混合“API gateway”“on-call”“K8s 集群扩容”均命中；批量顺序与单条请求一致；5 条均实际执行。
- 确定性后端/边界/错误/日志：`/healthz` 就绪、未就绪（GatedBackend）、加载失败保持 503；批量 64、4096 字符、可配置收紧上限；空列表/超批量/空串/超长/非字符串/缺字段/未知字段/错误 `schema_version`/非法 JSON/非对象/超大请求体→422；problem 结构与不回显文本；`X-Request-Id` 回显/生成/非法替换；500 `internal.error` 与加载失败日志均不含文本、异常消息或内部路径；服务端显式 L2 归一化。
- 本地 uvicorn：`EMBEDDING_PORT=18081 python -m feedstock_embedding` → `/healthz` 200；`/v1/embed` 200，维度 512、范数 1.0、cos(收入,收入周报)=0.7879 > cos(收入,项目计划)=0.4799。
- 同步集成分支（含 T01 契约）后：`uv run pytest` 仍 74 passed；`bash scripts/contract-check.sh --skip-impl` → Python 契约测试 **210 passed** + 生成物无漂移（TS 类型检查/Go 编译通过）；第 3 步跨语言实现向量因连接器/中心 canonical 尚未合入而按 `--skip-impl` 跳过。
- Docker（本机实际构建/运行；因 `$HOME/.docker` 只读，构建时设置 `DOCKER_CONFIG=$PWD/tmp/docker-config`）：
  - `docker build -f src/embedding/Dockerfile -t feedstock-embedding:dev .` 成功（冷缓存 54s；依赖层缓存时 38s；一次因 hf-mirror 瞬时 5xx 触发失败，已加 3 次重试 + 60s 超时后重建成功 70s，其中模型下载 54s）。镜像约 768MB。
  - 启动容器后 `/healthz` → `{"status":"ok","model_id":"BAAI/bge-small-zh-v1.5","model_version":"bge-small-zh-v1.5-1","dimension":512}`；`/v1/embed` 200，512 维、单位范数；cos(回款, 周会纪要)=0.5541 > cos(回款, 项目计划)=0.3715；`user=10001:10001`，HEALTHCHECK 由 starting → healthy；容器日志无请求文本；非法请求返回 422 problem 且 marker 不落日志。验证后已删除测试容器。
  - 构建期模型预下载经 `HF_ENDPOINT=https://hf-mirror.com`（默认，可 `--build-arg` 覆盖）；运行期离线（`HF_HUB_OFFLINE=1`）。
- T09 Compose 兼容性核对（只读查看 `09-platform/docker/compose.yaml`）：其 build args（`HF_ENDPOINT`、`EMBEDDING_MODEL`、`PIP_INDEX_URL`、`UV_INDEX_URL`）、运行时 env（`EMBEDDING_*`、`HF_ENDPOINT`）、`python` 健康检查与 `src/embedding/Dockerfile` 路径均兼容；`uv.lock` 固定 PyPI 制品 URL，`UV_INDEX_URL` 仅尽力而为（镜像源需能到达锁中 URL 或重新生成锁文件）。

### 模型对比评测摘要（详细见 `docs/embedding-eval.md`）

- 环境：2026-12-15 11:47（Asia/Shanghai），i7-14700KF 28 逻辑 CPU / 15 GiB，Python 3.12.13，fastembed 0.10.0，离线缓存，单模型独立子进程；16 文档 / 18 查询（语义召回 7、同义简称 5、英文标识符/中英混合 6）；整轮约 3.8s。
- 指标（Hit@1 / Hit@3 / Recall@3 / MRR）：bge-small-zh 77.8% / 94.4% / 94.4% / 0.863；MiniLM 83.3% / 94.4% / 91.7% / 0.887。
  - 语义召回：两者均 85.7% / 0.929；同义简称：bge 100% / 1.000，MiniLM 60% / 0.692；英文标识符：bge 50% / 0.672，MiniLM 100% / 1.000。
  - 资源：bge 90.8MB、加载 0.12s、单条查询 P50/P95 1.5/2.1ms、批量 16 文档 P50 23.7ms、RSS 207.6/221.3MB；MiniLM 240.5MB、0.71s、3.3/4.1ms、32.5ms、641.5/655.7MB。
  - 缓存快照 revision：bge `46fbe35fd4374a00fee7de77dfddaeb6dd6a2c59`（Qdrant/bge-small-zh-v1.5，mit）；MiniLM `faf4aa4225822f3bc6376869cb1164e8e3feedd0`（Qdrant/paraphrase-multilingual-MiniLM-L12-v2-onnx-Q，apache-2.0）。
- 结论：MVP 默认 `BAAI/bge-small-zh-v1.5`——中文短查询/同义简称更稳，体积/内存约 1/3～1/2、延迟更低；英文缩写（OKR/SLA/Q3 roadmap）弱点由中心 hybrid 的关键词命中部分缓解。**真实业务语料验收未完成**，未跑公开中文基准（如 C-MTEB），结论只代表固定合成回归集与单机资源指标；英文标识符为主或 `Q3 roadmap` 类“英文词查中文摘要”的场景需在真实语料上另评（可考虑别名/关键词增强或重评 MiniLM）。

### 偏差与遗留

1. **实现补充（不改变契约字段）**：可选 `X-Request-Id` 透传/回显（OpenAPI 未声明 header 参数，缺失或非法时自动生成 `req_<32hex>`）；`EMBEDDING_HOST`、`EMBEDDING_LOG_LEVEL`、`EMBEDDING_MAX_BODY_BYTES`（默认 4 MiB）为实现配置。
2. **确定性后端身份**：默认 `deterministic/hash-v1` / `deterministic-hash-v1`（64 维），避免与真实模型向量混淆；显式 `EMBEDDING_MODEL_ID`/`EMBEDDING_MODEL_VERSION` 优先。Compose 会显式注入真实模型 ID，若用 `EMBEDDING_BACKEND=deterministic` 跑 Compose 请同时把这两个变量设为 deterministic 值。
3. **模型版本是声明值**：不自动计算权重 hash；换模型/权重/分词器必须提升 `EMBEDDING_MODEL_VERSION`（或换 `model_id`）并重新生成/回填中心索引（由中心侧 T05/后续执行）；本服务无状态、不做迁移，旧向量不得与新向量混用。运行时 `HF_HUB_OFFLINE=1`，未烘焙的模型会加载失败并保持 503，不静默回退。
4. **长文本**：4096 字符是传输/校验上限；超过模型上下文（bge 约 512 tokens、MiniLM 约 128 tokens）由 fastembed 截断且不报错，未单独评测。
5. **启动加载失败不自动重试**：保持 503，需重启容器；未做多 worker、GPU、并发压测与限流/认证（仅内部网络）。
6. **构建**：Docker Hub 直连不可达，基础镜像用本机已有 `python:3.12-slim`；pypi 可达；hf-mirror 偶发瞬时 5xx（已用重试缓解）。受限环境下 `docker build` 需可写的 `DOCKER_CONFIG`。
7. **日志噪声**：每次 `/healthz` 也记一条 request 日志（Compose 健康检查每 5s 一次），为可观测性取舍；不含任何文本/秘密。
8. **未改中心/连接器/Web/spec**；未实现中心侧索引重建/回填工具（非本 ticket 范围）；T09 的完整 Compose 栈未由本 ticket 启动验证（仅核对配置兼容性并单独验证镜像）。
