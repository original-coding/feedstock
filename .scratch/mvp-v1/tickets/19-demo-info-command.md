# T19 独立演示：新增 `info` 子命令单独输出访问地址与演示账号

> Status: in-progress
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
