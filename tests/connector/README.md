# 连接器测试说明

连接器的源码、构建与测试都在 `src/connector/` 内；安装后的全局 CLI、安装辅助与实例控制入口的 shell 测试位于仓库根 `tests/connector/`（见下方“全局 CLI 与安装辅助测试”）：

- 测试位置：`src/connector/test/`（`*.test.ts`，Node 内置 test runner + `tsx`）。
- 测试辅助：`src/connector/test/helpers/`
  - `certs.ts`：用 `openssl` 在 `src/connector/tmp/` 临时生成 CA、中心证书、连接器证书（SAN 含 `localhost`、`127.0.0.1`、`::1` 与当前主机非回环 IPv4）。
  - `fake-center.ts`：本地 fake HTTPS 中心，实现连接器协议三个端点：`POST /api/v1/connector/heartbeat`、`POST /api/v1/connector/ingest`、`POST /api/v1/connector/tickets/redeem`；记录请求、维护项目/文件 ID 与一次性 ticket，可注入延迟、错误 problem、连接断开与畸形响应。
  - `https-client.ts`：测试用 HTTPS 客户端（校验测试 CA）。
  - `stack.ts`：临时目录 + fake center + 进程内连接器 + 快照/请求辅助。
  - `tmp.ts`：临时目录工具（全部位于 `src/connector/tmp/`，不依赖系统 `/tmp`）。
- 打包脚本与验证：`src/connector/scripts/package.mjs` + `src/connector/scripts/verify-package.ts`（Linux tar.gz 与 Windows zip；打包测试见 `test/package-*.test.ts`）。

## 运行

```sh
cd src/connector
npm install          # 首次（仅 typescript / @types/node / tsx）
npm test             # pretest 会先 npm run build；随后跑 test/*.test.ts 全部用例
npm run build
npm run package      # 产出 Linux tar.gz 与 Windows zip，下载/校验官方 Node 运行时并执行端到端校验
npm run verify-package   # 重新校验 dist-package/ 下最新 Linux 与 Windows 产物（可用 --linux-only/--windows-only）
```

- 测试不依赖真实中心、数据库、Docker 或外部网络；只依赖 Node 22 与 `openssl`（生成临时证书）和 Linux 文件系统语义。打包测试只验证运行时选择、校验和解析、镜像/离线逻辑、入口脚本与包内容规则，不访问网络；实际运行时下载/校验由 `npm run package` 执行。
- 每次测试运行会在 `src/connector/tmp/` 创建临时目录（已 gitignore），用例结束清理。
- 非回环来源用例需要主机存在非回环 IPv4；若没有会自动跳过（`t.skip`），其余用例不跳过。

## 用例分组

| 文件 | 覆盖 |
| --- | --- |
| `canonical.test.ts` | `spec/fixtures/snapshot-hash-v1.json` 两向量（规范化快照、canonical JSON、hash）、标签/文件乱序与请求元数据不影响 hash、UTF-8 字节序排序、JCS 转义/键排序、`projectKey` |
| `config.test.ts` | 配置加载/必填项/默认值/相对路径解析/URL 与端口校验/未知字段/错误不泄露凭据 |
| `validation.test.ts` | 本机接入请求校验顺序与字段约束、路径/项目名/回环判定、中心响应校验 |
| `problem-logger.test.ts` | problem 结构与标题、中心 problem 清洗与透传/回退映射、`X-Request-Id` 解析、Logger JSON lines |
| `storage.test.ts` | 目录布局、blob 原子写/复用/损坏重写/hash 不匹配/源不可读、manifest 不可变、current/pending 原子写、各类 pending 恢复、`writeFileAtomic` 失败清理 |
| `ingest-positive.test.ts` | 创建（独立手写 canonical JSON 对照）、密级继承/默认 L2、L1 项目拒绝更高密级、更新与历史保留、幂等且与顺序/格式/请求 ID 无关、移除/重新出现恢复同一 `file_id`、中心错误透传（409/422/401/403/503）且 `current` 不变、畸形成功响应/快照 hash 不一致不切换、中心断开重试、错误 PAT 透传 |
| `ingest-negative.test.ts` | 非回环拒绝（含伪造 `X-Forwarded-For`/`Forwarded`/`X-Real-IP`）、回环忽略转发头、认证组合、本地校验全表（结构/版本/空列表/L3/L4/字段/路径/标签/重复 path/本地源缺失或不可读/hash 不匹配）、密级变更、校验优先级、`X-Request-Id` 回显/生成、无 CORS 与 404 方法处理 |
| `ingest-concurrency.test.ts` | 同项目处理中 409 立即返回、不同项目并行、中心确认前不切 `current`、失败后锁释放 |
| `ingest-recovery.test.ts` | 中心确认后切 `current` 前“崩溃”重启恢复（不重复提交）、启动恢复（submitted/prepared/缺清单/损坏/`tmp` 清理）、并发读者观察原子切换始终一致 |
| `fetch.test.ts` | 成功流式返回完整字节与全部响应头/CORS/`Content-Disposition`、仅一次核销且不回传下载结果、中心拒绝映射（invalid/expired/used/503/凭据）、请求校验、blob 缺失/篡改失败且不返回数据、并发一次性核销、核销响应不匹配/畸形、Range 忽略与无 ZIP/多文件、CORS 预检/允许/不允许来源、更新后仅返回当前版本 |
| `heartbeat.test.ts` | 启动即报与字段/周期、失败日志与重试、期间接入/取数可用、中心宕机恢复 |
| `cli.test.ts` | CLI 仅暴露 ingest/help/version、文件/stdin/`--pat`/`FEEDSTOCK_PAT` 端到端、退出码 0/1/2、错误不泄露 PAT/凭据、`dist/server.js` 进程启动/服务/优雅退出/JSON 日志 |
| `sensitive.test.ts` | 日志、problem、响应头不含 PAT/连接器凭据/ticket/请求体/文件内容/本地路径；请求 ID 注入无效；日志仅元数据 |
| `setup-*.test.ts` | 终端 setup：交互/非交互、登录/改密、PAT/连接器创建与复用、所有权、CA 指纹/系统信任、自动签发/已有证书、预检、PAT 文件与 ingest 优先级、脱敏 |
| `package-runtime.test.ts` | 运行时版本固定、官方 SHASUMS256 解析、镜像解析与离线模式、下载 URL 拼装 |
| `package-entries.test.ts` | Linux wrapper 与 Windows launcher 的行为（setup/serve/ingest 分发、带空格参数、退出码、缺失运行时）；`.cmd`/`.ps1` 与 launcher 内容 |
| `package-inspect.test.ts` | 包内容禁止项（node_modules、测试、源码、秘密、VCS/临时文件） |

