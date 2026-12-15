# T14 Windows 演示接入：CA 信任自动化、WSL 连通性检查与错误提示

> Status: done
> Blocked by: 13
> Branch: `t14-windows-bootstrap`（基于 `integration/mvp-v1` = `5fe7697`）
> 写入范围：`scripts/windows-demo-setup.ps1`、`web/src/lib/{problem,download}.ts`、`docs/{demo,deployment}.md`、`README.md`、`.scratch`；不改核心/契约/鉴权/取数设计。

## 背景

用户在 Windows 浏览器尝试下载时报错：`[network.error]`（无法连接中心服务）与 `[connector.unreachable]`（无法直连连接器）。诊断结果：
- Windows → WSL2 的 8443/9443/9444  TCP 均可达（`wslrelay` 正常转发）；
- 但 Windows 当前用户受信任根证书中没有 feedstock CA，Windows 侧 TLS 握手失败（center 日志出现 `tls: unknown certificate`）；页面可能是安装/切换 CA 前打开的旧标签页；
- 测试 CA 无 CRL/OCSP，Windows `curl.exe` 默认 Schannel 吊销检查会报 `CRYPT_E_NO_REVOCATION_CHECK`（浏览器/.NET 不受影响）。

结论：核心架构（浏览器直连连接器、原始数据不过中心）无需改动；需要补 Windows 演示接入自动化与排查说明，并改善前端网络错误提示。

## 交付

1. `scripts/windows-demo-setup.ps1`：
   - 在 Windows 当前用户受信任根中安装 `docker/certs/test-ca.crt`（通过 `certutil -user -addstore -f Root` + 本地临时副本，静默无 UI 弹窗；自动清理旧 `feedstock local CA`/旧 Test CA）；
   - 检测 Windows → `127.0.0.1:8443/9443/9444` 连通性；仅当不可达且为管理员时添加 `netsh portproxy`（WSL2 localhost 转发通常已可用）；
   - 用 Windows 信任链验证 center health 与连接器 TLS（.NET `Invoke-WebRequest`；连接器未认证探测返回 HTTP 401 即 TLS 通过）；
   - `-Remove` 移除测试 CA 与 portproxy；`-WslIp`/`-NoPortProxy` 可选项；英文输出避免 PS 5.1 编码问题；不自动关闭浏览器。
2. Web 错误提示（`web/src/lib/problem.ts`、`download.ts`）：网络错误与连接器不可达提示补充“测试 CA（docker/certs/test-ca.crt）/重启浏览器/WSL 9443/9444 端口/windows-demo-setup.ps1”等排查线索；保持既有错误码与测试匹配。
3. 文档：`docs/demo.md` §2.1 增加 Windows 一键配置与撤销、手动步骤顺延、FAQ 增加本场景排查与“为何核心设计不变/真实部署如何处理”；`docs/deployment.md` §3.2 与排查表同步；`README.md` 演示入口增加脚本命令。
4. 实证（本机 Windows 互操作）：
   - 运行脚本前：Windows 证书存储无 feedstock CA，`Invoke-WebRequest https://localhost:8443/api/v1/health` TLS 失败；
   - 导入后：Windows 信任测试 CA（thumbprint `2F807522D011662341B777A42BD2A92938A71EC0`）；8443/9443/9444 可达；HTTPS center 200、connector 401（TLS 通过）；
   - `-Remove` 可清理（证书数归零），再次运行可重新安装；
   - center 镜像重建（新 Web 提示）后 WSL UI 冒烟 23/23 通过；演示数据保留、CA 指纹不变。

## Comments

（实现后填写）


### 2026-12-15 · T14 implementer（lead）

- 分支：`t14-windows-bootstrap`；提交：`scripts/windows-demo-setup.ps1`、`web/src/lib/problem.ts`、`web/src/lib/download.ts`、`docs/demo.md`、`docs/deployment.md`、`README.md`、本 ticket。
- 诊断（Windows 互操作实测）：
  - `wslrelay` 已在 Windows `127.0.0.1` 转发 8443/9443/9444；Windows `TcpClient` 三端口均 OK；
  - 安装前 `CurrentUser\Root` 无 feedstock 证书，Windows `Invoke-WebRequest` 访问 center/connector 均 TLS 失败；center 日志 `tls: unknown certificate`；
  - 测试 CA 无 CRL/OCSP，Windows `curl.exe` 默认 Schannel 报 `CRYPT_E_NO_REVOCATION_CHECK`；用 `--ssl-no-revoke` 或 .NET `Invoke-WebRequest` 验证正常。
- 修复：`windows-demo-setup.ps1` 用 `certutil -user -addstore -f Root` + 本地临时副本静默导入（避免 X509Store/Import-Certificate 触发安全警告弹窗）；`-Remove` 可清理；实测导入→`Invoke-WebRequest` center 200 / connector 401（TLS OK）→ `-Remove` 证书归零 → 再导入恢复，均通过。
- 已在当前 Windows 用户下执行脚本：测试 CA 已安装（thumbprint `2F807522D011662341B777A42BD2A92938A71EC0`），8443/9443/9444 可达且 Windows 侧 HTTPS 可信；检测到 Windows Chrome 正在运行，需用户**完全退出并重启 Chrome** 后重新打开页面。
- Web：网络错误与连接器不可达提示补充测试 CA/WSL 端口/脚本排查线索；`cd web && npm run check` 通过（typecheck + 66 tests + build）；重建 center 镜像并只重启 center（数据与 CA 保留）；`scripts/demo-ui-smoke.cjs` 23/23 通过。
- 设计结论：核心设计（浏览器直连连接器、中心不代理原文、服务端裁决）无需改动；WSL2 仅作为本地演示拓扑，Windows 侧通过 `localhost`（WSL 转发或 portproxy 兜底）+ Windows 受信任根完成访问；真实部署时连接器位于数据源机器，配置可达 `public_fetch_url` 与对应 SAN 即可。
- 遗留：Windows Chrome 实际点击下载的最终确认需用户重启浏览器后完成（自动化已分别验证 Windows 信任链与 WSL 端完整 ticket+下载 hash 校验）。
