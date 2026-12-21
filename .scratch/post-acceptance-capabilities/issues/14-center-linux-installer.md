Status: done
Type: task
Area: deployment
Blocked by: 11, 12, 13
Write scope: `scripts/install-center.sh`, `scripts/package-center.sh`（如产出发布包）, `docs/center-install.md`

# 14 中心 Linux 交互式部署与发布包

## 背景

当前启动中心主要依赖开发/验收脚本（固定测试 CA、默认端口、开发 Compose 项目）。部署到 Linux 主机需要一个终端交互入口：生成独立配置和自签 CA/证书、设置端口与访问主机、启动 Compose、交付管理员初始密码和 CA 信任方式，并保留可重复升级/运维的入口。

## 范围

- 新增 Linux 安装脚本（建议 `scripts/install-center.sh`），交互式，支持非交互参数供任务 17 自动化：
  - 检查 Linux、Docker/Compose、openssl、curl；缺少依赖时明确退出；
  - 询问/接收：安装目录、访问主机（DNS/IP，用于证书 SAN 与 `WEB_ORIGIN`）、HTTPS 端口、管理员用户名/初始密码（允许自动生成）、TLS 模式（生成自签部署 CA 或使用已有 CA 证书/私钥）、是否安装 CA 到系统信任、是否启用连接器证书签发、是否构建镜像；
  - 生成独立 Compose 项目/网络/数据卷/env 文件（`0600`）、随机 JWT/DB 密钥；使用任务 13 的 SANS 与 CA 配置；启用签发时用 `docker/compose.connector-ca.yaml` 覆盖并注入 CA 私钥只读挂载；
  - 启动 db/embedding/center，等待健康检查；输出访问地址、CA 文件路径/指纹、公开 CA 下载地址及供连接器 setup 核对指纹的提示、初始密码文件位置/读取方式（不打印明文）、管理命令；
  - 重复运行支持升级/重建镜像/重启并保留数据卷；只有显式要求时才重置数据（本任务可不提供重置开关，但文档要说明如何清理）；
  - 不默认使用固定测试 CA、不灌演示数据、不调用 E2E/E2E 重置。
- 提供轻量管理入口（可在安装目录生成脚本，支持状态/up/down/logs）或至少清晰命令说明；平台仅 Linux。
- 可选：新增 `scripts/package-center.sh` 产出包含源码快照/安装脚本/必要文档的可发布 tar.gz；若实现，安装脚本应能从解压包运行，构建产物和秘密不打包。
- 写 `docs/center-install.md`（交互步骤、非交互参数、CA/信任、证书签发开关、升级/清理、已知限制），不修改共享索引。

## 验收

- 在临时目录、独立 Compose 项目/端口上完成一次安装，健康检查通过；不触碰开发栈或人工验收环境。
- 生成的自签 CA/center 证书 SAN 包含访问主机；`WEB_ORIGIN` 与访问地址一致；CA 指纹/信任说明正确，初始密码不以明文输出。
- 启用连接器证书签发时，中心容器能读取 CA 私钥且签发接口可用（与任务 12 联调）；不启用时不会挂载私钥。
- 重复运行不丢数据，脚本不打印任何 secret；错误路径（端口占用、构建失败、健康超时）有可操作诊断。
- 仅 Linux；不实现 systemd 服务化。

## 验证

- 运行安装脚本完成临时安装；检查 `docker compose ps`/健康检查/证书 SAN/权限；停止并清理临时容器、卷、目录。记录脱敏结果。

## Comments

### 交付信息

