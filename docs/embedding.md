# Embedding 推理服务

> 实现：`src/embedding/` · 契约：`spec/openapi/embedding-v1.yaml`、`spec/schemas/embedding-*.json` · 评测：[embedding-eval.md](embedding-eval.md)

## 1. 职责与边界

embedding 服务是 feedstock 自有的无状态推理组件，只做一件事：接收中心的文本批量请求，返回模型身份和 L2 归一化向量。

- **负责**：加载模型、校验请求、推理、返回 `model_id`/`model_version`/`dimension`、健康检查、最小披露日志。
- **不负责**：检索裁决、授权、项目/文件数据存储、索引维护、索引重建编排。模型版本的记录与“换模型需重置数据卷并重新接入”由中心（索引/检索侧）执行；本服务不连接业务数据库，也不调用中心。
- **部署**：独立容器，仅内部网络访问，**无认证**，不对外暴露，不经中心 API 网关暴露；中心通过内部 HTTP 调用（见 `docs/design/systems/embedding.md`、ADR-0008）。

## 2. 接口

事实源是 `spec/openapi/embedding-v1.yaml`。服务不暴露 `/docs`、`/redoc` 或 OpenAPI JSON。

### `GET /healthz`

模型就绪后返回 `200 application/json`：

```json
{"status":"ok","model_id":"BAAI/bge-small-zh-v1.5","model_version":"bge-small-zh-v1.5-1","dimension":512}
```

模型加载完成前（或加载失败）返回 `503 service.unavailable`（`application/problem+json`）。健康响应不带 `schema_version`（运维探针，见 `spec/README.md`）。

### `POST /v1/embed`

请求 `application/json`：

```json
{"schema_version":"1","texts":["收入","收入周报","项目计划"]}
```

- `texts`：1..64 项；每项 1..4096 个 Unicode 码点；必须为字符串。服务端不裁剪、不改写文本。
- 未知字段、缺失字段、类型错误、`schema_version != "1"`、非法 JSON、非对象顶层均返回 `422 validation.failed`。

成功响应 `200 application/json`：

```json
{
  "schema_version": "1",
  "model_id": "BAAI/bge-small-zh-v1.5",
  "model_version": "bge-small-zh-v1.5-1",
  "dimension": 512,
  "vectors": [[0.0123, "..."], ["..."]]
}
```

- `vectors` 与 `texts` 等长且顺序一一对应；每个向量长度等于 `dimension`，元素为有限浮点数，**L2 归一化（单位范数）**。
- 归一化在服务内对所有后端统一执行（fastembed 的模型输出并非全部天然单位范数，例如候选模型 MiniLM 的原始输出范数大于 1；见评测文档）。

### 错误模型

所有错误使用 `application/problem+json`，结构符合 `spec/schemas/problem.json`：`type`、`title`、`status`、`detail`、`instance`、`code`、`request_id`，校验失败带 `errors[{field,message}]`。

| HTTP | `code` | 触发 |
| --- | --- | --- |
| 422 | `validation.failed` | 请求体非法/字段不合法/超批量/超长度/请求体过大 |
| 503 | `service.unavailable` | 模型尚未就绪、加载失败或服务不可用 |
| 500 | `internal.error` | 未预期内部错误；`detail` 固定为 `Internal server error.`，不返回异常信息 |

最小披露约定：

- 错误 `detail` 与 `errors[].message` 只描述规则（如 `Must be at most 4096 characters.`），**不回显输入文本或提交的字段值**；未知字段只回显字段名（有长度上限）。
- `request_id` 每次请求生成（`req_<32 位十六进制>`）。实现允许调用方通过可选 `X-Request-Id`（`^[A-Za-z0-9_.-]{1,128}$`）传入关联 ID，并回显在响应头、problem 的 `request_id`/`instance` 与日志中；该请求头是**实现补充**，未写入 OpenAPI 参数，缺失或非法时自动生成。`instance` 与 `request_id` 同值。
- 成功响应也回显 `X-Request-Id`。

