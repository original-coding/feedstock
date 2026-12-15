# T18 独立演示单脚本 CLI：`--help` 给出地址/账号，子命令与参数统一

> Status: done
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


### 2026-12-15 · T18 implementer（lead）

- 提交：`9c6df86`（单脚本 `scripts/demo.sh` 取代 `scripts/demo-deploy.sh` 与目标 `bin/*`；文档/README/README 索引/worktrees 同步；`scripts/demo-up.sh` 独立部署提示改为 `demo.sh up/down`；Windows 引导说明更新）。已推送 `main`。
- 脚本能力：
  - `scripts/demo.sh` 自包含（不 source `lib.sh`，不加载开发工具链）；部署后复制为 `<target>/demo.sh`，目标目录只有 `app/ + deploy.env + demo.sh + DEPLOY-INFO.md + .deploy/`（旧 `bin/` 已清理）。
  - 子命令：`deploy --dir <目录>`、`status`、`up`、`down [--volumes --purge]`、`logs [--service ... --lines ...]`、`windows [--remove --no-portproxy --print]`、`help/--help`；公共 `--dir` 可前置或跟子命令；`deploy` 同时支持位置参数与 `--ref/--center-port/--connector-ports/--project-name/--no-build/--force`。
  - `--help` 动态给出：当前部署目录/版本/访问地址/端口/CA、演示账号（admin/zhangwei/lina/wangqiang/chenjing）、全部命令与选项、示例、隔离说明、Windows 引导命令。目标目录内 `./demo.sh --help` 读取实际 `deploy.env`（`https://localhost:8543/`、`main@9c6df8612…`）；仓库内 `bash scripts/demo.sh --help` 显示默认值。
  - 保留隔离校验：拒绝演示端口 8443/9443,9444 与项目名 `feedstock`；目标目录必须在仓库外；只读 `main` 提交快照；旧部署（含旧 `bin/` 布局）先停旧清卷再替换。
- 实测：
  - `bash scripts/demo.sh deploy --dir /home/lightning/work/feedstock-demo`（来源 `main@9c6df8612`）：旧 `bin/` 已被清理，目标仅 `app/`、`deploy.env`、`demo.sh`、`DEPLOY-INFO.md`、`.deploy/`；镜像 `feedstock-demo-center:9c6df8612` / `feedstock-demo-embedding:9c6df8612`；端口 8543/9543,9544。
  - `./demo.sh --help`（目标内）显示实际 URL/账号/版本/命令；`./demo.sh status` 显示账号并健康 `{"status":"ok"}`；`./demo.sh logs --service center --lines 2` 正常。
  - `./demo.sh windows`：CA 已信任、8543/9543/9544 可达、center 200、connector TLS 通过；`--print` 输出的 PowerShell 命令正确；`./demo.sh up` 重置并重启（26 项自检全过）；`./demo.sh down` 停止后端口释放、卷保留；`./demo.sh up` 重启后 UI 冒烟 **23/23**。
  - 校验：`deploy --center-port 8443` 与 `--project-name feedstock` 均被拒绝；`scripts/demo.sh status --dir <目标>` 可用；`scripts/demo.sh --help` 无 `//` 拼接问题。
  - 当前仅独立演示运行（8543/9543,9544），开发端口 8443/9443,9444 空闲；固定测试 CA 指纹不变。
- 备注：目标目录快照为 `main@9c6df8612`；`main` 之后仅多本 ticket 记录文档提交（需要时重跑 `deploy` 即可同步）。T17 的完整 E2E 隔离验证仍有效；本次未改应用/后端/契约，仅收敛演示管理脚本。
