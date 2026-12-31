# 演示环境与演示脚本（开发工作区内置演示）

[返回文档索引](README.md) · [独立演示部署](demo-deploy.md) · [部署与验收手册](deployment.md) · [当前业务规则](current.md)

> **长期演示 / 与开发解耦**：请使用 [独立演示部署](demo-deploy.md)：单脚本 `bash scripts/demo.sh deploy`（`--help` 给出访问地址/账号/命令；`./demo.sh info` 单独输出访问地址与账号），默认部署到 `tmp/acceptance/feedstock-demo`，访问 `https://localhost:8543/`，与开发栈（8443/9443/9444，本地 MCP HTTP 回环 9445/9446）并存且互不影响。
> 本文档描述的是**开发工作区内的演示**（`bash scripts/demo-up.sh`，默认 `https://localhost:8443/`、连接器 9443/9444、本地 MCP HTTP 回环 9445/9446），适合本地迭代/验收；它与开发栈共用默认端口和 Compose 项目 `feedstock`。

> 适用范围：本机演示（Linux/WSL2 + Docker Compose + 系统 Chrome）。全部数据为合成示例，**不是真实业务数据**；固定演示密码仅用于本机演示，勿用于生产。

Web 管理台与后端就是当前已验收的版本，本页只说明如何拉起一套**干净、带示例数据**的演示环境，以及建议的演示动线。

## 1. 一键准备

```bash
cd <仓库根目录>
bash scripts/demo-up.sh
```

`scripts/demo-up.sh` 会：

1. 停止旧演示连接器、重置 `feedstock` Compose 数据卷（`pgdata`/`center-data`）与 `tmp/demo`；
2. 构建并启动 Compose 栈（当前仓库代码的 center/embedding/db）；
3. 准备 Go 连接器：开发工作区调用 `scripts/build-connector-binaries.sh` 构建两二进制（`feedstock-connector`、`feedstock-connector-agent`）到 `tmp/connector-binaries/`，以最小运行镜像（`RUNTIME_IMAGE`，默认 `debian:bookworm-slim`）在 Docker 容器中运行；独立部署用快照内 `docker/connector.Dockerfile` 构建连接器镜像（默认 `<project>-connector:<短提交>`，不要求宿主机 Go/Node；`DEMO_CONNECTOR_MODE=binaries|image` 可显式覆盖）。随后通过公开 API 创建固定演示账号、用户组、连接器、12 个项目、授权与审计；
4. 以 Docker 容器（`--network host`、挂载当前代码/部署根目录同路径，使配置中的证书/存储绝对路径可用；开发演示默认 `feedstock-dev-demo-connector-zhangwei`、`feedstock-dev-demo-connector-wangqiang`）运行 Go 连接器（默认张伟 HTTPS `9443`/MCP `9445`、王强 HTTPS `9444`/MCP `9446`；独立部署默认 HTTPS `9543`/`9544`、MCP `9545`/`9546`）并等待中心显示在线；两个连接器显式分配互不冲突的 MCP 回环端口（否则默认 `listen_port + 1` 会与第二个连接器 HTTPS 端口冲突）；连接器日志用 `docker logs <容器名>` 或 `./demo.sh logs --service connector-zhangwei` 查看；
5. 做一轮 API 自检（检索可见性、访问状态、下载 hash、待办），写出：
   - `tmp/demo/DEMO-SUMMARY.md`：账号、数据清单与自检结果（可读）；
   - `tmp/demo/demo-info.json`：项目/文件/授权/连接器 ID 清单（0600，含运行期信息，不提交）。

- 常用开关：`--no-build` 复用已有中心/embedding 镜像（连接器镜像缺失时仍会按需构建）；`--skip-connector-build` 跳过连接器二进制/镜像构建（复用已有产物，缺失时直接失败并提示）；`DEMO_CONNECTOR_MODE=binaries|image` 可显式选择运行方式（开发默认 `binaries`，独立部署默认 `image`）；开发构建依赖 Go 工具链（`bash scripts/setup-env.sh`）。连接器容器以 `--restart unless-stopped` 运行，日志用 `docker logs <容器名>` 查看；`DEMO-SUMMARY.md` 记录运行时与日志方式。