### 实现补充（契约未规定的边界）

- `EMBEDDING_MAX_BATCH` / `EMBEDDING_MAX_TEXT_LEN` 只能**收紧**契约上限（1..64 / 1..4096），启动时校验；非法配置使进程启动失败。
- 请求体上限 `EMBEDDING_MAX_BODY_BYTES`（默认 4 MiB）是防御性限制，超过返回 `422 validation.failed`（`field: "body"`）。
- 只接受 UTF-8 JSON；空请求体、非法 JSON、非对象顶层在解析阶段统一返回 `422 validation.failed`。
- 未知路由/方法由框架默认返回 404/405（非契约接口，不保证 problem 结构）。

## 3. 配置

配置只来自环境变量，启动时解析并校验；`EMBEDDING_BACKEND=deterministic` 仅用于测试。完整表格见 `src/embedding/README.md`，要点：

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `EMBEDDING_HOST` / `EMBEDDING_PORT` | `0.0.0.0` / `8080` | 监听地址与端口 |
| `EMBEDDING_BACKEND` | `fastembed` | `fastembed`（默认）或 `deterministic`（测试） |
| `EMBEDDING_MODEL` | `BAAI/bge-small-zh-v1.5` | fastembed 模型名；Docker 构建期也用它预下载 |
| `EMBEDDING_MODEL_ID` | fastembed：`EMBEDDING_MODEL`；deterministic：`deterministic/hash-v1` | 响应/健康中的 `model_id` |
| `EMBEDDING_MODEL_VERSION` | fastembed：`<模型名末段>-1`；deterministic：`deterministic-hash-v1` | 响应/健康中的 `model_version` |
| `EMBEDDING_CACHE_DIR` | `${HF_HOME:-/models}/fastembed` | 模型缓存目录 |
| `EMBEDDING_MAX_BATCH` | `64` | 单次最大文本数（1..64，只能收紧） |
| `EMBEDDING_MAX_TEXT_LEN` | `4096` | 单条最大字符数（1..4096，只能收紧） |
| `EMBEDDING_MAX_BODY_BYTES` | `4194304` | 请求体上限（1..64 MiB，实现补充） |
| `EMBEDDING_LOG_LEVEL` | `INFO` | 服务日志级别 |
| `HF_ENDPOINT` | 未设置 | 模型下载端点（如 `https://hf-mirror.com`）；仅下载/构建期生效 |
| `HF_HUB_OFFLINE` | 镜像内 `1` | 为 1 时只用本地缓存 |

### 确定性测试后端

`EMBEDDING_BACKEND=deterministic` 提供固定 **64 维**、SHA-256 派生、跨运行/跨平台确定的向量，不加载模型、无网络/磁盘依赖；用于中心/连接器/评测等不依赖真实模型质量的测试（`docs/design/acceptance.md` §3.2）。

- 默认身份为 `model_id=deterministic/hash-v1`、`model_version=deterministic-hash-v1`，**与真实模型身份隔离**，避免测试向量被误当作真实模型向量写入持久索引。
- 若显式设置 `EMBEDDING_MODEL_ID` / `EMBEDDING_MODEL_VERSION`，以显式值为准。注意：Compose 默认会注入真实模型的 `EMBEDDING_MODEL_ID` / `EMBEDDING_MODEL_VERSION`；若要用确定性后端跑 Compose，请同时把这两个变量设为 deterministic 值，避免与真实模型共用身份。
- 真实模型与确定性后端的向量不可混用；本服务不做向量转换。

## 4. 模型、版本与数据生命周期

### 4.1 默认模型

