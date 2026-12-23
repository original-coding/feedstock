Status: done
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

### 实现记录（E02）

#### 1. 容器 `ingest`（`scripts/connector-control.sh`）

- **流程**：宿主机先用镜像内 node helper（`--entrypoint node --network none`，仅 stdin/stdout，无任何 `-v` 挂载）解析请求 JSON，输出去重后的 `files[].local_disk_path`；宿主机校验/规划后把需转换的宿主普通可读文件复制到 `<data>/.ingest-tmp/<任务ID>/`，再调用第二个 node helper 生成请求临时副本（原请求字节 + NUL + 原路径/容器路径对），最后经原有一次性容器 `ingest --config /data/connector.json --request - --pat-file ...`（stdin 传入改写后请求）走常驻 serve 本地 API。不再传宿主文件只读挂载、不再传 `--direct`。
- **任务目录/命名**：`<data>/.ingest-tmp/task.XXXXXXXX`（`mktemp -d` 随机任务 ID，`0700`），内含 `.owner-pid`（`0600`，控制入口 PID）与复制文件 `NNNN-<清洗后的源 basename>`（`0600`；序号前缀保证不同目录同名文件不冲突；源 basename 非 ASCII 字符替换为 `_`、截断 80 字符；重复 `local_disk_path` 只复制一次）。`.ingest-tmp` 根目录 `0700`；任务清理后根目录保留为空目录，避免与并发任务创建竞态。
- **权限**：非 root 安装下任务目录/复制文件与宿主用户（=容器 UID）一致；`HOST_UID=0` 且 `CONNECTOR_UID!=0`（root 安装，容器 UID 通常 10001）时，CLI 将 `.ingest-tmp` 根、任务目录、`.owner-pid` 与每个复制文件 `chown "$CONNECTOR_UID:$HOST_GID"`，复制文件统一 `chmod 0600`，保证 serve 容器可读。
- **路径转换**：`/data`、`/data/...` 保持原样（要求规范路径）；相对路径按控制入口当前工作目录 `readlink -m` 解析为宿主绝对路径；其余绝对宿主路径要求规范化（拒绝 `.`、`..`、`//`、末尾 `/` 与含控制字符）并解析符号链接：链接到真实普通文件则复制真实内容（临时文件名取真实 basename），悬空链接按“不存在”、链接到目录按“目录”报错；缺失/不可读/目录/非普通文件在启动 ingest 容器前给出中文错误+下一步（缺失/不可读退出 1，目录/非普通文件/非法路径/非法 JSON 退出 2）。宿主系统路径不再做挂载黑名单（不再挂载进容器，复制遵循调用用户读权限）；`/data/` 等非规范路径仍拒绝。用户原始请求文件不修改；常规请求字段/顺序保留（仅 JSON 重新序列化）。
- **清理**：`EXIT`/`INT`/`TERM`/`HUP` trap 清理任务目录与宿主临时目录；成功、失败（复制失败/磁盘不足/容器非零退出）与中断（TERM 测试）均清理，只删除本次任务目录，不触碰 `data/` 其他内容。`start`/`setup`（容器形态）调用 `cleanup_stale_ingest_tmp`：仅遍历 `.ingest-tmp/` 一级条目，`.owner-pid` 仍存活的目录保留；无存活持有进程且 mtime 超过 1 小时（`INGEST_STALE_SECONDS=3600`）的目录/条目删除。正在运行的任务用存活 PID 保护（PID 复用会保守保留，等该 PID 退出后再按年龄清理）。
- **前置检查**：解析 helper（非法 JSON 在启动 ingest 容器前失败）；路径校验；复制前按 `df -Pk <data>` 估算可用空间（不足时报“空间不足”，不启动 ingest 容器）；复制失败报“复制源文件失败”并清理；空间/复制错误均不含请求内容或 PAT。
- **兼容**：请求无 `local_disk_path` 时仍解析校验 JSON，但不创建任务目录、不改写、原样经 stdin 传入；仅 `/data` 路径同理。独立包/Windows 分支未改动，仍直接读取宿主 `local_disk_path`。
- **帮助/头部**：更新 `ingest --help` 与脚本头部，说明任务临时目录复制/改写、相对路径、`/data` 保持原样、无宿主挂载、经 serve 本地 API、清理与陈旧清理；不再出现宿主只读挂载/`--direct`/跨进程锁描述。

#### 2. 移除 `--direct` 与跨进程锁

