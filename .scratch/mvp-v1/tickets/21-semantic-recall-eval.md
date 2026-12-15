# T21 语义检索召回率评测：查询集 + 评测脚本 + 阈值回调 0.50

> Status: in-progress
> Blocked by: 20
> 分支：`t21-semantic-recall-eval`（基于 `main`）
> 写入范围：`scripts/{semantic-recall-eval.py,demo.sh,demo-ui-smoke.cjs}`、`tests/semantic-recall/queries-demo.json`、`src/core/app/config.go`、`docker/compose.yaml`、`scripts/dev-up.sh`、`docs/*`、`.scratch`。

## 背景

用户明确：**语义检索的召回率是重点测试对象**。T20 将默认阈值调到 0.60 虽让 `招聘数据` 只命中 `招聘面试题库`，但属于高精度取向：用演示语料 56 条正例实测，0.60 下 Recall@5 仅 89.3%（漏 `治理`/`收入`/`上线`/`财务`/`预算底稿`/`FAQ` 等）；0.50 下 Recall@5 98.2%、平均返回 4.11、反例命中 1，召回不降且明显少于 0.45（平均 7.21、反例命中 3）。

## 交付

1. **查询集** `tests/semantic-recall/queries-demo.json`：演示语料（12 项目/29 文件）56 条正例（name 12 / short 22 / natural 21 / tag 1）+ 4 条反例；每条 `expected`（主要期望）+ `acceptable`（可接受其它项目）；Recall@k 以 `expected ∪ acceptable` 为准。
2. **评测脚本** `scripts/semantic-recall-eval.py`：
   - live：以演示账号登录，真实调用 `POST /api/v1/search`（`search_mode=semantic`），计算 Recall@1/3/5、strict@5、MRR、零结果率、平均返回、分类召回、反例命中、未命中 top 列表；默认门禁 Recall@5 ≥ 95% 且反例命中 ≤ 2（可调），支持 `--json-out`；
   - sweep：读取部署 DB 的 project/file 向量与 embedding 服务，按当前用户可见性近似模拟同一匹配/排序逻辑，在 0.45/0.50/0.52/0.55/0.58/0.60 下扫描 Recall@5、平均返回、反例命中；`--no-sweep` 可关；`--queries` 支持替换为真实语料查询集；
   - 只依赖 Python3 标准库 + Docker + 部署 CA。
3. **单脚本入口**：`scripts/demo.sh` 新增 `eval` 子命令（`./demo.sh eval`；目标目录快照包含评测脚本与查询集）；帮助/`DEPLOY-INFO`/部署输出同步。
4. **阈值回调**：`DefaultSemanticMinScore`、compose、dev-up 默认 0.60 → **0.50**（保留 T20 的名称/标签检索文本与重嵌入规则）；冒烟断言改为“`招聘数据` 首位为招聘面试题库，相关弱匹配排在其后”（不再要求 0.60 下完全不出现 `数据治理规范`）；语义模式定位召回优先，弱相关项可后续用 hybrid/keyword/过滤收敛。
5. **文档**：新增 `docs/semantic-recall.md`（评测方法、查询集格式、基线/扫描表、阈值选择依据、真实语料扩展、限制）；更新 `README`、`docs/README`、`current.md`、`catalog-search.md`、`deployment.md`、`embedding-eval.md`、`demo.md`、`demo-deploy.md`、`acceptance-record.md`、notes、T20 后续说明。
6. **验证**：Go 集成测试、`SEMANTIC_MIN_SCORE=0.50 bash scripts/e2e.sh --with-gates`、独立演示重部署（`main@` 最新）、`./demo.sh eval` 实测（Recall@5 98.2% / 门禁 PASS）、UI 冒烟 26/26、Windows 检查；期间演示保持可用。

## Comments

（实现后填写）