- 服务侧 `model_id`：`BAAI/bge-small-zh-v1.5`；`model_version`：`bge-small-zh-v1.5-1`。
- 运行时：`fastembed 0.10.0`（ONNX Runtime CPU），fastembed 实际拉取的仓库为 `Qdrant/bge-small-zh-v1.5`，模型文件 `model_optimized.onnx`，512 维，许可证 MIT（fastembed 模型元数据）。本次评测缓存快照 revision：`46fbe35fd4374a00fee7de77dfddaeb6dd6a2c59`（见评测文档）。
- 模型、分词器与缓存由镜像构建期固定；运行期离线加载（`HF_HUB_OFFLINE=1`）。
- 评估结论见 [embedding-eval.md](embedding-eval.md)：MVP 默认选 `BAAI/bge-small-zh-v1.5`；**真实业务语料验收未完成**。

### 4.2 `model_id` / `model_version` 的含义

- `model_id`：模型族/仓库名；`model_version`：feedstock 声明的权重与配置版本（**由部署配置声明，不是自动计算的权重 hash**）。
- 默认版本串是 `<模型名末段>-1`；换模型、换权重快照、换分词器或预处理方式时，**必须**同步提升 `EMBEDDING_MODEL_VERSION`（或改用新的 `model_id`），不要复用旧版本串。
- 中心把 `model_id + model_version` 随索引记录，并且只比较同一 `(model_id, model_version)` 的向量；不同模型/版本不混用、不静默回退。
- 本服务无状态，不保存索引，也不提供迁移/回填工具；切换模型或版本后，中心侧需重置数据卷并重新接入（当前版本不保留旧数据兼容，见 [deployment.md](deployment.md) 第 6.4 节与 `docs/current.md` 第 7 节）。

### 4.3 更换模型/权重的操作

1. 选定新模型，更新 `EMBEDDING_MODEL`（以及需要时的 `EMBEDDING_MODEL_ID`、`EMBEDDING_MODEL_VERSION`）。
2. 镜像构建：`docker build -f src/embedding/Dockerfile --build-arg EMBEDDING_MODEL=<模型名> ...`，构建期经 `HF_ENDPOINT` 预下载到 `/models/fastembed`；运行期默认离线，未烘焙的模型会加载失败并使 `/healthz` 保持 503（不会静默回退到别的模型）。
3. 启动后确认 `/healthz` 返回预期的 `model_id`/`model_version`/`dimension`。
4. 中心侧：重置数据卷并重新接入全部项目（新部署直接使用当前 schema）；当前版本不提供回填/重建工具，也不保留旧数据兼容；检索只加载当前 `(model_id, model_version)` 的向量，不混用其他模型的向量。
5. 若更换模型或权重但**忘记**提升版本串，中心会误把不同版本的向量视为同一模型（维度不同会在计算时报错或产生错误结果）——这是运维约束，服务端只能通过健康/日志暴露当前身份，无法替中心判断。

## 5. 运行、测试与构建

### 5.1 本地运行

```bash
bash scripts/setup-env.sh
cd src/embedding
bash ../../scripts/run.sh uv sync
bash ../../scripts/run.sh uv run python -m feedstock_embedding.predownload   # 首次下载默认模型到缓存
bash ../../scripts/run.sh uv run python -m feedstock_embedding
```

启动时在后台线程加载模型，加载完成前 `/healthz` 返回 503；就绪后返回 200。加载失败时记录 `model_load_failed`（只含异常类型），`/healthz` 与 `/v1/embed` 保持 503，不静默降级。

### 5.2 测试

```bash
cd src/embedding
bash ../../scripts/run.sh uv run pytest
```

