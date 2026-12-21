# feedstock embedding 服务

feedstock 自有的 embedding 推理服务：Python 3.12 + FastAPI + uvicorn + fastembed，对外（仅内部网络、无认证）提供：

- `GET /healthz`：模型就绪状态与模型身份；
- `POST /v1/embed`：批量文本向量（1..64 条，每条 1..4096 字符，L2 归一化）。

接口事实源是 `spec/openapi/embedding-v1.yaml` 与 `spec/schemas/embedding-*.json`；服务说明、配置、模型版本与重建语义见仓库 `docs/embedding.md`，模型对比评测见 `docs/embedding-eval.md`。

## 目录

```
src/embedding/
  pyproject.toml / uv.lock    依赖与锁定版本（Python 3.12）
  Dockerfile                  镜像构建（构建期预下载模型、非 root、HEALTHCHECK）
  feedstock_embedding/
    app.py                    FastAPI 应用、路由、错误与请求日志
    config.py                 环境变量与契约上限
    backends.py               fastembed 真实后端 + deterministic 测试后端
    service.py                就绪状态、推理串行化、L2 归一化
    validation.py             /v1/embed 请求校验（不回显文本）
    errors.py                 problem+json 构造
    logging_setup.py          最小披露 JSON 行日志
    __main__.py               python -m feedstock_embedding
    predownload.py            构建期模型预下载
  eval/
    dataset.json              合成中文回归集（非真实业务语料）
    run_eval.py               模型对比评测脚本
tests/embedding/              pytest（含真实模型用例；无模型缓存时明确 skip）
```

## 本地运行

```bash
bash scripts/setup-env.sh
cd src/embedding
bash ../../scripts/run.sh uv sync                                                      # 创建 .venv 并安装依赖
bash ../../scripts/run.sh uv run python -m feedstock_embedding.predownload             # 下载默认模型到缓存（首次需要）
bash ../../scripts/run.sh uv run python -m feedstock_embedding                         # 监听 0.0.0.0:8080
```

默认模型缓存目录是 `${HF_HOME:-/models}/fastembed`；本机开发时 `HF_HOME` 指向共享工具链缓存。下载通过 `HF_ENDPOINT`（本机为 `https://hf-mirror.com`）。

验证：

```bash
curl -s http://127.0.0.1:8080/healthz
curl -s -X POST http://127.0.0.1:8080/v1/embed \
  -H 'Content-Type: application/json' \
  -d '{"schema_version":"1","texts":["收入","收入周报","项目计划"]}'
```

## 测试

```bash
cd src/embedding
uv run pytest                 # 从 src/embedding 运行；测试位于 ../../tests/embedding
uv run pytest -m "not real_model"   # 只跑确定性后端测试（不依赖模型缓存）
```

- 真实模型用例使用本地已缓存模型并强制 `HF_HUB_OFFLINE=1`，不会下载；缓存不存在时以清晰原因 skip。先执行 `uv run python -m feedstock_embedding.predownload`。
- 确定性后端：`EMBEDDING_BACKEND=deterministic`，固定 64 维，默认 `model_id=deterministic/hash-v1`、`model_version=deterministic-hash-v1`，仅用于测试。

## 评测

```bash
cd src/embedding
uv run python eval/run_eval.py --offline                      # 两个候选模型（缓存已存在）
uv run python eval/run_eval.py                               # 允许经 HF_ENDPOINT 下载模型
uv run python eval/run_eval.py --offline --json-out ../../tmp/embedding-eval.json
```

结果与分析见 `docs/embedding-eval.md`。

## Docker

构建上下文为仓库根：

```bash
docker build -f src/embedding/Dockerfile -t feedstock-embedding:dev .
docker run --rm -p 127.0.0.1:8080:8080 feedstock-embedding:dev
```

- 构建期通过 `HF_ENDPOINT`（默认 `https://hf-mirror.com`，可 `--build-arg HF_ENDPOINT=...` 覆盖）把模型预下载到 `/models/fastembed`；运行期设置 `HF_HUB_OFFLINE=1`，不再访问网络。
- 运行用户为非 root（uid/gid 10001），`EXPOSE 8080`，`HEALTHCHECK` 每 10 秒探测 `/healthz`（`start-period=60s`）。
- 换模型：`--build-arg EMBEDDING_MODEL=<fastembed 模型名>` 重新构建（运行期默认离线，未烘焙的模型会加载失败并使 `/healthz` 保持 503）；更换模型后需按 `docs/embedding.md` 的版本/重建语义处理中心索引。
- 若构建机 `$HOME/.docker` 不可写（如受限环境），给 `docker` 指定可写的 `DOCKER_CONFIG` 目录。

## 配置

| 环境变量 | 默认值 | 说明 |
| --- | --- | --- |
| `EMBEDDING_HOST` | `0.0.0.0` | 监听地址 |
| `EMBEDDING_PORT` | `8080` | 监听端口 |
| `EMBEDDING_BACKEND` | `fastembed` | `fastembed` 或 `deterministic`（仅测试） |
| `EMBEDDING_MODEL` | `BAAI/bge-small-zh-v1.5` | fastembed 模型名；Docker 构建期也用它预下载 |
| `EMBEDDING_MODEL_ID` | 见 `docs/embedding.md` | 响应中的 `model_id`；默认 fastembed 取 `EMBEDDING_MODEL`，deterministic 取 `deterministic/hash-v1` |
| `EMBEDDING_MODEL_VERSION` | 见 `docs/embedding.md` | 响应中的 `model_version`；默认 fastembed 为 `<模型名末段>-1`，deterministic 为 `deterministic-hash-v1` |
| `EMBEDDING_CACHE_DIR` | `${HF_HOME:-/models}/fastembed` | 模型缓存目录 |
| `EMBEDDING_MAX_BATCH` | `64` | 单次最大文本数；只能收紧（1..64） |
| `EMBEDDING_MAX_TEXT_LEN` | `4096` | 单条最大字符数（Unicode 码点）；只能收紧（1..4096） |
| `EMBEDDING_MAX_BODY_BYTES` | `4194304` | 请求体上限（4 MiB，防御性扩展） |
| `EMBEDDING_LOG_LEVEL` | `INFO` | 服务日志级别 |
| `HF_ENDPOINT` | 未设置 | 模型下载端点；仅在下载/构建期生效 |
| `HF_HUB_OFFLINE` | 镜像内 `1` | 1 时只用本地缓存；本地无缓存时需取消或先 predownload |