## 全局 CLI 与安装辅助测试

`tests/connector/test-global-cli.sh`（在仓库根运行；仅依赖 bash 与 coreutils，不访问网络、不启动 Docker/中心，临时文件位于仓库 `tmp/` 并在结束时清理）：

```sh
bash tests/connector/test-global-cli.sh
```

- 覆盖 `scripts/connector-cli.sh` 全局 dispatcher：无参数/`--help`/`-h`/`help`/`help <命令>`/`<命令> --help`/`--version` 的退出码与中文输出（含示例、`--home`、`--json`）、未知命令/参数退出 2；实例选择顺序 `--home` > `FEEDSTOCK_CONNECTOR_HOME` > 当前实例指针 > 默认安装目录；`--home`/环境变量不改写指针；指针权限（目录 0700、文件 0600）与非法指针（符号链接、相对路径、多行、空内容、NUL、非规范路径、非法安装）拒绝且给出下一步；`use` 校验/原子更新指针（拒绝符号链接与相对路径）；参数转发（含空格、`--` 后 setup 参数、`ingest --request`）、退出码透传与 `--json` stdout 纯净。
- 覆盖 `scripts/connector-cli-install.sh` 安装辅助：root/普通用户默认位置与 `--cli-dir`、目标不存在/本项目 marker 自动更新/未知同名文件冲突（伪 TTY 交互询问 y 替换、n 或空回车取消、非交互拒绝并提示 `--cli-dir`/`--force-cli`、`--force-cli` 覆盖、符号链接不写穿）、`--non-interactive`、PATH 提示（不修改 profile）、版本占位符替换、`GLOBAL_CLI_PATH` 写入 `install.env`、指针更新及 `check`/`path`/`write-pointer`/`path-hint` 子命令；并验证安装器 `source` 后在 `set -euo pipefail` 下调用 `connector_cli_install`。
- 对 `src/connector/windows/feedstock-connector-cli.cmd`（ASCII + CRLF）与 `feedstock-connector-cli.ps1`（UTF-8 BOM + CRLF）做静态断言：marker、编码、中文帮助、实例选择/安装目录校验/指针校验/`use`/转发/退出码映射、无 secrets；Windows 原生执行保留人工验收（见 `docs/windows-connector-acceptance.md`，由文档任务整理）。
- 伪 TTY 交互用例需要 util-linux `script`；缺失时跳过并在输出中标注，其余用例不受影响。

## 手动验证

```sh
cd src/connector
npm run package
# 产物：dist-package/feedstock-connector-0.1.0-linux-x64.tar.gz 与 feedstock-connector-0.1.0-windows-x64.zip
# 解压后可直接：
dist-package/verify-linux/feedstock-connector-0.1.0-linux-x64/bin/feedstock-connector --version
```

打包验证（`scripts/verify-package.ts`）会自行生成临时证书、启动 fake HTTPS 中心：Linux 包完成 `setup`（非交互）→ 生成配置 `serve`/心跳/`ingest` → 停止与日志脱敏，以及 `serve`/`ingest`（created/unchanged）/ticket 核销取数流程；Windows 包检查归档结构、运行时/文件哈希、官方校验和链、入口脚本与 launcher 转发（宿主 Node），Windows 原生执行明确标记跳过。仓库根 `bash scripts/package-connector.sh` 另产出 `tmp/connector-package/` 摘要并支持 `--smoke`。