- 覆盖：`/healthz` 就绪/未就绪/加载失败；`/v1/embed` 批量、维度、单位范数、顺序、确定性；`texts` 数量/长度/类型边界、空列表、缺失字段、未知字段、错误 `schema_version`、非法 JSON、超大批量、超长文本、请求体过大、可配置上限；problem 结构与不回显文本；错误日志不回显；`X-Request-Id` 回显/生成/非法替换；确定性后端与归一化单元；评测指标与数据集完整性；真实模型中文相似度、同义/简称、英文标识符/中英混合、批量顺序与模型身份。
- 真实模型用例使用本地缓存并强制 `HF_HUB_OFFLINE=1`，不触发下载；无缓存时给出 skip 原因（先运行 `predownload`）。本机验收已实际运行，结果见 `docs/acceptance-record.md`。
- 测试位于 `tests/embedding/`；pytest 配置在 `src/embedding/pyproject.toml`（`testpaths` 指向 `../../tests/embedding`），因此从 `src/embedding` 运行。

### 5.3 Docker

```bash
docker build -f src/embedding/Dockerfile -t feedstock-embedding:dev .
docker run --rm -p 127.0.0.1:8080:8080 feedstock-embedding:dev
```

- 基础镜像 `python:3.12-slim`（本机已有，不依赖 Docker Hub 直连）；`uv` 从 PyPI 安装，依赖按 `uv.lock` 冻结安装。
- 构建期预下载模型到 `/models/fastembed`（`HF_ENDPOINT` 可覆盖，默认 `https://hf-mirror.com`）；`PIP_INDEX_URL` / `UV_INDEX_URL` 构建参数与 Compose 对齐（锁文件仍指向 PyPI 制品 URL，镜像源需能到达锁中 URL 或重新生成锁文件）。
- 运行阶段：`HF_HUB_OFFLINE=1`，无网络依赖；非 root（uid/gid 10001）；`EXPOSE 8080`；`HEALTHCHECK` 每 10s 用标准库 `urllib` 探测 `/healthz`（`start-period=60s`）；入口 `python -m feedstock_embedding`，关闭 uvicorn access log（访问日志由服务的 JSON 行日志统一输出）。
- 换模型通过构建参数 `EMBEDDING_MODEL` 并重建镜像；运行时覆盖 `EMBEDDING_MODEL` 不会自动下载模型（离线模式）。
- 受限环境构建提示：若 `$HOME/.docker` 不可写，给 `docker` 指定可写的 `DOCKER_CONFIG` 目录（本机验收时使用仓库 tmp/ 下的临时目录）。

## 6. 日志与最小披露

- 服务日志为 **JSON lines 到 stdout**，仅含元数据：`ts`、`level`、`logger`、`msg`、`event`、`request_id`、`method`、`path`、`status`、`duration_ms`、`texts`（文本条数）、`dimension`、`error_code`、`error_type`、启动/就绪时的 `backend`、`model`、`model_id`、`model_version`、`dimension`、`port`、`max_batch`、`max_text_len`。
- **不记录**：请求文本、原文、响应向量、凭据、ticket、异常消息/堆栈、内部路径、缓存路径、请求体。`texts` 是条数而非内容；`error_type` 只是异常类名。
- `/v1/embed` 与 `/healthz` 每次请求记录一条 `event=request`（4xx 为 WARNING，5xx 为 ERROR）。健康检查轮询会带来周期性 `/healthz` 日志；这是有意的可观测性取舍。
- 未预期异常在请求中间件内捕获并映射为 `500 internal.error`，不向 Starlette/uvicorn 重新抛出，避免 uvicorn 把可能含输入文本的异常消息写进 traceback 日志；仅记录 `error_type`。启动加载失败同样只记录异常类型。
- 错误响应不回显输入文本（见 §2）；`detail` 为固定文案。
- 本机与容器验收均有日志抽查（不含测试文本、异常消息与路径），见 `docs/acceptance-record.md` 与 `tests/embedding/test_errors_logging.py`。

## 7. 评测结论

完整评测（数据集、环境、模型版本、指标、逐查询结果、分析、复现命令、限制）见 [embedding-eval.md](embedding-eval.md)。摘要：