- 分支：`t14-center-installer`
- 实现提交：`1fe756c`（`feat(deploy): 新增中心 Linux 交互式安装器与发布包`）；后续修正 `46ced4a`（发布包/安装快照排除测试夹具）、`cc308a2`（清理钩子始终返回成功）；已合并 `integration/post-acceptance-capabilities`（`4aaf59a`、`68f7b79`）；本交付记录随后单独提交。
- 改动范围：`scripts/install-center.sh`（新增）、`scripts/package-center.sh`（新增）、`docs/center-install.md`（新增）。未改产品实现、`scripts/gen-certs.sh`、`docker/compose*.yaml`、测试 CA、共享索引（`README.md`、`docs/README.md`、`docs/current.md`、`docs/deployment.md` 等）与人工验收环境。
- 发布包：`feedstock-center-<version>.tar.gz`（只含源码/脚本/文档；不含 `tmp/`、构建产物、`tests/`、`src/connector/test/`、`web/test/`、仓库固定测试 CA、秘密、日志与私有密钥块）。最终验证使用 `feedstock-center-68f7b7980.tar.gz`（5,856,177 字节、351 个文件、sha256 `4889f00b7a592e5e5f55e86e6b68ae9d6d5c160596f1ce800cbc7889138e939c`）。

### 安装器、参数与目录布局

- 用法：`bash scripts/install-center.sh`（交互）；`--non-interactive` + 参数/环境变量（自动化）；`--help` 列出全部参数、默认值、环境变量与示例。完整说明见 `docs/center-install.md`。
- 默认值：安装目录 `/opt/feedstock-center`、访问主机 `localhost`、HTTPS 端口 `9043`、Compose 项目/网络 `feedstock-center`（网络默认同项目）、管理员 `admin`、初始密码留空（首次启动由中心随机生成）、TLS 模式 `self-signed`、签发 `auto`（自签开/组织 CA 关）、允许域名默认取非 loopback DNS 访问主机、允许 CIDR 空、证书有效期 `720h`、最大 SAN `8`、构建开启、系统信任不安装、健康超时 `300s`。
- 非交互参数与环境变量：`--install-dir`/`CENTER_INSTALL_DIR`、`--host`、`--port`、`--project-name`、`--network`、`--admin-user`、`--admin-password`/`--admin-password-file`、`--tls-mode`、`--ca-cert`、`--ca-key`、`--tls-cert`、`--tls-key`、`--issuance auto|on|off`、`--allowed-domains`、`--allowed-cidrs`、`--cert-ttl`、`--max-sans`、`--trust-system-ca`/`--no-trust-system-ca`、`--build`/`--no-build`、`--force-certs`、`--health-timeout`；环境变量统一 `CENTER_INSTALL_*`（名称、默认值、优先级与行为逐项写入 `--help` 与 `docs/center-install.md`）。命令行 > 环境变量 > 已有安装值 > 默认值。
- 交互：中文提示；密码用 `read -s` 不回显；逐项给出当前/默认值，确认后执行（`n` 取消不产生更改）；已有安装以当前值/保留密钥为默认。安装器不打印密码/JWT/数据库口令/env 内容；构建/启动输出与失败日志末尾统一对已知秘密字面量脱敏。
- 目录布局：`<安装目录>/app`（自包含源码快照；`app/tmp/certs` 证书、`app/tmp/logs` 日志）、`center.env`（`0600`，含随机 JWT/DB 口令与可选初始密码）、`install.env`（`0644` 非秘密状态：项目/网络/端口/主机/CA 指纹/签发开关/信任状态/版本）、`center.sh`（`0755` 管理入口）、`install-info.txt`（访问地址、CA 指纹、读取方式与管理命令，非秘密）、`.docker-config/`（仅 `~/.docker` 不可写时）。源码快照保留 `docker/compose.yaml` 的 `../tmp/certs` 与构建上下文 `..` 布局。
- 隔离：独立 `COMPOSE_PROJECT_NAME`/`COMPOSE_NETWORK`/`CENTER_PORT`、镜像标签 `<project>-center:<version>`/`<project>-embedding:<version>` 与数据卷 `<project>_pgdata`/`<project>_center-data`；执行 Compose 时清除同名环境变量与 `COMPOSE_*`，避免被当前 shell 的开发栈变量覆盖。`feedstock`、`feedstock-demo` 项目/网络名与 `0.0.0.0`/`::` 访问主机被拒绝；端口、授权/数据卷与开发栈、人工验收栈隔离。
- 不默认使用测试 CA、不灌演示数据、不调用 E2E；自签 CA 与中心证书由安装器调用 `gen-certs.sh`（`FEEDSTOCK_CA_CERT/KEY`、`CENTER_EXTRA_SAN_DNS/IPS`）签发；生成后删除未使用的 `connector.*` 开发叶子。
- 管理入口：`<安装目录>/center.sh`（`status|info|ca|up|down [--volumes]|logs|read-password|help`）；`ca` 输出 `CA_CERT=`、`CA_FINGERPRINT=`、`PUBLIC_CA_URL=`；`read-password` 需显式调用，安装器与 `info`/`status` 不打印明文。初始密码位于容器 `/data/admin-initial-password`（卷 `<project>_center-data`，`0600`），仅首次初始化有效。