运行结束后：

- 访问地址：**`https://localhost:8443/`**
- 演示账号与固定密码见下表；**无需首次改密**（脚本已改密）。
- 停止/重置：`bash scripts/demo-down.sh --volumes --purge`；重新准备：`bash scripts/demo-up.sh`。连接器容器日志：`docker logs feedstock-dev-demo-connector-zhangwei` / `docker logs feedstock-dev-demo-connector-wangqiang`（独立部署用其 `./demo.sh logs --service connector-zhangwei --lines 100`）。
- 语义召回率评测：`tmp/acceptance/feedstock-demo/demo.sh eval`（或 `python3 scripts/semantic-recall-eval.py --dir ...`；纯 live API：56 正例 + 4 反例、项目级 Recall@1/3/5/10、strict@5、MRR、nDCG@10、候选 Recall@100、反例与权重/k/floors 参数扫描；实测基线以 [semantic-recall.md](semantic-recall.md) 为准），见 [semantic-recall.md](semantic-recall.md)。
- 可选 UI 冒烟与截图：`HOME="$PWD/.browser-tmp/home" NODE_PATH="$PWD/tmp/playwright/node_modules" node scripts/demo-ui-smoke.cjs`（需系统 Chrome + 仓库 `tmp/playwright` 中的 Playwright；32 项检查、26 张页面截图写到 `tmp/demo/screenshots/`；校验各账号登录、检索/待办/下载 hash，以及 语义 `招聘数据`/`FAQ` 与查询参数断言）。
- 注意：`scripts/e2e.sh`、`scripts/dev-down.sh --volumes` 会重置数据，不要在演示环境上跑 E2E。

## 2. 浏览器与证书（安装一次，长期有效）

中心与连接器都使用**仓库跟踪的固定测试 CA** 签发的 HTTPS 证书：

- **要安装的 CA 文件**：`docker/certs/test-ca.crt`（同时同步到 `tmp/certs/ca.crt`，两者内容相同）。
- 测试 CA 属性：`CN=feedstock Test CA`；有效期 **2026-12-15 → 2046-12-10（20 年）**；SHA-256 指纹：
  `78:69:71:C4:4D:87:9D:15:A8:E4:73:93:17:48:52:A5:B2:16:1D:F6:25:23:8A:3D:9D:D8:F8:94:09:FE:06:25`。
- **不会随运行更新**：`dev-up.sh` / `demo-up.sh` / `e2e.sh` / `gen-certs.sh` 默认只读取该 CA 并重签/复用叶子证书；叶子证书到期会自动用**同一 CA** 重签，所以安装一次后无需重复安装。只有维护者显式执行 `scripts/gen-certs.sh --rotate-ca` 才会更换 CA。
- 测试 CA 及其私钥仅用于本机开发/演示（见 [docker/certs/README.md](../docker/certs/README.md)）；`--force` 只会重签叶子证书，不会改变 CA。

### 2.1 Windows 一键配置（推荐）

在 **Windows PowerShell** 中运行仓库自带脚本（普通权限即可；会自动安装固定测试 CA、检查 8443/9443/9444 端口、验证 Windows 侧 HTTPS；仅当端口不可达且以管理员运行时才添加 portproxy）：

```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File "\\wsl.localhost\Ubuntu-22.04\home\lightning\work\feedstock\scripts\windows-demo-setup.ps1"
```

看到 `[ok] test CA already trusted / installed`、`HTTPS center trusted`、`HTTPS connector :9443/:9444 trusted` 后，**完全关闭并重启 Chrome/Edge**，再打开 <https://localhost:8443/>。

