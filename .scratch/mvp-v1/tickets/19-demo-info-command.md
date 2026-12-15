# T19 独立演示：新增 `info` 子命令单独输出访问地址与演示账号

> Status: done
> Blocked by: 18
> Branch: `t19-demo-info-command`（基于 `main`）
> 写入范围：`scripts/demo.sh`、`docs/{demo-deploy,demo}.md`、`README.md`、`.scratch`；不改业务核心/契约/API。

## 背景

用户要求：访问地址和账户信息应有单独的输出命令，而不是只能从 `--help`/`status` 中获取。

## 交付

- `scripts/demo.sh info [--dir <目录>]`：只输出访问地址与演示账号（admin / zhangwei / lina / wangqiang / chenjing）；在部署目录内或 `--dir` 指定部署时读取实际 `WEB_ORIGIN`；在仓库内未指定部署时输出默认地址 `https://localhost:8543/` 并在 stderr 提示如何查看实际地址。
- `--help` 命令表/示例/DEPLOY-INFO 加入 `info`；`docs/demo-deploy.md`、`README.md`、`docs/demo.md` 同步说明。
- 验证：仓库内 `scripts/demo.sh info`、`--dir` 指定部署、部署目录内 `./demo.sh info`；`--help` 仍含地址/账号与命令；部署到目标目录后目标 `./demo.sh info` 输出实际地址；其他子命令与演示健康不受影响。

## Comments

（实现后填写）


### 2026-12-15 · T19 implementer（lead）

- 提交：`a1b227b`（`scripts/demo.sh` 新增 `info` 子命令；帮助/示例/DEPLOY-INFO/README/docs 同步）；已推送 `main`。
- `./demo.sh info`：只输出访问地址与演示账号（admin / zhangwei / lina / wangqiang / chenjing）；部署目录内或 `--dir` 读取实际 `WEB_ORIGIN`；仓库内未指定部署时输出默认 `https://localhost:8543/` 并在 stderr 提示如何查看实际地址。
- 实测：
  - `bash scripts/demo.sh info`（仓库内）与 `--dir /home/lightning/work/feedstock-demo`：输出正确；`./demo.sh info`（部署目录内）输出 `https://localhost:8543/` 与固定账号；
  - 重新部署 `main@a1b227b33` 到 `/home/lightning/work/feedstock-demo`（同步了并行文档提交 `23e8e11` 与 `info`）；目标 `./demo.sh --help` 包含 `info` 与账号/地址提示；`./demo.sh info` 正常；UI 冒烟 **23/23**；容器/端口仍为 `feedstock-demo`、8543/9543,9544。