### 证书、CA 与签发开关行为

- 自签模式：生成部署独占 CA（`CN=feedstock Deployment CA`、RSA 3072、`CA:TRUE,pathlen:0`、10 年；`ca.crt` 0644 / `ca.key` 0640 启用签发、0600 关闭签发）；拒绝 `CN=feedstock Test CA` 测试 CA；中心证书 SAN 含访问主机（DNS 或 IPv4/IPv6）+ `localhost`/`127.0.0.1`，`WEB_ORIGIN=https://<访问主机>:<端口>`。
- 启用签发（`on` 或 self-signed 默认）：使用 `docker/compose.connector-ca.yaml`，CA 证书/私钥只读挂载到 `/certs/deploy-ca.crt`、`/certs/deploy-ca.key`，注入 6 个 `CONNECTOR_*` 变量；`HOST_GID` 取 `id -g` 并对齐证书目录/私钥属组（目录 0750、`center.key` 0640、`ca.key` 0640）。
- 关闭签发（`off` 或 org-ca 无 CA 私钥）：生成 `app/docker/compose.ca-only.generated.yaml`，仅设置 `CONNECTOR_CA_CERT_FILE=/certs/ca.crt`、`CONNECTOR_CA_KEY_FILE=""`；基础 Compose 已只读挂载 CA 证书，因此 `GET /api/v1/ca` 保持可用且不挂载 CA 私钥；`ca.key`（若保留）权限 0600。安装器启动后校验容器内不存在 `/certs/deploy-ca.key` 与 `/certs/ca.key`。
- 组织 CA：`--tls-mode org-ca --ca-cert <链> --ca-key <key>` 用组织 CA 签发/重签中心证书；只给 CA 证书（无 CA 私钥）时须 `--tls-cert/--tls-key` 提供预签中心证书（校验链、SAN、私钥、有效期），签发强制关闭。提供过 CA 私钥时复制到 `app/tmp/certs/ca.key`（启用 0640/关闭 0600；关闭时不挂载）；无 CA 私钥时移除 `ca.key`。初始校验/启动拒绝加密私钥、首张非 CA、过期/30 天内到期、CA/私钥不匹配、链或 SAN 不匹配的证书。
- 中心证书以单文件 bind mount 进入容器：安装器在 `up -d` 后重建 `center` 容器（`--force-recreate --no-deps center`，不动 db/embedding 与数据卷），确保主机上重签/替换的证书文件真正生效；`center.sh up` 同样重建 center 容器。该点在联调中发现并修复（同一 Compose 配置下 `up -d` 不会因证书文件内容变化重建容器）。
- 启动后自检：健康检查（访问主机 SNI/证书校验，连接经本机 127.0.0.1）、`GET /api/v1/ca`（200、`Content-Type`、`no-store`、响应头与响应体首张证书指纹均等于本地 CA 指纹、响应体无 `PRIVATE KEY`）、只读挂载与容器内 CA 材料可读性、`feedstock-center serve --config-check`、`/data/admin-initial-password` 权限 600。任一关键校验失败非零退出并给出诊断；构建/启动失败诊断经脱敏后输出并指向 `app/tmp/logs/install-*.log`。
- 重复运行：保留数据卷（CreatedAt 不变）、部署 CA、随机 JWT/DB 口令与初始密码文件；`--project-name`/`--network` 不可变（避免切换数据卷）；`--host`/`--port`/`--tls-mode` 可切换，按需重签中心证书；`--force-certs` 仅重签叶子（CA 不变）；`--build` 默认，`--no-build` 复用对应版本镜像。`--admin-user`/初始密码修改仅对全新数据卷的首次初始化生效，已有卷会警告不重置。
- 重置/清理：无自动重置开关；`center.sh down` 保留数据卷，`center.sh down --volumes` 显式删除数据卷；删除安装目录不会删除命名卷；系统信任文件/浏览器信任/镜像需按文档手动清理。