- `src/connector/src/cli.ts`：删除 `--direct` 参数/解析、`runDirectIngest`、相关 imports（CenterClient/IngestService/Logger/ProblemError/generateRequestId/Storage/existsSync）与帮助文字；`ingest` 只走本机 API。`--direct` 现在按未知选项退出 2（不保留兼容别名）。
- `src/connector/src/ingest.ts`：恢复进程内 `Set` 项目锁与 `isLocked`；同一项目并发仍 409 `connector.conflict` + `Retry-After: 1`，不同项目并行，失败/完成释放。
- `src/connector/src/storage.ts`：删除 `locksDir`/`lockPath`/`acquireProjectLock`/租约/`utimes`/`ProjectLock*` 接口与 `locks/` 布局注释；`storage.init` 不再创建 `locks/`。
- `src/connector/test/ingest-lock.test.ts` 删除；`storage.test.ts` 期望改成不创建 `locks/` 且无 `lockPath`；`ingest-concurrency.test.ts` 增加断言 `storage/locks` 不出现；`cli.test.ts` 删除 direct 用例并断言 `--direct` 不再出现在帮助且按未知选项拒绝。
- 约束未变：不改业务校验/hash/manifest/恢复语义；`.ingest-tmp` 位于 `data/` 根，不进入 `storage/`、manifest 或 fetch。

#### 3. 测试与结果

- `cd src/connector && npm test`：194 pass / 0 fail（`ingest-concurrency.test.ts` 覆盖进程内 409、不同项目并行、失败释放；`ingest-lock.test.ts` 已删）。
- `npm run typecheck`：通过。
- `bash tests/connector/test-container-install.sh`：410 pass / 0 fail。覆盖：帮助；混合绝对/相对/重复/同名/含空格与冒号/符号链接/data 内宿主文件与 `/data` 路径；`.ingest-tmp` 快照内 7 个唯一宿主路径复制、文件名唯一、目录 `0700`、文件 `0600`、内容一致、其余请求字段保留；stdin 请求；仅 `/data` 与无 `local_disk_path`；缺失/目录/符号链接/尾随斜杠/`..`/控制字符/非法 JSON/不可读/FIFO；stub `df` 磁盘不足、stub `cp` 复制失败、ingest 容器失败退出码与清理；全局 CLI `--home`；stub Docker 断言无宿主源文件 `-v`、无 `--direct`、仅 data 挂载。
- `bash tests/connector/test-control-entry.sh`：503 pass / 0 fail。覆盖：帮助文案；宿主绝对/相对/重复路径复制改写与无宿主挂载/无 `--direct`；stdin 宿主路径；`/data` only；缺失/目录/非法 JSON；`.owner-pid` 存活保护与 1h 年龄的陈旧清理（`start`/`setup`）；root 安装 fake `chown` 调用（`10001:0`）与 `0700`/`0600`；TERM 中断清理；无 `storage/locks`。
- `bash tests/connector/test-standalone-install.sh`：271 pass / 0 fail；`test-windows-files.sh`：102 pass / 0 fail；`test-global-cli.sh`：661 pass / 0 fail；`bash -n scripts/connector-control.sh` 通过；`git diff --check` 无问题。

#### 4. 给下游的要点

- **T03（download/mcp config）**：`scripts/connector-control.sh` 的 ingest 工具函数位于 `cmd_ingest_standalone` 之后、`cmd_ingest_container` 前后；`download` 可复用 `docker_raw`/`ensure_docker_config` 与“任务临时目录 + 宿主原子复制”模式，但 `.download-tmp` 的清理/陈旧策略另定。`connector-cli.sh` 与 `--json` 白名单本任务未改。
- **T04（文档）**：需删除/改写以下旧描述：`docs/connector.md`（`locks/<projectKey>/`、`--direct`、宿主只读挂载、§4.1/§152/§532 与目录布局）、`docs/connector-container.md`、`docs/connector-setup.md`、`docs/deployment.md`、`docs/data-governance.md`、`docs/acceptance-record.md`、`src/connector/README.md`、`tests/connector/README.md`；新 ADR 0013 记录容器 ingest 临时目录/移除 direct/锁。`docs/connector.md` 应描述 `<data>/.ingest-tmp/<任务ID>/`、复制/改写、相对路径、`/data` 保持原样、无宿主挂载、陈旧清理与空根目录。
- **T05（e2e/验收）**：实栈需覆盖：真实容器下宿主绝对/相对 `local_disk_path` 接入成功；`.ingest-tmp` 任务目录在成功后清空（根目录可保留为空）；`data/storage` 无 `locks/`；无 `--direct`/无宿主源文件挂载；`/data/...` 兼容；root 安装下容器 UID 可读复制文件。旧 `--direct`/跨进程锁/宿主挂载测试与文档已删除或改写。
- **未覆盖/说明**：真实镜像/真实容器 e2e 未在本任务运行（stub Docker 实际执行了 node helper 脚本，并按真实 `-v` 参数快照 `.ingest-tmp`）；root 安装用 fake `chown` 验证调用与权限位，未在真实 root 安装实跑；磁盘不足/复制失败用 stub `df`/`cp` 模拟；`.ingest-tmp` 空根目录保留是设计选择；stale 清理的 PID 复用保守保留策略见上。另修复 `test-control-entry.sh` 既有 `assert_no_secrets` 未定义问题（补齐后原有 fallback 特殊字符断言实际执行并通过）。
