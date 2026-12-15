# feedstock 测试 CA（仓库跟踪，固定不轮换）

本目录保存**仅用于本机开发、测试与演示**的组织 CA。仓库跟踪它是为了让 Linux 验收脚本、Docker Compose、Web 自动化以及 Windows/macOS 浏览器**只安装一次信任**，后续运行 `dev-up.sh` / `demo-up.sh` / `e2e.sh` 或重签叶子证书时都不需要重新导入。

> ⚠️ 仅测试用途：`test-ca.key` 是公开的测试私钥，只用于给 `localhost` 的 center/connector 签发临时证书。**不得**把本 CA 用于任何生产或真实业务流量；生产环境应使用组织正式 CA 并通过 `FEEDSTOCK_CA_CERT` / `FEEDSTOCK_CA_KEY` 覆盖，或替换本目录材料。

## 文件

| 文件 | 说明 |
| --- | --- |
| `test-ca.crt` | 测试 CA 证书（**这是需要安装到受信任根证书的文件**）；同时被 `scripts/gen-certs.sh` 同步到 `tmp/certs/ca.crt` |
| `test-ca.key` | 测试 CA 私钥（仅用于本地签发 center/connector 叶子证书；不进入容器镜像，`.dockerignore` 已排除本目录） |

## 固定属性（不要随意修改）

- **Subject**：`CN=feedstock Test CA, O=feedstock, OU=Local Development Only`
- **Serial**：`46454453544F434B01`
- **有效期**：2026-12-15 → 2046-12-10（7300 天 / 约 20 年）
- **SHA-256 指纹**：
  `78:69:71:C4:4D:87:9D:15:A8:E4:73:93:17:48:52:A5:B2:16:1D:F6:25:23:8A:3D:9D:D8:F8:94:09:FE:06:25`

查看指纹：

```bash
openssl x509 -in docker/certs/test-ca.crt -noout -subject -dates -fingerprint -sha256
```

## 默认行为（保证“安装一次，长期有效”）

- `scripts/gen-certs.sh` 默认**只读**本目录的 CA：把它同步到 `tmp/certs/ca.crt`，再用它签发/复用 `center` 与 `connector` 叶子证书。
- 叶子证书有效期 365 天，到期前会自动用同一 CA 重签；由于根 CA 未变，浏览器**无需重新安装**。
- `tmp/certs` 被删除、`dev-up.sh` / `demo-up.sh` / `e2e.sh` 重置、拉新 worktree 等，都会从本目录重建出同一 CA。
- `scripts/gen-certs.sh --force` 只重签叶子证书，**不会**改变本目录的 CA。
- 只有维护者显式执行 `bash scripts/gen-certs.sh --rotate-ca` 才会重建本目录 CA；届时所有已安装旧 CA 的机器都需要重新导入（默认流程不会触发）。

## Windows 信任（一次）

参考 [docs/demo.md](../../docs/demo.md) 第 2 节；最简方式（当前用户，无需管理员）：

```powershell
# 在 Windows PowerShell 中；路径按 WSL 发行版/仓库位置调整
$ca = "\\wsl.localhost\Ubuntu-22.04\home\lightning\work\feedstock\.worktrees\demo\docker\certs\test-ca.crt"
Import-Certificate -FilePath $ca -CertStoreLocation Cert:\CurrentUser\Root
```

或在资源管理器双击 `test-ca.crt` → 安装证书 → 当前用户 → 受信任的根证书颁发机构。安装后**完全重启 Chrome/Edge**。