### 真实安装验证（脱敏结果）

环境：Linux、Docker 29.7.2、Compose v5.5.0、OpenSSL 3.0.2、curl 7.81.0；worktree 内临时目录 `tmp/t14-final`（仓库外为临时目录），项目 `feedstock-install-14`、网络 `feedstock-install-14`、端口 `9043`、访问主机 `127.0.0.2`；未触碰开发栈（`feedstock`，8443）与人工验收环境（`feedstock-demo`，8543）。测试脚本 `tmp/t14-tests/final_verify.sh` 与 `api_check.py`、`scan_secrets.py` 为临时验证脚本（未提交，验证后与发布包、临时目录一并清理）。

- 从发布包解压后直接运行安装器（`--non-interactive --build --tls-mode self-signed --issuance on --allowed-domains connector.example.internal --allowed-cidrs 192.0.2.0/24 --cert-ttl 24h --max-sans 4 --host 127.0.0.2 --port 9043 --project-name feedstock-install-14 --admin-password-file ...`）：首次安装含构建约 17s（本机构建缓存命中；冷构建耗时取决于网络/机器）；健康检查 `https://127.0.0.2:9043/api/v1/health` 返回 `{"status":"ok"}`。
- 权限：`center.env` 0600；证书目录 0750；`ca.crt`/`center.crt` 0644；`center.key`/`ca.key` 0640（启用签发）；`ca.key` 属组等于 `HOST_GID`；`docker inspect` 显示 `/certs/deploy-ca.key`、`/certs/ca.crt`、`/certs/center.crt`、`/certs/center.key` 均只读；容器内 `/data/admin-initial-password` 600。
- 证书：`CN=feedstock Deployment CA`；中心 SAN `DNS:localhost, IP:127.0.0.1, IP:127.0.0.2`；`openssl verify -verify_ip 127.0.0.2` 通过；CA 指纹为 64 位小写 hex，`install.env`、`center.sh ca`、`/api/v1/ca` 响应头/响应体一致。
- 启用签发 API：初始密码登录 → 强制改密 → 新密码登录 → 创建连接器与 PAT → 使用 EC P-256 公钥申请证书（SAN：`dns:localhost`、`dns:connector.example.internal`、`ip:192.0.2.10`）返回 200；独立校验叶子链、SAN、EKU serverAuth、公钥匹配、`fingerprint_sha256`、CA 指纹；负向：`dns:center` → 422 `reserved_name`、`ip:198.51.100.10` → 422 `not_allowed`、5 个 SAN 超 `max-sans=4` → 422 `validation.failed`。（访问主机为 loopback 时按策略 loopback 优先放行；中心自身身份拒绝由任务 12 测试覆盖。）
- 重跑（同目录 `--build --issuance off`）：约 4s；数据卷 CreatedAt 不变、CA 指纹不变、`/data/admin-initial-password` 内容哈希不变、改密后管理员/连接器/PAT 仍有效；`ca.key` 变 0600、生成 CA-only 覆盖、`/certs/deploy-ca.key` 不存在、`/api/v1/ca` 仍 200、签发返回 503 `connector.certificate_unavailable`。
- 管理入口：`center.sh info/ca/status/logs` 正常；`read-password` 与初始密码文件一致（未打印）；`down` 后数据卷保留、`up --no-build` 健康恢复；`down --volumes` 删除数据卷。
- 组织 CA：`--tls-mode org-ca --ca-cert <org-chain> --ca-key <org-key> --issuance off` 成功，CA 切换为组织 CA（指纹一致），`ca.key` 0600 且不挂载、`/ca` 可用、签发 503、数据保留；删除 `ca.key` 后以 `--ca-cert + --tls-cert/--tls-key`（无 CA 私钥）安装成功，预签证书原样生效、`ca.key` 不存在、`/ca` 可用、签发 503、数据保留。
- 附加手工验证：`--host ::1`（IPv6）与自签切换成功（SAN 含 IPv6、`WEB_ORIGIN=https://[::1]:9043`、健康与 `/ca` 正常、数据保留）；`--force-certs` 时 CA 不变、中心证书重签并重建容器；伪终端（`script`）验证交互提示、取消与已有安装交互重跑（org-ca 无 CA 私钥）成功；`--trust-system-ca` 在非 root/无免密 sudo 环境按预期失败且未写系统目录（成功路径需在可 root/免密 sudo 的主机验证）。
- 错误路径：端口占用（报占用并提示换端口/停占用者）、系统信任权限不足（提示 root/sudo/手动导入）、构建失败（注入错误 `GO_DOWNLOAD_URL`；旧栈保持健康、诊断指向日志）、健康超时（注入非法 `CLOCK_OFFSET`；输出容器状态与脱敏日志，恢复后 `center.sh up` 健康）、依赖缺失（列出缺失命令与安装提示）、非 Linux（明确拒绝）。
- 秘密扫描：31 个安装输出/日志/安装信息文件、4 个秘密（JWT、DB 口令、初始密码、密码文件）0 命中；安装输出、`install-info.txt` 与 `app/tmp/logs` 均无明文密码；测试密码含单引号、`$`、`#`、反斜杠、空格与数字，经密码文件传入，未打印/未落入日志。
- 合并后复测：合并 `integration/post-acceptance-capabilities`（任务 15、04）后重建发布包并重跑上述 50 项验证全部通过；`bash scripts/check-docs.sh` → OK（80 个 Markdown、576 条相对链接）；`bash -n scripts/install-center.sh scripts/package-center.sh`、`docker compose config`（启用/禁用签发两种合并）、`git diff --check` 通过。
- 清理：`center.sh down --volumes` 后删除项目镜像；`docker ps/volume ls/network ls/images` 均无 `feedstock-install-14*` 残留；临时安装目录、发布包与验证脚本已删除；端口 9043 空闲；未写系统信任文件；开发栈 `feedstock-center-1` 与人工验收栈 `feedstock-demo-center-1` 仍健康运行。

