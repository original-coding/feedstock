Status: done
Type: task
Area: deployment
Blocked by: none
Write scope: `scripts/install-connector.sh`（仅移除 SKILL 相关）、`scripts/package-connector-container.sh`、`scripts/package-connector.sh`、`src/connector/scripts/package.mjs`、`src/connector/scripts/verify-package.ts`、`src/connector/src/setup.ts`、`src/connector/windows/**`、`src/connector/test/**`、`tests/deploy/**`（仅因移除 SKILL 必须调整的断言）

# 06 清理连接器包中的 SKILL

## 背景

规划 `.scratch/connector-global-cli/spec.md` 将连接器安装与 Agent SKILL 交付拆分：连接器包只交付连接器运行时/安装器/全局 CLI，不再包含、安装或更新 SKILL；SKILL 独立发布（T07）。本任务先从所有连接器包、安装/升级流程、setup 与验证中移除 SKILL 依赖，为 T03/T04/T05 的安装器改造清场。

先读 `.scratch/connector-global-cli/spec.md` 第 2、5.1、6（T06）节，以及 `tmp/notes/connector-global-cli/` 下的探索笔记（若存在）。

## 交付

- `scripts/package-connector-container.sh`：
  - 不再调用 `scripts/package-skills.sh`、不复制/解压/校验 `skills/`；移除清单/包校验中的 skills；`package-info.txt` 的 `contents` 不再写 skills；注释/帮助同步。
- `scripts/package-connector.sh`：
  - 从 Windows/Linux 包结构断言与所需文件中移除 `skills/`；任何依赖 skills 的检查同步删除。
- `src/connector/scripts/package.mjs`：
  - 移除 `stageSkills` 及其调用；不再把 skills 放进 Linux/Windows staging；`stageCommon` 保持 dist/docs/README/config.example 等；在包禁止项/校验中明确禁止 `skills/`（可加入 `FORBIDDEN_SEGMENTS` 或包级断言，注意避免误伤正常字段/文件名；Linux/Windows 包都不得含 `skills/`）。
  - 保留现有运行时下载/哈希/构建/验证逻辑与 Windows 额外条目机制。
- `src/connector/scripts/verify-package.ts`：
  - 移除 `skills/` 必需条目与 `installDir/skills` 断言；移除 `FEEDSTOCK_CONNECTOR_SKIP_SKILLS` 相关设置；新增/保留断言：包内（Linux/Windows）不得含 `skills/`；现有客户端/setup/serve/ingest/取数/安全扫描验证继续通过。
- `src/connector/src/setup.ts`：
  - 删除 `installBundledSkills`（及 `FEEDSTOCK_CONNECTOR_SKIP_SKILLS` 分支/调用、相关未用 import）；setup 不再向 `<install-dir>/skills` 写入任何内容，也不因缺少 skills 而失败；不改变其他 setup 行为与输出中的秘密约束。
- `scripts/install-connector.sh`（容器安装器）：
  - 移除 SKILL 预检、复制/替换、信息输出/帮助/安装总结与 `SKILLS_DIR` 字段；升级时如 `<install-dir>/skills` 存在则移除（spec：不保留旧布局）。
  - 本任务不做全局 CLI/安装器大改（T03 负责）；保持容器安装器现有功能可用。
- `src/connector/windows/install-connector-windows.ps1`、`uninstall-connector-windows.ps1`：
  - 移除 `Update-Skills`、skills 预检、`SkillsDir`/`SKILLS_DIR`、`install-info` 与输出中的 skills、`FEEDSTOCK_CONNECTOR_SKIP_SKILLS` 设置；升级/卸载时清理旧 `<InstallDir>\skills`（升/卸逻辑注意 T05 还会改造，保持最小改动）。
- 测试断言：
  - `src/connector/test/package-*.test.ts`（以及任何 setup/package 测试）如断言 skills 或 `SKIP_SKILLS`，改为断言不含/不安装 skills；新增无 skills 包内容断言。
  - `tests/deploy/run_deploy_verification.py`、`tests/deploy/run_offline_package_verification.py`、`scripts/e2e-installers.sh` 中因移除 skills 必然失败的断言做最小同步（列出查找的 skills/技能目录/retrieval 等），其他安装器/CLI 断言留给 T08；在 Comments 注明改动了哪些断言。
  - `scripts/package-skills.sh` 不属本任务（T07 改造）；本任务只确保连接器打包不再依赖它。
- 不编辑 `docs/*` 与 `.agents/**`（T08/T07 负责）；但请在 Comments 列出需要 T08 更新的文档/旧布局说明。

## 验收

- 连接器 Linux 容器包、Linux 独立包、Windows 包均不包含 `skills/`，安装/升级/卸载不再安装或保留 SKILL。
- setup 不再安装绑定技能，`FEEDSTOCK_CONNECTOR_SKIP_SKILLS` 不再需要。
- 升级时会移除旧 `<install-dir>/skills`（容器/独立包/Windows 现有布局；独立包新布局由 T04 接入）。
- 相关打包/验证测试通过（连接器测试与包验证在不依赖 T03/T04/T05 新功能的范围内）。

## 验证