- 该脚本只影响**当前 Windows 用户**的受信任根证书；不会自动关闭浏览器。
- 演示结束/想撤销：`... windows-demo-setup.ps1 -Remove`（移除测试 CA 与可能添加的 portproxy 规则）。
- 脚本的 HTTPS 检查使用 .NET TLS；若手动用 `curl.exe` 测试，由于测试 CA 没有 CRL/OCSP，Schannel 可能报 `CRYPT_E_NO_REVOCATION_CHECK`，加 `--ssl-no-revoke` 即可（浏览器不受此影响）。`Invoke-WebRequest https://localhost:8443/api/v1/health` 或 PowerShell 脚本的检查方式更贴近浏览器。

### 2.2 手动信任步骤（Chrome / Edge，当前用户）

1. 在 Windows 资源管理器打开 CA 所在目录（按你的 WSL 发行版/仓库位置调整；本机为 `Ubuntu-22.04`）：
   `\\wsl.localhost\Ubuntu-22.04\home\lightning\work\feedstock\docker\certs\`
   或把 `test-ca.crt` 复制到 Windows 下载目录（WSL 中：`cp docker/certs/test-ca.crt /mnt/c/Users/<Windows用户名>/Downloads/feedstock-test-ca.crt`）。
2. 双击 `test-ca.crt` → **安装证书** → 选择 **当前用户** → **将所有的证书都放入下列存储** → 浏览 → 选择 **受信任的根证书颁发机构** → 确定 → 下一步 → 完成 → 安全警告选 **是**。
3. **完全重启 Chrome/Edge**（关闭所有窗口；必要时任务管理器结束残留进程，或访问 `chrome://restart` / `edge://restart`）。
4. 打开 `https://localhost:8443/`，地址栏应显示正常锁标志；证书颁发者为 `feedstock Test CA`。

PowerShell 等价命令（当前用户，无需管理员）：

```powershell
$ca = "\\wsl.localhost\Ubuntu-22.04\home\lightning\work\feedstock\docker\certs\test-ca.crt"
Import-Certificate -FilePath $ca -CertStoreLocation Cert:\CurrentUser\Root
# 验证
Get-ChildItem Cert:\CurrentUser\Root | Where-Object { $_.Subject -like '*feedstock Test CA*' }
```

若要给本机所有用户安装（管理员 PowerShell/CMD）：

```powershell
Import-Certificate -FilePath "C:\path\to\test-ca.crt" -CertStoreLocation Cert:\LocalMachine\Root
# 或 CMD（管理员）：certutil -addstore -f "Root" "C:\path\to\test-ca.crt"
```

- **Edge** 使用同一个 Windows 证书存储，安装后同样重启即可；**Firefox** 默认使用自己的证书库，如需可导入 `test-ca.crt` 或在 `about:config` 启用 `security.enterprise_roots.enabled`。
- **独立演示部署**（`docs/demo-deploy.md`）使用同一张固定测试 CA，只是端口不同（默认 center `8543`、connector HTTPS `9543`/`9544`、本地 MCP HTTP 回环 `9545`/`9546`）；在部署目录运行 `./demo.sh windows` 即可检查/安装 CA 与端口（或 `./demo.sh windows --print` 查看等价 PowerShell 命令）。
- 移除测试 CA（演示结束后可选）：`Get-ChildItem Cert:\CurrentUser\Root | Where-Object { $_.Subject -like '*feedstock Test CA*' } | Remove-Item`。

### 2.3 Windows 访问 WSL2 中的演示服务

- 优先直接访问 Windows 的 `https://localhost:8443/`（WSL2 会把 WSL 内监听端口转发到 Windows localhost；Docker 已发布 8443/9443/9444）。**不要**用 WSL IP 访问，否则 Origin 与证书 SAN 不匹配。
- 若 Windows `localhost` 访问不了，在**管理员 PowerShell** 配置端口转发（先 `wsl hostname -I` 取 WSL IP）：

```powershell
$wslIp = (wsl hostname -I).Trim().Split(' ')[0]
foreach ($p in 8443,9443,9444) {
  netsh interface portproxy add v4tov4 listenaddress=127.0.0.1 listenport=$p connectaddress=$wslIp connectport=$p
}
```

