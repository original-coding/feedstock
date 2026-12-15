# T05 中心目录、接入处理、嵌入索引与检索

> Status: ready-for-agent
> Blocked by: 04
> Branch: `t05-center-catalog`（worktree `.worktrees/05-center-catalog`，从**集成分支当前 tip**（已含 T04）创建）
> 写入范围：`src/core/canonical/`、`src/core/catalog/`、`src/core/ingest/`、`src/core/search/`（如需可小幅扩展 `src/core/embedclient/`）、`src/surfaces/http/catalog_routes.go`、`ingest_routes.go` 及同包新文件（如 `catalog_handlers.go`、`ingest_handlers.go`、`search_handlers.go`）、`tests/center/` 下新增测试文件（不改 T04 harness）、`docs/` 中目录/检索/接入实现说明（可选，简短）。**不要修改** `src/core/{app,store,model,apperr,audit,auth,users,groups,connectors,policy}/`、T04 的 HTTP 基础文件、T06 的 grants/tickets 文件、`src/cmd/center/main.go`（除非 T04 注释允许；本 ticket 不需要）。

## 背景与指针

- 必读：`notes/implementation.md` 第 0、2、3.1、3.2、3.3、3.4、3.7、3.9 节；`docs/current.md` 第 4、5、7 节；`spec/openapi/center-v1.yaml`（`/projects/detail`、`/projects/update`、`/files/update`、`/search`、`/connector/ingest` 及相关 schema）；`spec/canonicalization.md`、`spec/fixtures/snapshot-hash-v1.json`、`spec/errors.md`；`docs/adr/0002`、`0006`；`docs/design/systems/center.md` 2.2/2.3/3.4。
- 先读 T04 合并后的代码与 `src/core/policy/README.md`、`tests/center/harness_test.go`、`tests/center/run.sh`。可见性/访问状态必须复用 `src/core/policy`；审计写 `src/core/audit`；错误用 `src/core/apperr`；嵌入用 `src/core/embedclient`（Deps.Embedder）；响应辅助用 T04 HTTP 辅助。

## 交付物

1. `src/core/canonical`：快照规范化与 hash（JCS/UTF-8/键排序/字符串转义与 RFC 8785 一致；tags 与 files 按 UTF-8 字节序排序；不 trim/不改大小写/不去重）；`CanonicalSnapshotHash(project, files) (canonicalJSON []byte, hash string, err error)`（或等价 API）；`canonical_test.go` 读取 `spec/fixtures/snapshot-hash-v1.json` 校验两个向量（这是 Go 侧跨语言向量入口：`go test ./src/core/canonical/`）。
2. `src/core/ingest`：
   - 快照校验（JSON 解码在 HTTP 层或此处；注意校验顺序与错误码按 notes 3.4；L3/L4 与高于项目最高密级 → `ingest.unsupported_classification`；空列表 → `ingest.empty_files`；字段约束 → `ingest.invalid_snapshot` 带 `errors`；版本/算法 → `version.unsupported`；hash → `ingest.hash_mismatch`；密级变更 → `ingest.classification_change`）。
   - 权限（owner/admin/项目级 manage_grants 且非 hidden；新项目任意启用用户）、advisory lock 并发冲突、幂等 unchanged、分类/移除/恢复/版本、嵌入（项目摘要 + 本次快照文件摘要，批量；失败回滚 503）、事务原子写（项目、files、file_versions、embeddings、审计 allow）、审计 deny 在失败时可靠写入。
   - 处理接口（`UpdateProjectSummary`、`UpdateFileSummary` 需要的嵌入与事务？可放 `src/core/catalog`；ingest 只做快照）。