### 给任务 15 / 17 的联调要点

- **安装（任务 17 自动化示例）**：

  ```bash
  bash scripts/package-center.sh
  tar -xzf tmp/center-package/feedstock-center-<version>.tar.gz
  cd feedstock-center-<version>
  bash scripts/install-center.sh --non-interactive \
    --install-dir <临时目录>/install --host 127.0.0.1 --port 9043 \
    --project-name feedstock-install-17 --network feedstock-install-17 \
    --admin-user admin --admin-password-file <0600 密码文件> \
    --tls-mode self-signed --issuance on \
    --allowed-domains <连接器子域后缀> --allowed-cidrs <连接器网段> \
    --build
  ```

  禁用签发验证：同目录重跑并加 `--issuance off --build`（或 `--no-build`）；`/ca` 仍可用，签发 503。
- **读取安装结果（不打印秘密）**：`<安装目录>/center.sh ca` → `CA_CERT=`、`CA_FINGERPRINT=`、`PUBLIC_CA_URL=`；`install.env` 含 `PROJECT_NAME`、`CENTER_PORT`、`ACCESS_HOST`、`WEB_ORIGIN`、`TLS_MODE`、`ISSUANCE_ENABLED`、`CA_FINGERPRINT`、`ALLOWED_DOMAINS`、`ALLOWED_CIDRS`、`SOURCE_VERSION` 等非秘密状态；初始密码用 `<安装目录>/center.sh read-password` 显式读取（stdout）或 `docker compose ... exec center cat /data/admin-initial-password`，测试日志不要记录其输出。
- **任务 15（连接器 setup）**：使用 `center.sh ca` 的 `CA_FINGERPRINT`/`CA_CERT`（或 `/api/v1/ca` 响应头与首张证书独立计算）核对指纹；`setup` 的 `center_url` 为 `WEB_ORIGIN`（默认端口 9043 时形如 `https://<host>:9043`）；允许域名/CIDR 由安装器 `--allowed-domains`/`--allowed-cidrs` 写入 `CONNECTOR_CERT_ALLOWED_DOMAINS/CIDRS`；同机默认 loopback 可用，跨设备须用部署域名子域（如 `connector.<访问主机>`）或允许 CIDR 内非中心身份 IP（中心访问主机本身不可作连接器 SAN）；禁用签发时按 `setup` 的已有/组织预签证书路径处理，不静默降级。
- **任务 17（自动化）**：安装器与 `center.sh` 会在 `up` 后**重建 center 容器**以加载最新证书（数据卷保留），测试中可能看到 center 容器被重建，不应断言容器 ID 不变；`down` 保留卷、`down --volumes` 删除卷；`--project-name`/`--network` 在已有安装上不可变；`--host` 支持 DNS/IPv4/IPv6；首次构建需可用镜像源，`--no-build` 需先有对应版本标签镜像；系统信任成功路径需 root 或免密 sudo（当前验证环境无法执行，已测失败路径）；健康检查经本机回环 + SNI 验证，非回环 DNS 访问地址若本机不可解析仅告警，不阻塞安装；端口冲突预检失败可能留下仅含 `.docker-config` 的空安装目录，可直接复用或删除。清理建议：`center.sh down --volumes`，再删对应 `<project>-center:*`/`<project>-embedding:*` 镜像与临时目录，并确认无 `feedstock-install-*` 容器/卷/网络残留。