- `cd src/connector && npm test && npm run typecheck`
- 可行时 `cd src/connector && node scripts/package.mjs`（或 `npm run package`，依赖运行时缓存/网络）与 `scripts/package-connector.sh --no-build`；至少运行 `verify-package` 的包内容检查/相关单测。
- `bash scripts/package-connector-container.sh`（若构建/镜像耗时，可跳过并向 Comments 说明，T03/T08 会跑）。
- 在 `Comments` 记录：移除点清单、测试断言改动、验证结果、遗留（T03/T04/T05/T08 接手项）、任何与 01/02 并行改动的协调说明。

## Comments

### 2026-12-22 交付说明（impl-t06-remove-skills）

- 分支：`t06-remove-skills`；实现提交：`febf4b4`（本 ticket 的 `Status`/`Comments` 更新为紧随其后的文档提交；收尾时已合并集成分支最新提交）。
- 移除点清单：
  - `src/connector/scripts/package.mjs`：删除 `stageSkills` 及 `stageCommon` 调用；`FORBIDDEN_SEGMENTS` 新增 `skills`（任意路径段为 `skills` 即违规），Linux/Windows staging、最终包与 `verify-package` 统一生效；保留运行时下载/哈希、`BUILD-INFO`、`WINDOWS_EXTRA_ENTRIES` 机制。`spawnSync`/`execFileSync` 仍被其他逻辑使用，未动。
  - `src/connector/scripts/verify-package.ts`：`COMMON_REQUIRED` 删除两个 `skills/*/SKILL.md`；`collectSharedDigests` 去掉 `skills/`；打包 setup 验证预置旧 `<installDir>/skills` 并断言 setup 后不存在（覆盖升级清理），不再断言安装技能；Windows 安装脚本移除 `Update-Skills`/`FEEDSTOCK_CONNECTOR_SKIP_SKILLS`/`SKILLS_DIR=`/包内 skills 来源并加反向断言；安装器与卸载器静态断言清理旧 `<InstallDir>\skills`；包内 `skills/` 由 `assertAllowedEntries`（`forbiddenPackageViolations`）在 Linux tar 与 Windows zip 两侧拒绝。
  - `src/connector/src/setup.ts`：删除 `installBundledSkills` 与 `FEEDSTOCK_CONNECTOR_SKIP_SKILLS` 分支，清理未用 `cpSync` import；新增 `removeLegacySkills`，setup 成功后删除 `<install-dir>/skills`（安装器布局下即 `<install-dir>/data/skills`）；不再写入/要求 skills，输出不再出现“已安装技能目录”。
  - `scripts/install-connector.sh`（容器安装器）：移除 SKILL 预检、`SKILLS_DIR`、复制/替换技能块，以及 `print_info`/`print_help`/`install-info.txt`/完成输出中的技能目录；升级时删除旧 `<install-dir>/skills`、`<install-dir>/data/skills` 与 `.skills.{new,old}.*` 残留；非空目录白名单纳入旧 `skills`/临时目录以允许清理旧布局；帮助升级说明同步。旧 `connector.sh` 命令面（`up/down` 等）与全局 CLI 未改，留给 T03。
  - `scripts/package-connector-container.sh`：不再调用 `package-skills.sh`，不创建/复制/校验 `skills/`；必需文件清单去掉 skills；禁止项正则增加 `skills`；`package-info.txt` 的 `contents` 改为 `install-files-and-image`；头部注释同步。
  - `scripts/package-connector.sh`：Linux tar 禁止段增加 `skills`；Windows 必需清单去掉两个 skills 项；Windows zip 禁止段增加 `skills`。
  - `src/connector/windows/install-connector-windows.ps1`：删除 `Update-Skills`、`$SkillsDir`、`SKILLS_DIR`、`FEEDSTOCK_CONNECTOR_SKIP_SKILLS` 设置与 `install-info`/控制台输出中的 skills；新增 `Remove-LegacySkills`，升级时删除 `<InstallDir>\skills`、`<InstallDir>\data\skills` 与 `.skills.{new,old}.*` 残留（保持 ASCII-only）。
  - `src/connector/windows/uninstall-connector-windows.ps1`：保留并扩展旧 skills 清理（`<InstallDir>\skills`、`<InstallDir>\data\skills`、`.skills.{new,old}.*`）；其余卸载/CLI 逻辑未改（T05 接手）。
  - `tests/deploy/run_offline_package_verification.py`：容器包与容器安装目录断言由“必须含两技能”翻转为“不得含 `skills/`”（共 4 处断言）；其他安装/CLI 断言未改。`tests/deploy/run_deploy_verification.py` 与 `scripts/e2e-installers.sh` 无 skills 断言，未改。
  - 未编辑：`docs/**`、`.agents/**`、`scripts/package-skills.sh`、`src/connector/README.md`（见 T08 接手项）。