- 也可以直接在 WSL 内用 Chrome 打开（`google-chrome https://localhost:8443/`），WSL 信任 CA 的方式见 [deployment.md](deployment.md) 第 3.1 节。
- 临时演示（不推荐长期使用）：可用 `google-chrome --ignore-certificate-errors https://localhost:8443/` 启动专用窗口，或对 `https://localhost:8443`、`https://localhost:9443`、`https://localhost:9444` 分别选择“继续前往”。这样下载也能工作，但下载校验仍会做 SHA-256。

### 2.4 下载与 CORS

- 浏览器下载走“中心签发 ticket → 浏览器直连连接器 POST 取数 → SHA-256 校验”；连接器 CORS 已允许 `https://localhost:8443`。若下载失败，先确认对应连接器在线、浏览器已信任/临时忽略连接器端口的证书。

## 3. 演示账号

| 用户名 | 显示名 | 演示密码 | 角色 / 用途 |
| --- | --- | --- | --- |
| `admin` | 系统管理员 | `DemoAdmin123` | 系统管理员：用户、用户组、连接器、全部审计；不默认读 L2 原文、不能给自己授权 |
| `zhangwei` | 张伟 | `DemoUser123` | 运营负责人 / 资源所有者：运营周会、客户成功案例库、高管驾驶舱等 7 个项目 |
| `lina` | 李娜 | `DemoUser123` | 运营分析 / 普通用户：运营分析组成员；有多条授权与待审批申请 |
| `wangqiang` | 王强 | `DemoUser123` | 研发负责人 / 资源所有者：研发知识库、市场活动素材等 5 个项目 |
| `chenjing` | 陈静 | `DemoUser123` | 市场专员 / 普通用户：运营分析组成员；有一条待审批申请 |

用户组：

- **运营分析组**：owner 张伟；成员 李娜、陈静。对 `客户成功案例库` 有生效的项目级 `view` 授权。
- **研发文档组**：owner 王强；成员 李娜。

连接器（均已在线，由演示脚本后台启动）：

- **张伟的本机连接器**：HTTPS 端口 `9443`、本地 MCP HTTP 回环端口 `9445`，承载运营周会、客户成功案例库、高管驾驶舱、数据治理规范、财务报销指南、季度经营复盘、客服常见问题。
- **王强的本机连接器**：HTTPS 端口 `9444`、本地 MCP HTTP 回环端口 `9446`，承载研发知识库、市场活动素材、产品需求池、销售培训资料、招聘面试题库。

### 3.1 本地 MCP

演示连接器以 `serve --config` 运行，不是安装实例；每个连接器使用独立的配置目录（即该实例的宿主数据目录/工作根，含 `connector.json` 与 `secrets/pat.txt`）与 PAT 文件。MCP 地址、PAT 文件与工作根：

| 连接器 | 开发演示地址 | 独立演示地址 | PAT 文件 / 工作根 |
| --- | --- | --- | --- |
| 张伟 | `http://127.0.0.1:9445/mcp` | `http://127.0.0.1:9545/mcp` | 开发工作根 `tmp/demo/zhangwei`（PAT：`tmp/demo/zhangwei/secrets/pat.txt`）；独立工作根 `<部署目录>/app/tmp/demo/zhangwei`（PAT：`<部署目录>/app/tmp/demo/zhangwei/secrets/pat.txt`） |
| 王强 | `http://127.0.0.1:9446/mcp` | `http://127.0.0.1:9546/mcp` | 开发工作根 `tmp/demo/wangqiang`（PAT：`tmp/demo/wangqiang/secrets/pat.txt`）；独立工作根 `<部署目录>/app/tmp/demo/wangqiang`（PAT：`<部署目录>/app/tmp/demo/wangqiang/secrets/pat.txt`） |

`demo-info.json` 的 `connectors.<owner>` 也列出 `mcp_url` 与 `pat_file`。客户端配置示例（PAT 从文件读取；不要写入日志/仓库；`Host` 由 URL 自动匹配 `127.0.0.1:<port>`）：