- 固定 18 条合成中文查询（语义召回 7、同义/简称 5、英文标识符/中英混合 6）+ 16 个文档。
- `BAAI/bge-small-zh-v1.5`：Hit@1 77.8%、Hit@3 94.4%、Recall@3 94.4%、MRR 0.863；同义/简称 5/5；英文标识符 3/6。
- `paraphrase-multilingual-MiniLM-L12-v2`：Hit@1 83.3%、Hit@3 94.4%、Recall@3 91.7%、MRR 0.887；同义/简称 3/5；英文标识符 6/6。
- 资源：bge 模型体积 90.8 MB、加载后/峰值 RSS 207.6/221.3 MB、单条查询 P50 1.5 ms；MiniLM 240.5 MB、641.5/655.7 MB、3.3 ms。
- 结论：MVP 默认 `BAAI/bge-small-zh-v1.5`（中文短查询/同义召回更稳、体积与内存约为候选的 1/3～1/2、延迟更低；英文缩写弱点由中心 hybrid 的关键词命中缓解）。**真实业务语料验收未完成**，当前结论只代表固定回归集与资源指标；英文标识符为主的检索场景需另行评估或补充别名/关键词覆盖。

## 8. 偏差、边界与遗留

- **可选 `X-Request-Id`**：契约未声明该请求头（`spec/openapi/embedding-v1.yaml` 无 header 参数），实现按跨组件约定透传/生成并回显；不影响契约字段。
- **`EMBEDDING_MAX_BODY_BYTES`、`EMBEDDING_HOST`、`EMBEDDING_LOG_LEVEL`**：契约未列出的实现配置，均有默认值，不改变默认契约行为。
- **确定性后端身份**：默认独立于真实模型；显式 `EMBEDDING_MODEL_ID` / `EMBEDDING_MODEL_VERSION` 优先（见 §3）。
- **模型版本是声明的**：服务不计算权重 hash，也不强制与缓存快照绑定；换权重需人工提升 `EMBEDDING_MODEL_VERSION`。
- **启动加载是后台进行**：uvicorn 先监听再加载模型，`/healthz` 在加载期返回 503；若编排器在加载期间直接调用 `/v1/embed` 也会得到 503（中心按“embedding 不可用 → 503 service.unavailable”处理，符合契约）。未实现“加载失败自动重试/重新下载”；失败后保持 503，需重启容器。
- **单进程串行推理**：镜像以单 worker 运行；推理调用在服务内串行化（一把锁），健康检查与请求日志不阻塞。未做多 worker/GPU/批调度优化；MVP 数据规模下优先简单部署，资源与超时调优留待部署验收。
- **认证/限流**：无认证、无限流，仅依赖内部网络隔离；不对外暴露。
- **评测限制**：固定小回归集为合成数据；未运行公开中文检索基准（如 C-MTEB）；未在真实业务语料上验收；延迟/内存为单机 CPU 进程内测量，不是并发 HTTP 压测；模型许可证取自 fastembed 模型元数据（bge MIT、MiniLM Apache-2.0），分发前需按实际下载的快照再次核对模型卡与权重条款。
- **模型替换**：已给出构建/版本流程；中心侧重置数据卷并重新接入的运维步骤见 [deployment.md](deployment.md) 第 6.4 节，本 ticket 不修改中心代码。
- **长文本截断**：`texts` 的 4096 字符是传输与校验上限，不是模型上下文长度；超过模型输入上限（bge 约 512 tokens、MiniLM 约 128 tokens）的文本由 fastembed 截断且不报错。摘要通常远短于该上限；超长文本的实际语义行为未在评测中覆盖。
- **构建环境**：Docker Hub 直连不可达，镜像只用本机已有 `python:3.12-slim`；`uv`、Python 包和模型分别经 PyPI、`HF_ENDPOINT` 获取。本机验收构建：冷缓存约 54s；依赖层已缓存时约 38s；模型下载受镜像端点波动影响时约 54–70s（Dockerfile 对预下载做了 3 次重试并放宽 hub 超时）。
