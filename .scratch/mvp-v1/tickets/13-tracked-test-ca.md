# T13 仓库跟踪固定测试 CA（安装一次，长期有效）

> Status: done
> Blocked by: 12
> Branch: `t13-tracked-ca`（基于 `integration/mvp-v1` = `c14e8b1`）
> 写入范围：`docker/certs/`、`scripts/{gen-certs.sh,dev-up.sh,demo-up.sh,dev-down.sh,demo-down.sh}`、`docs/{demo.md,deployment.md,README.md}`、`README.md`、`.dockerignore`、`.scratch`；不改业务实现/契约。

## 背景

演示/本地/验收环境此前每次由 `gen-certs.sh` 在 `tmp/certs/` 生成 365 天临时 CA；`tmp/` 被清理、worktree 重建或 `--force` 都会更换 CA，导致 Windows/Linux 浏览器需要重复安装信任。用户要求：**测试 CA 由仓库跟踪、默认保留不更新，安装一次即可**。

## 交付

1. `docker/certs/test-ca.crt` + `docker/certs/test-ca.key`：
   - `CN=feedstock Test CA, O=feedstock, OU=Local Development Only`；serial `46454453544F434B01`；有效期 2026-12-15 → 2046-12-10（7300 天）。
   - SHA-256 指纹：`78:69:71:C4:4D:87:9D:15:A8:E4:73:93:17:48:52:A5:B2:16:1D:F6:25:23:8A:3D:9D:D8:F8:94:09:FE:06:25`。
   - `docker/certs/README.md`：仅本机测试用途/禁止生产、属性、稳定性约定、Windows 信任、轮换策略；`.dockerignore` 排除 `docker/certs`（私钥不进构建上下文/镜像）。
2. `scripts/gen-certs.sh` 改造：
   - 默认只读 `docker/certs/test-ca.{crt,key}`，同步到 `tmp/certs/ca.crt`（并复制 `ca.key` 供验收脚本兼容），用其签发/复用 center/connector 叶子；**默认不修改/不轮换仓库 CA**；
   - `--force` 仅重签叶子（CA 不变）；新增 `--rotate-ca`（仅维护者显式轮换并明确警告；可被 `FEEDSTOCK_CA_CERT/KEY` 覆盖用于隔离测试）；
   - `tmp/certs` 被删或切 worktree 时从仓库 CA 重建出同一 CA；CA 过期/缺失/损坏时报错并提示恢复/显式轮换，不自动重建；
   - 保留原有 SAN、权限（目录 0755/证书 0644/私钥 0640）、`EXTRA_SAN_IPS`、幂等与输出行为。
3. 文档与脚本提示：`docs/deployment.md` §3（固定测试 CA、默认行为、`--force` vs `--rotate-ca`、信任步骤、Windows 链接、排查表）；`docs/demo.md` §2（CA 路径/指纹/长期有效、Windows 信任详细步骤与 PowerShell、WSL2 localhost/端口转发、移除旧 CA、FAQs）；`README.md`、`scripts/dev-up.sh`、`scripts/demo-up.sh` 输出指向 `docker/certs/test-ca.crt`；`docs/README.md` 链接 `docker/certs/README.md`。
4. 验证：
   - `gen-certs` 连续运行/`--force`/删除 `tmp/certs` 后重建：CA 指纹不变、叶子均由同一 CA 验签通过；
   - 隔离 `--rotate-ca`（`FEEDSTOCK_CA_CERT/KEY` 指向 tmp）：只改隔离路径，仓库 CA 不变；
   - `demo-up.sh` 重置后：CA 指纹不变、`tmp/certs/ca.crt` == `docker/certs/test-ca.crt`、center/connector 证书验签通过、health 与 `demo-ui-smoke.cjs` 全绿；演示环境保持运行。

## Comments

（实现后填写）


### 2026-12-15 · T13 implementer（lead）

- 分支：`t13-tracked-ca`；提交包含 `docker/certs/`、`scripts/gen-certs.sh`、`scripts/{dev-up,demo-up}.sh`、`docs/{demo,deployment,README}.md`、`README.md`、`.dockerignore`、本 ticket。
- 固定测试 CA：`docker/certs/test-ca.crt` + `docker/certs/test-ca.key`，`CN=feedstock Test CA`，serial `46454453544F434B01`，有效期 2026-12-15 → 2046-12-10；指纹 `78:69:71:C4:...:06:25`；仅本机测试用途（README 明确警告；`.dockerignore` 排除，不进镜像）。
- `gen-certs.sh` 默认只读仓库 CA 并同步到 `tmp/certs/ca.crt`，再用其签发/复用叶子；`--force` 仅重签叶子；`--rotate-ca` 仅维护者显式轮换并警告（可用 `FEEDSTOCK_CA_CERT/KEY` 隔离测试）；CA 缺失/过期/损坏时报错不自动重建。
- 实测：
  - 连续运行 `gen-certs.sh`：第二次全部复用，CA/叶子指纹均不变；
  - `--force`：仅 center/connector 叶子变化，CA 指纹不变；
  - 删除 `tmp/certs` 等价场景（`--dir tmp/certs-rebuild`）：从仓库 CA 重建，CA 指纹与 `docker/certs/test-ca.crt` 一致，叶子验签通过；
  - 隔离 `--rotate-ca`（`FEEDSTOCK_CA_CERT/KEY=tmp/rot/...`）：仅隔离路径更换 CA，仓库 `docker/certs/test-ca.crt` 指纹不变；
  - `bash scripts/demo-up.sh`：重置演示数据后 CA 指纹不变、`tmp/certs/ca.crt` 与仓库 CA 相同、`openssl verify` 通过、`curl --cacert docker/certs/test-ca.crt` health 正常；`scripts/demo-ui-smoke.cjs` **23/23** 通过；演示栈保持运行。
- 文档：`docs/demo.md` §2 给出 Windows Chrome/Edge 信任步骤（GUI、PowerShell `Import-Certificate`、管理员 `certutil`、移除旧 `feedstock local CA`、WSL2 localhost/端口转发）；`docs/deployment.md` §3 更新为固定测试 CA 与轮换策略；README/脚本提示同步。
- 注意：此前临时 CA 已被替换为固定测试 CA；如之前安装过旧的 `CN=feedstock local CA`，请删除后安装 `docker/certs/test-ca.crt`（仅此一次）。