```json
{
  "mcpServers": {
    "feedstock-zhangwei": {
      "url": "http://127.0.0.1:9545/mcp",
      "headers": { "Authorization": "Bearer <PAT>" }
    }
  }
}
```

`feedstock-connector mcp config --client` 用于已安装实例；演示连接器直接用上面的 URL 与 PAT 文件配置 MCP 客户端。演示连接器的本地 MCP 提供 5 个工具：3 个中心工具（检索/详情/申请）+ 只读 `feedstock_get_ingest_guide`（与 `feedstock-connector-agent guide` 同一份指南）与 `feedstock_get_ingest_work_root`（返回演示宿主配置目录，即上表工作根；演示 raw `serve` 不注入 `FEEDSTOCK_CONNECTOR_WORK_ROOT`，也**不**返回 `/data`）。

演示环境没有安装实例指针与 `install.env`，宿主机 agent CLI 直接以工作根选择演示实例（使用演示连接器自己的 `connector.json`、`secrets/pat.txt` 与 CA；不需要传任何凭据）：

```bash
# 开发演示（张伟连接器为例；王强用 tmp/demo/wangqiang）
feedstock-connector-agent --work-root tmp/demo/zhangwei validate --request ./ingest-request.json
feedstock-connector-agent --work-root tmp/demo/zhangwei ingest --request ./ingest-request.json
feedstock-connector-agent --work-root tmp/demo/zhangwei download --project-id <uuid> --file-id <uuid> --out ./report.md
# 独立演示：--work-root <部署目录>/app/tmp/demo/zhangwei
```

`feedstock_get_ingest_work_root` 返回的值可直接作为上述 `--work-root`；不要把演示连接器当作已安装实例，也不要给 agent CLI 传 `--config`/`--pat`/`--home`（这些旧参数已移除）。本地 MCP 为明文 HTTP 回环，无需测试 CA；浏览器下载仍走连接器 HTTPS，需要信任测试 CA（见 [mcp.md](mcp.md)）。

## 4. 演示数据一览

### 4.1 项目与文件

默认“发现”页按更新时间倒序，重点展示项目在前（`高管驾驶舱` 仅 owner/admin 可见；`客户成功案例库` 为 restricted，运营分析组成员可见）：

| 项目 | 连接器 / 所有者 | 可见性 | 文件（密级） | 说明 |
| --- | --- | --- | --- | --- |
| 高管驾驶舱 | 张伟 / 张伟 | hidden | 经营/月度分析.md (L2)、经营/风险清单.md (L2) | 仅张伟与 admin 可见；admin 仅能看描述符，不能取 L2 原文 |
| 运营周会 | 张伟 / 张伟 | public | 收入/周报.md (L2)、项目/计划.md (L1)、人员/名单.md (L1)、会议纪要/第48周.md (L1) | 主演示项目：L2 需申请，L1 登录用户可直接取数 |
| 客户成功案例库 | 张伟 / 张伟 | restricted | 客户/案例复盘.md (L2)、方案/交付手册.md (L2)、客户/续约记录.md (L2) | 运营分析组有 view；李娜有案例复盘 fetch_raw（可下载） |
| 研发知识库 | 王强 / 王强 | public | 规范/编码规范.md (L1)、规范/评审流程.md (L1)、模板/上线检查单.md (L1) | 全 L1，公开可见、直接取数 |
| 市场活动素材 | 王强 / 王强 | public | 活动/双十二方案.md (L1)、物料/宣传文案.md (L1)、内部/预算底稿.md (L2, hidden) | 隐藏文件只对 owner/admin 可见描述符 |
| 数据治理规范 | 张伟 / 张伟 | public | 规范/指标口径.md (L2)、规范/质量检查.md (L1) | 陈静有一条待审批的指标口径申请 |
| 产品需求池 | 王强 / 王强 | public | 需求/需求池.md (L1)、需求/排期.md (L2) | 李娜申请排期被王强拒绝（rejected 示例） |
| 季度经营复盘 | 张伟 / 张伟 | public | 复盘/经营分析.md (L2)、复盘/行动计划.md (L1) | 关键词/语义检索示例 |
| 财务报销指南 | 张伟 / 张伟 | public | 财务/报销流程.md (L1)、财务/常见问题.md (L1) | 全 L1 |
| 销售培训资料 | 王强 / 王强 | public | 培训/新人手册.md (L1)、培训/话术库.md (L1) | 全 L1 |
| 招聘面试题库 | 王强 / 王强 | public | 面试/题库.md (L2)、面试/评估表.md (L1) | 混合密级 |
| 客服常见问题 | 张伟 / 张伟 | public | 客服/FAQ.md (L1)、客服/升级流程.md (L1) | 全 L1 |

