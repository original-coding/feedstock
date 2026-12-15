# T18 独立演示单脚本 CLI：`--help` 给出地址/账号，子命令与参数统一

> Status: in-progress
> Blocked by: 17
> Branch: `t18-single-script-demo-cli`（基于 `main`）
> 写入范围：`scripts/demo.sh`（替代 `scripts/demo-deploy.sh`）、`scripts/{demo-up.sh,windows-demo-setup.ps1}`、`docs/{demo-deploy,demo,README}.md`、`README.md`、`docs/design/worktrees.md`、`.scratch`；不改业务核心/契约/API。

## 背景

T17 的独立演示部署把管理入口拆成 `bin/demo-{up,down,status,logs}.sh` + `bin/windows-demo-setup.ps1` + 部署脚本；用户要求收敛为**一个脚本**，通过帮助信息与命令行参数操作，并在帮助信息中给出当前访问地址与演示账号。

## 交付

1. 单脚本 `scripts/demo.sh`（部署后复制为 `<target>/demo.sh`，无 `bin/`）：
   - 子命令：`deploy --dir <目录>`、`status`、`up`、`down [--volumes] [--purge]`、`logs [--service ...] [--lines ...]`、`windows [--remove] [--no-portproxy] [--print]`、`help/--help`；公共 `--dir` 可在子命令前后指定。
   - `--help` 输出：当前部署地址（目标目录/版本/端口/CA/访问 URL）、演示账号（admin/zhangwei/lina/wangqiang/chenjing）、全部命令与选项、示例、隔离说明、Windows 检查命令；在部署目录内运行自动读取 `deploy.env` 显示实际地址/端口/版本，在仓库内显示默认值（8543/9543,9544）。
   - 自包含（不 source `scripts/lib.sh`）；部署仍只依赖 docker/git/bash/openssl/curl/python3；连接器在 Docker node 镜像内构建。
   - 保留 T17 隔离与校验：目标目录必须在仓库外；禁止演示端口 8443/9443,9444 与项目名 `feedstock`；默认 `feedstock-demo` + 8543/9543,9544；只读 main 提交快照；已有演示（含旧 `bin/` 布局/中断残留）原地重部署先停旧、清卷、替换快照；`--ref/--center-port/--connector-ports/--project-name/--no-build/--force`；空/旧目录判定与端口占用检查。
   - 管理命令：`up` 重置并重启（CA 不变）；`down` 停旧；`status` 打印地址/账号/健康/容器；`logs` 容器日志；`windows` 在 WSL 内调用 PowerShell 引导脚本（带当前端口；`--print` 可只打印命令；`--remove` 卸载）；`DEPLOY-INFO.md` 指向 `./demo.sh --help`。
2. 移除 `scripts/demo-deploy.sh` 与目标 `bin/` 生成；`scripts/demo-up.sh` 独立部署提示改为 `../demo.sh up/down`；`scripts/windows-demo-setup.ps1` 说明改为 `./demo.sh windows`；`docs/demo-deploy.md` 重写为单脚本 CLI 文档；`README.md`、`docs/demo.md`、`docs/README.md`、`docs/design/worktrees.md` 同步。
3. 验证：
   - `bash scripts/demo.sh --help`、`--dir <目标> --help`、目标内 `./demo.sh --help` 均显示访问地址/账号；子命令帮助与参数解析正确；
   - 从 main 重新部署 `/home/lightning/work/feedstock-demo`：旧 `bin/` 被清理，目标仅 `app/ + deploy.env + demo.sh + DEPLOY-INFO.md + .deploy/`；8543/9543,9544；`./demo.sh status` 健康；`./demo.sh up` 重置并重启；`./demo.sh logs`；`./demo.sh windows` 检查端口/CA；UI 冒烟 23/23；开发端口 8443/9443,9444 空闲；
   - 隔离回归：开发 `e2e.sh --with-gates` 在独立演示运行时全绿（T17 已证；本次若无部署/构建相关逻辑变化则复核关键路径）。

## Comments

（实现后填写）