### 遗留 / 风险 / 共享索引接入

- 系统信任成功路径（root/免密 sudo）未在当前非特权环境实测；失败路径与“不静默声称成功”已验证，需在具备权限的主机（任务 17 或人工）补测。
- 部署 CA 不嵌入 X.509 name constraints；中心侧 SAN 裁决为权威控制（ADR 0011）；需要 name constraints 时使用组织 CA 自行配置。
- 不提供 CRL/OCSP/在线吊销、证书查询、自动续期/轮换、备份恢复、systemd/HA；CA 轮换需删除 `app/tmp/certs` 重装并重新分发信任（数据卷可保留）；无自动重置开关。
- 初始密码仅在首次初始化写入 `/data/admin-initial-password`；已有数据卷时改名/改初始密码不重置已存在管理员；`--admin-password` 可能出现在进程列表，自动化建议用密码文件或环境变量。
- 发布包不含 `tests/`、`src/connector/test/`、`web/test/`（含测试用 PEM 占位文本），因此包内部分开发文档指向测试目录的链接不适用；`docs/center-install.md` 的链接均指向包内存在文件。
- 共享索引未改：任务 19 需在 `docs/README.md` 接入 `docs/center-install.md`、`docs/deployment.md` 第 3/6/13 节补充安装器/`CENTER_EXTRA_SAN_*`/`CONNECTOR_*` 与部署 CA 说明、`docs/design/README.md` 接入 ADR 0011；任务 15 的 `docs/connector-setup.md` 目前将中心部署指向 `deployment.md`，可由任务 19 增补指向 `docs/center-install.md`。