> 页面共 12 个项目，“每页”默认 10 条，可演示分页（第 2 页为较早接入的项目）。

### 4.2 授权与待办

| 状态 | 发起/审批 | 资源 | 主体 | 用途 |
| --- | --- | --- | --- | --- |
| `pending` | 李娜申请 → 张伟待办 | 运营周会 / 收入/周报.md（fetch_raw） | 用户：李娜 | 核对本周回款数据，准备周会汇报 |
| `pending` | 陈静申请 → 张伟待办 | 数据治理规范 / 规范/指标口径.md（fetch_raw） | 用户：陈静 | 核对指标口径，更新日报模板 |
| `active` | 张伟发起/批准 | 客户成功案例库（项目级 view） | 组：运营分析组 | 运营分析组查阅客户案例与交付手册 |
| `active` | 李娜申请 → 张伟批准 | 客户成功案例库 / 客户/案例复盘.md（fetch_raw） | 用户：李娜 | 复盘重点客户案例，准备分享材料 |
| `active` | 张伟发起/批准 | 运营周会（项目级 manage_grants） | 用户：李娜 | 协助张伟管理周会材料的访问授权 |
| `rejected` | 李娜申请 → 王强拒绝 | 产品需求池 / 需求/排期.md（fetch_raw） | 用户：李娜 | 了解研发排期，协调运营活动上线 |
| `revoked` | 陈静申请 → 陈静撤回 | 运营周会 / 收入/周报.md（fetch_raw） | 用户：陈静 | 临时查看收入数据 |

审计已包含：登录、建号、建组、连接器创建、项目接入、摘要/discoverability 修改、授权申请/审批/拒绝/撤回、ticket 签发与核销（自检下载）等。

## 5. 建议演示动线（约 8–12 分钟）

### 5.1 李娜视角：发现 → 申请 → 取数（约 4 分钟）

1. 登录 `lina`，进入 **发现**：
   - 默认列表显示 11 个可见项目（看不到 `高管驾驶舱`）；
  - 搜索关键词 `收入` → 命中 `运营周会`；切换 **语义** 搜 `回款` → 命中 `运营周会`；语义搜 `招聘数据` → 首位为 `招聘面试题库`（按名称/标签/路径词法与元数据/摘要向量加权 RRF 排序，`数据治理规范` 若出现排在其后）；语义/混合搜 `FAQ` → 命中 `客服常见问题`（标签/路径词法；默认元数据准入下限 0.58、摘要准入下限 0.50）；混合搜 `客户案例` → 命中 `客户成功案例库`；
   - 演示过滤：密级 `L2`、标签、访问状态；切换每页 5/10/20 条演示分页；
   - 卡片展示连接器、摘要、标签、最高密级、所有者、更新时间、离线标记、命中文件与摘要片段、访问状态汇总。
2. 展开 `运营周会` 详情：`收入/周报.md` 显示 **审批中**（已有 pending 申请）；`项目/计划.md` 显示 **可直接获取**（L1）；离线标记为在线。
3. 打开 `客户成功案例库`（restricted，因组授权可见）：`客户/案例复盘.md` 显示 **已有授权** → 点击下载，浏览器走 center ticket → 直连连接器 `9443` → 校验 SHA-256 并保存文件。可在 **审计**（李娜只看到自己的操作）看到 `ticket.issue`/`ticket.redeem`。
4. 对另一个 L2 文件（如 `方案/交付手册.md`）点击 **申请访问**，填写用途与期限提交 → 生成待审批申请（后续可在张伟待办批准）。
5. 打开 **个人令牌**：查看李娜的演示令牌列表；可现场创建一个新的个人令牌（明文只显示一次）再撤销。
6. 打开 **待办**：可见自己发起的待审批申请（李娜的 `收入/周报.md` 申请）。

