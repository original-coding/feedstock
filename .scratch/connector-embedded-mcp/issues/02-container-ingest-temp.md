Status: ready-for-agent
Type: task
Area: deployment
Blocked by: none
Write scope: `scripts/connector-control.sh`（容器 ingest 分支/帮助/清理）、`src/connector/src/cli.ts`（仅移除 `--direct`）、`src/connector/src/ingest.ts`、`src/connector/src/storage.ts`、`src/connector/test/cli.test.ts`、`src/connector/test/ingest-lock.test.ts`（删除/调整）、`src/connector/test/ingest-*.test.ts`、`src/connector/test/storage.test.ts`、`tests/connector/test-control-entry.sh`、`tests/connector/test-container-install.sh`、`.scratch/connector-embedded-mcp/issues/02-container-ingest-temp.md`

# 02 容器 ingest 任务临时目录与移除 direct/跨进程锁

## 背景

按 `.scratch/connector-embedded-mcp/spec.md` §3.4：Linux 容器形态 `ingest` 改为由宿主机 CLI 将请求引用的宿主源文件复制到 `<data>/.ingest-tmp/<任务ID>/`，改写临时请求的 `local_disk_path` 为 `/data/.ingest-tmp/...`，再走原有一次性容器 → 常驻 serve 本地 API；不把宿主文件只读挂载进容器，不再使用 `--direct` 与跨进程项目锁；独立包/Windows 保持直接读宿主路径。

先读 spec 与 issue 03（容器 `ingest` 现有实现）、issue 01（MCP 不影响本任务）、issue 05/上一轮的 `connector-control.sh`/`cli.ts`/`storage.ts` 说明。

## 交付

1. `scripts/connector-control.sh` 容器 `ingest` 重构：
   - 解析请求 JSON 中 `files[].local_disk_path`（沿用/调整现有请求扫描逻辑）：相对路径按 CLI 当前 cwd 解析为宿主绝对路径；`/data` 或 `/data/...` 保持原样；缺失/不可读/目录/非普通文件/非法路径按现有中文错误+下一步报错（退出码约定合理）。
   - 创建任务临时目录 `<data>/.ingest-tmp/<任务ID>/`（`0700`；任务 ID 随机/唯一），把需要转换的宿主源文件复制为唯一文件名（避免重名/路径穿越；如 `<index>-<basename>` 或内容 hash/随机名），确保容器运行 UID 可读（root 安装容器 UID=10001 需 chown/权限处理；非 root 同用户）。
   - 生成临时请求副本，把对应 `local_disk_path` 改写为 `/data/.ingest-tmp/<任务ID>/<临时文件名>`；原始请求文件不被修改；其他字段保持不变；`--request -`（stdin）也支持（先读取/暂存后解析改写）；`/data/...` 路径沿用与 data 目录既有映射。
   - 运行原有一次性容器 → serve 本地 API 的命令（不再传宿主 `-v` 文件挂载；不再传 `--direct`）；输入请求经 stdin；PAT 处理保持不变。
   - 成功/失败/中断清理任务临时目录（trap）；控制入口 `start`/`setup` 时清理 `<data>/.ingest-tmp/` 陈旧残留（不影响正在进行的任务；容器启动前清理安全）；错误路径不遗留半成品/临时文件；磁盘不足/复制失败在启动容器前报错并清理。
   - 更新 `ingest --help`/脚本头部说明：容器形态复制到任务临时目录并改写请求；不再描述宿主只读挂载/`--direct`/跨进程锁。
   - 移除/停止使用 T08 曾加的“宿主文件路径校验/挂载”与“扫描容器”逻辑；保持帮助/错误中文。
2. 移除 `--direct` 与跨进程锁：
   - `src/connector/src/cli.ts`：删除 `--direct` 参数、`runDirectIngest` 及相关导入/帮助说明；`ingest` 仍只调本机 API；保留 setup/ingest 既有行为。
   - `src/connector/src/ingest.ts`：恢复进程内项目锁 Set 语义（同一项目并发 409 `connector.conflict` + `Retry-After: 1`，不同项目并行），移除对 `storage.acquireProjectLock` 的依赖。
   - `src/connector/src/storage.ts`：移除 `locks/` 目录/`acquireProjectLock`/租约实现与 `utimes` 等不再用导入；恢复原存储布局文档注释（`storage/locks` 不再创建/使用）；确认现有 `storage.init`/恢复语义不变。
   - 删除/调整 `src/connector/test/ingest-lock.test.ts`（跨进程锁用例）与 `cli.test.ts` 的 direct 相关用例；保留/补充进程内并发 409、不同项目并行、失败释放测试；更新 `storage.test.ts`（若断言目录/初始化）。
3. 测试更新：
   - `tests/connector/test-control-entry.sh`、`test-container-install.sh`：更新容器 ingest 断言为“复制到 `.ingest-tmp` + 改写请求 + 无宿主挂载 + 清理”；覆盖宿主绝对/相对路径、`/data/...`、stdin、多文件/重名、缺失/目录/不可读、清理/陈旧清理；stub Docker 可断言挂载参数不含宿主文件（只挂载 data/PAT 等）。
   - 确保独立包/Windows/其他命令不受影响；`test-standalone-install.sh`/`test-windows-files.sh` 如受影响做最小更新。
4. 记录 Comments：临时目录命名/清理策略、路径转换规则、权限处理、移除的 direct/lock 项、测试结果、给 T03/T04/T05 的要点（例如文档需删除 `--direct`/跨进程锁/宿主挂载描述；e2e 需覆盖真实容器 ingest 使用 `local_disk_path` 宿主路径成功、`.ingest-tmp` 清理；旧 `--direct` 测试/文档清理）。

## 验收

- 容器 `ingest` 不再把宿主文件挂载进容器；`--direct` 和跨进程 `storage/locks` 不再存在/使用；`<data>/.ingest-tmp/` 任务临时目录按规则创建/改写/清理；宿主机源文件（绝对/相对）被正确复制并在 serve 侧可读；`/data/...` 路径兼容；失败/中断/陈旧清理安全。
- 进程内项目锁 409 并发语义保留；不同项目并行；现有恢复/原子性/安全测试不回归；独立包/Windows 不受影响。
- `cd src/connector && npm test && npm run typecheck`、相关 `tests/connector/test-*.sh` 通过；`bash -n scripts/connector-control.sh` 通过。

## 验证

- `cd src/connector && npm test && npm run typecheck`
- `bash tests/connector/test-control-entry.sh`、`bash tests/connector/test-container-install.sh`、`bash tests/connector/test-standalone-install.sh`、`bash tests/connector/test-windows-files.sh`（受影响项）
- `bash -n scripts/connector-control.sh`
- 在 Comments 记录结果、未覆盖项（真实容器 e2e 由 T05 覆盖）与给下游要点。

## Comments