- 测试断言改动：
  - `src/connector/test/package-inspect.test.ts`：新增 `forbiddenPackageViolations rejects bundled agent skills`（顶层 `skills/`、技能文件、嵌套 `dist/skills/...`）。
  - `src/connector/test/package-entries.test.ts`：修复基线红测，`WINDOWS_EXTRA_ENTRIES` 期望更新为当前实际 6 项（含 uninstall）；新增安装器/卸载器不绑定/不安装 skills 且清理旧 skills 的静态断言；其他断言未弱化。
  - 新增 `src/connector/test/setup-skills.test.ts`：setup 不创建 `<install-dir>/skills`、移除旧 `<install-dir>/skills`、输出不提及技能；使用 FakeSetupCenter + 预置 PAT，无网络/秘密。
  - `package-entries.test.ts` 的 ASCII-only 断言仍覆盖 `WINDOWS_EXTRA_ENTRIES` 全部文件：T01/T02/T05 若新增含中文或 UTF-8 BOM 的 `.ps1`，需同步调整该断言或保持 Windows 模板 ASCII。
- 验证结果：
  - `cd src/connector && npm test && npm run typecheck`：178 tests / 178 pass；typecheck rc=0。
  - `FEEDSTOCK_NODE_OFFLINE=1 FEEDSTOCK_NODE_CACHE_DIR=<main cache> npm run package`：rc=0；Linux 包 28 文件、Windows 包 36 文件；`verify-package` 全 PASS（Linux 全链路；Windows 原生项按既有标记 SKIPPED）；setup 验证已覆盖“预置旧 skills → setup 后不存在”。
  - `bash scripts/package-connector.sh --no-build`（同上离线缓存）：rc=0；Linux/Windows 结构校验、`--help/--version/setup/serve/ingest --help` 与 verify 均通过。
  - 产物显式检查：Linux tar 与 Windows zip 均无 `skills` 路径；容器包仅 11 个条目（`install-connector.sh`、Compose、3 份 docs、`RELEASE-INFO`、`images/{manifest.env,connector.tar}`），无 `skills/`。
  - `bash scripts/package-connector-container.sh --rebuild`：rc=0，镜像 `feedstock-connector:febf4b43f` 构建成功，离线包 `tmp/connector-container-package/feedstock-connector-febf4b43f-linux-amd64.tar.gz`（sha256 `71a219480e9263c7d898bffc5aa17afba0d0f50402f505f7e71866dd673eebc4`）；解包后 `install-connector.sh --help` rc=0 且无 skills/技能目录字样；`package-info.txt` 的 `contents: install-files-and-image`。
  - `bash -n scripts/install-connector.sh scripts/package-connector-container.sh scripts/package-connector.sh`：通过。
  - 未运行：`tests/deploy/run_offline_package_verification.py`、`tests/deploy/run_deploy_verification.py`、`scripts/e2e-installers.sh`（依赖 T03/T04 安装器与外层实栈，本轮仅同步必然失败断言；完整实栈由 T03/T08 运行）；Windows 原生安装/升级/托盘/卸载未实机验证（无 Windows，仅静态断言）。
- 给后续任务的接手项：
  - T03：`scripts/install-connector.sh` 的旧 skills 清理块可保留/并入新卸载与布局逻辑；容器包禁止项已含 `skills`，新增控制入口/CLI 模板时保持无 `skills/`；实栈验证升级时旧 `<install-dir>/skills` 与 `<data>/skills` 被清理；离线包验证中 `down --volumes` 旧清理命令由 T03/T08 更新。
  - T04：`package.mjs` 已禁止 `skills` 段；`stageCommon` 仍负责 dist/docs/README/config.example；新增独立包安装器/控制入口/CLI 模板时不受 skills 规则影响。独立包安装器升级需清理 `<install-dir>/skills` 与 `<install-dir>/data/skills`（setup 也会清理 `--install-dir` 下的 skills）。`verify-package` 已断言包内无 skills、setup 不保留旧 skills。
  - T05：Windows 安装器/卸载器已移除 skills 绑定并做基础清理（含 `data\skills` 与临时目录）；`package-entries.test.ts` 的 `WINDOWS_EXTRA_ENTRIES` 期望为当前 6 项，新增 `connector.cmd`/CLI 模板后需更新该期望、`verify-package` 的 Windows 必需项/静态串与 `package-connector.sh` 的 Windows 必需清单；保留 `Remove-LegacySkills`/卸载清理旧 skills 的断言；ASCII-only 断言约束见上。
  - T08：`src/connector/README.md`（会进连接器包）仍描述 `skills/` 与 setup 安装技能（约 27/47/88 行）；`docs/**`、`README.md`、`AGENTS.md`、`docs/acceptance-record.md` 等仍含检索 SKILL、连接器包 skills、旧 `connector.sh up/down`/`down --volumes`、旧布局与 `package-info.txt` `contents` 值说明；`tests/deploy/run_offline_package_verification.py` 已翻转 4 处 skills 断言，其余旧命令断言与 `run_deploy_verification.py` 的独立包直跑假设留给 T08；`tests/connector/README.md` 打包校验说明需去 skills；`scripts/e2e-installers.sh` 无 skills 断言未改。
  - 文档/测试里旧 `down --volumes`、`up/down`、`serve --config` 下一步提示等命令面由 T01/T03/T04/T05/T08 更新；本任务未改 `setup` 的下一步输出（避免越界改 T01/T08 断言）。