3. `src/core/catalog`：
   - 项目详情（可见性、文件列表含 `access_status`、owner/admin 含 hidden 文件、移除文件不返回、审计 `project.view` + 每可见文件 `file.view`；不可见但存在 → 404 + `project.view` deny 审计；不存在 → 404）。
   - 项目/文件 patch（`projects/update`、`files/update`）：权限边界（owner/admin vs manage_grants 不能改 discoverability）、摘要变更重嵌入（失败 503 不落库）、标签校验（≤128、每项 ≤64、非空、保留重复）、discoverability 变更、`updated_at`、审计 `project.update`/`file.update`（成功 allow、失败 deny；不可见 404、可见无权 403）。返回 `ProjectDetail`/`FileDetail`。
4. `src/core/search`：
   - 按 notes 3.3 实现全部：无 q 排序分页；keyword/semantic/hybrid；嵌入查询（同模型过滤、阈值 `Config.SemanticMinScore`）；相关度与排序；`matched_files`/`snippet`/`matched_by`；AND 过滤（connector_id、tag、classification、project_name、path、updated_from/to、access_status）；分页；`access_summary`；可见性（hidden 不泄露、无可见文件项目对非 owner/admin 不返回）；owner/admin 含 hidden；embedding 不可用 → 503；参数校验 → 422。
   - 审计 `search.execute` allow（不记录 q）。
   - 返回 `SearchPage`（schema_version "1"）。
5. HTTP 路由与 handler（填入 T04 的 `catalog_routes.go`/`ingest_routes.go` 或新增同包文件）：
   - `POST /api/v1/projects/detail?project_id=`、`POST /api/v1/projects/update?project_id=`、`POST /api/v1/files/update?file_id=`、`POST /api/v1/search`、`POST /api/v1/connector/ingest`。
   - 用户端点需用户认证（JWT/PAT）；`/connector/ingest` 需连接器凭据 + 用户 PAT（两者都验证；连接器凭据确定 connector_id）；错误 problem+json；request_id；body 上限/严格解码；`/connector/ingest` 对额外字段按 `additionalProperties:false` 拒绝。
6. 测试（新增 `tests/center/` 文件，复用 T04 harness；真实 PG + fake Embedder；用 SQL helper 或 T06 合并后的端点都行，但**不能依赖 T06 的 grants/tickets 端点**——用 SQL 种子授权）：
   - canonical 向量测试（Go）。
   - ingest：创建/更新/unchanged、版本、移除/恢复、权限（owner/admin/manager/普通/跨连接器/不同 owner）、空列表、L3/L4、密级变更、高于项目最高密级、hash 不匹配、错误 schema_version/算法、字段校验、并发冲突、嵌入失败回滚（上一版项目/文件/授权不变）、审计 allow/deny。
   - catalog：详情可见性（hidden/restricted/public、owner/admin/普通/授权）、access_status、patch 权限矩阵与嵌入更新/失败、审计。
   - search：无 q/keword/semantic/hybrid（fake 向量可控）；过滤组合；分页；排序；matched_by/snippet；access_summary；hidden 不出现；无可见文件项目不返回（owner/admin 例外）；非法参数；embedding 不可用 503；审计。
   - 用 `tests/center/run.sh`（可指定端口/DB，避免与 T06 并行测试冲突）跑 `go test ./...` 与 `go test ./src/core/canonical/`；`gofmt`/`go vet`。
7. Comments 记录：分支/提交、测试结果、与 notes/契约的偏差、遗留；若需 `policy` 新辅助函数，说明如何在不改 T04 文件的前提下解决，或通知 lead。

## 验收

- `go test ./src/core/canonical/` 两个向量通过；`go test ./...`（含新集成测试）全绿；`go vet ./...`。
- 所有本 ticket 端点经真实 HTTP 走通，可见性/访问状态/审计符合 notes；越权与 hidden 不泄露；错误码/状态码符合契约。
- 不依赖/不实现 T06 端点；不改其他 ticket 写入范围。
- 完成后尽快合并，供 T06 变基/合并与集成使用。

## 完成后

- 更新 ticket `Status: done`，Comments 写清分支/提交/测试结果/遗留。
