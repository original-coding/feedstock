Status: ready-for-agent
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