### 5.2 张伟视角：审批、管理、组动态（约 4 分钟）

1. 切换登录 `zhangwei`（资源所有者）：
   - **待办**：看到李娜的 `收入/周报.md` 与陈静的 `规范/指标口径.md` 两条 pending 申请（含资源摘要、申请人、用途、期限）；现场 **批准** 李娜的申请，**拒绝** 陈静的申请（或反过来演示拒绝）。
   - 回到李娜视角刷新：`收入/周报.md` 变为 **已有授权** 并可下载；被拒绝的申请不再可用。
2. **管理**：按连接器 → 项目 → 文件树浏览；查看 `运营周会`（L1/L2）、`客户成功案例库`（restricted）、`高管驾驶舱`（hidden，仅 owner/admin 可见）；可编辑项目摘要/标签/discoverability 与文件摘要（discoverability 仅 owner/admin 可改）；所有者/管理员可删除项目在中心的目录与检索索引（不删除连接器原始数据，演示时谨慎）。
3. **授权**：查看/筛选授权（pending/active/rejected/revoked）；可主动发起授权（批量同密级校验、混合密级项目需拆单、`fetch_raw` 仅 L2、`manage_grants` 仅 owner/admin）；撤销普通授权；`客户成功案例库` 的组 view 授权可现场撤销/恢复，观察李娜/陈静可见性变化。
4. **用户组**：进入 `运营分析组`，把陈静移出组 → 陈静立即失去 `客户成功案例库` 访问；再加回 → 恢复（组授权动态生效）。
5. **连接器**：看到两个连接器均在线、所属人、版本、磁盘、最近心跳；管理员可查看全部，普通用户只看自己的；重置/撤销凭据会立即使旧凭据失效（演示时谨慎，演示后 `scripts/demo-up.sh` 可重置）。
6. **高管驾驶舱**：`zhangwei` 作为 owner 可看到 hidden 项目描述符；admin 也能看到描述符但不能取 L2 原文（可在审计里看到拒绝记录）。

### 5.3 王强视角：他人资源与拒绝（约 2 分钟）

1. 登录 `wangqiang`：只能看到自己的 5 个项目 + 公开/被授权项目；看不到张伟的 `客户成功案例库` 与 `高管驾驶舱`。
2. `市场活动素材`：owner 王强可在管理页看到 `内部/预算底稿.md`（hidden，L2），可编辑其 discoverability；该文件不会出现在李娜的详情/检索中。
3. 李娜对 `产品需求池/需求/排期.md` 的申请已被王强拒绝（授权页 `rejected`）；可现场让李娜再申请一条，王强在待办中拒绝，演示审批留痕。

### 5.4 管理员视角：账号、组、连接器、审计（约 2 分钟）

1. 登录 `admin`：导航多出 **用户**；**审计** 可看全部记录，按动作（`auth.login`、`ingest.submit`、`grant.approve`、`ticket.issue`、`ticket.redeem` 等）、资源、决策、时间过滤；不显示密码/凭据/ticket 明文/原文。
2. **用户**：可创建用户（初始密码只显示一次，首次登录强制改密）、停用/启用、重置密码；停用后该用户现有会话/个人令牌立即失效（可现场用陈静演示，再启用恢复）。
3. **用户组**：创建组、改负责人、加/删成员；**连接器**：查看全部连接器、重置/撤销凭据；**个人令牌**：管理员自己的个人令牌列表。
4. 越权演示：管理员尝试给自己授权会被拒绝；访问 L2 原文（无授权）被拒绝并留审计；hidden 资源仅描述符可见、原文不可取。

## 6. 常见问题

| 现象 | 处理 |
| --- | --- |
| 打开 `https://localhost:8443` 报证书错误 | 导入仓库固定测试 CA `docker/certs/test-ca.crt`（步骤见 2.1），完全重启浏览器；或临时用 `--ignore-certificate-errors` 的演示 Chrome 窗口；不要用 HTTP |
| 页面能打开，但点下载报 `[network.error]`（无法连接中心服务）和/或 `[connector.unreachable]`（无法直连连接器） | 典型原因是 **Windows 浏览器尚未信任测试 CA**（或页面是在安装 CA / 切换 CA 之前打开的旧标签页）：① 运行 2.1 的 `windows-demo-setup.ps1`；② **完全关闭并重启 Chrome/Edge**（不是只刷新）；③ 重新打开 `https://localhost:8443/`。脚本会同时确认 8443/9443/9444 从 Windows 可达与 Windows 侧 TLS 可信。 |
| Windows PowerShell 里 `curl.exe` 报 `CRYPT_E_NO_REVOCATION_CHECK` | 测试 CA 没有 CRL/OCSP，Schannel 默认吊销检查会失败；用 `Invoke-WebRequest` 或 `curl.exe --ssl-no-revoke`；不影响浏览器/演示系统 |
| 为什么“设计和 WSL 有关”吗？ | 核心设计不变：浏览器仍直连连接器取数、中心不代理原文。WSL2 场景下 Windows 浏览器通过 `localhost`（WSL2 端口转发或 `netsh portproxy` 兜底）访问 8443/9443/9444；真正需要的是 Windows 信任测试 CA 与浏览器重启。真实部署时连接器在数据源机器上，`public_fetch_origin`/`external_ip` 使用调用方可达的地址并与证书 SAN 一致即可（见 deployment.md 第 11 节）。 |
| 登录报密码错误 | 演示账号固定密码见上表；若环境被改动，执行 `bash scripts/demo-up.sh` 重置演示数据 |
| 下载失败 / 连接器离线 | 确认连接器容器在运行（开发演示 `docker ps --filter name=feedstock-dev-demo-connector`；独立部署 `docker ps --filter name=feedstock-demo-connector`）；日志 `docker logs feedstock-dev-demo-connector-zhangwei` / `...-wangqiang`（独立部署用 `./demo.sh logs`）；`bash scripts/demo-up.sh` 或独立部署的 `./demo.sh up` 可重置演示数据并重启全部容器 |
| 端口被占用（8443/9443/9444，或 MCP 回环 9445/9446） | 先 `bash scripts/demo-down.sh --volumes --purge`；确认没有其它 E2E/连接器进程占用；MCP 端口可用 `DEMO_CONNECTOR_MCP_PORTS` 覆盖 |
| 想重新演示一遍 | `bash scripts/demo-up.sh`（会重置全部演示数据并重启连接器；约 1–2 分钟；**测试 CA 不变，无需重新安装信任**） |
| 想保留当前演示数据只重启服务 | 不推荐手工拼装；直接 `bash scripts/demo-up.sh`（独立部署 `./demo.sh up`）重置演示数据最省事。仅重启 Compose 可用 `bash scripts/dev-down.sh` + `bash scripts/dev-up.sh --no-build`（开发演示连接器容器随 Docker 保持/用 `docker start feedstock-dev-demo-connector-*` 恢复） |
| 演示结束 | `bash scripts/demo-down.sh --volumes --purge`（删除演示数据卷与 `tmp/demo`） |

## 7. 与验收环境的关系

- 演示脚本与数据是**附加的展示辅助**，不改变 `docs/design/acceptance.md` 的验收口径；验收仍以 `scripts/e2e.sh --with-gates` 与 [docs/acceptance-record.md](acceptance-record.md) 为准。
- 演示数据全部合成、固定账号与密码仅本机演示使用；不要提交 `tmp/demo/`（已 gitignore）。
- 真实业务语料 L5 验收、Windows/macOS 连接器、Edge 人工验收、真实 CA 信任与 systemd 服务化仍未完成，详见 [docs/acceptance-record.md](acceptance-record.md) 第 3 节。
