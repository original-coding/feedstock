Status: done
Type: task
Area: deployment
Blocked by: 11
Write scope: `scripts/gen-certs.sh`, `docker/compose.connector-ca.yaml`（新增）

# 13 证书与 SAN 生成脚本扩展

## 背景

中心安装器需要按实际访问地址签发中心证书（不只是 localhost/127.0.0.1），自签部署模式还需要把 CA 材料挂载给中心用于签发连接器证书。现有 `scripts/gen-certs.sh` 只支持固定的 center SAN，Compose 也没有 CA 私钥的挂载覆盖。

## 范围

- 扩展 `scripts/gen-certs.sh`（保持默认行为兼容开发/验收）：
  - 支持为 center 追加额外 SAN（DNS 与 IP，环境变量名称自定并在脚本帮助/注释说明；需去重、校验基本格式）；
  - 保留使用 `FEEDSTOCK_CA_CERT`/`FEEDSTOCK_CA_KEY` 的自定义 CA 模式，并确保 center 叶子由该 CA 签发；
  - 证书权限、复用/重签逻辑、输出不打印私钥；对无效 SAN 给出明确错误；
  - 不改变默认固定测试 CA 的行为，不自动轮换 CA。
- 新增一个可选的 Compose 覆盖文件（如 `docker/compose.connector-ca.yaml`），在启用连接器证书签发时把 CA 证书/私钥以只读方式挂载进 center，并注入任务 12 约定的环境变量；不修改基础 `docker/compose.yaml` 的默认行为，避免影响开发/验收栈。
- 确保任务 14 的安装器可以调用这两部分；与任务 12 的配置名称一致。
- 不修改人工验收环境或固定测试 CA 材料。

## 验收

- 在不使用测试 CA 的自定义 CA 场景，能用追加的 DNS/IP SAN 签发并验证 center 证书；默认脚本输出/路径/行为保持兼容。
- Compose 覆盖文件只增加所需挂载/环境变量；未启用时不改变任何服务行为。配置渲染检查通过。
- 脚本错误信息清晰且不包含私钥内容。

## 验证

- 在临时目录用临时 CA 运行 `gen-certs.sh`，用 `openssl verify`、`openssl x509 -ext subjectAltName` 检查；用 `docker compose config` 检查覆盖文件能否与基础文件合并（无需启动服务）。

## Comments

### 交付信息

- 分支：`t13-cert-scripts`
- 实现提交：`44b57e8`（`feat(scripts): 扩展中心 SAN 生成与连接器 CA Compose 覆盖`）；本交付记录随后单独提交。
- 改动文件：`scripts/gen-certs.sh`、`docker/compose.connector-ca.yaml`（新增）。未改 `docker/compose.yaml`、`docker/certs/` 固定测试 CA、人工验收环境与共享索引。

### 实现与使用说明

#### 1. `scripts/gen-certs.sh`

| 变量 | 作用 | 规则 |
| --- | --- | --- |
| `CENTER_EXTRA_SAN_DNS` | center 额外 DNS SAN | 逗号分隔；小写规范化并去重；合法 LDH 主机名（label 1..63、总长 ≤253，无通配符/下划线/端口/尾随点）；IP 字面量会提示改用 IP 变量 |
| `CENTER_EXTRA_SAN_IPS` | center 额外 IP SAN | 逗号分隔；支持 IPv4 与 IPv6；IPv4-mapped IPv6 归一为 IPv4、IPv6 按 RFC 5952 压缩；拒绝 CIDR、端口、方括号、zone id、前导零 |
| `EXTRA_SAN_IPS` | connector 额外 IP SAN（既有用途） | 逗号/空格分隔；只进入 connector，不进入 center；仍保留空项忽略的旧行为 |
| `FEEDSTOCK_CA_CERT` / `FEEDSTOCK_CA_KEY` | 自定义 CA 来源 | 须同时设置；用该 CA 签发 center/connector 并同步到 `<certs-dir>/ca.crt`、`ca.key`；不修改/不自动轮换该 CA |

- SAN 组成：center = 默认 `DNS:localhost,IP:127.0.0.1` + `CENTER_EXTRA_SAN_*`；connector = 默认 `DNS:localhost,IP:127.0.0.1` + 本机非回环 IPv4 + `EXTRA_SAN_IPS`。center 的额外 SAN 不再进入 connector 开发证书（避免携带中心访问身份；默认场景行为不变）。
- 校验先于写文件：空项、非法 DNS/IP、通配符、CIDR、冒号/IP 放错变量等均在创建目录/签发前报错，stderr 形如 `gen-certs: CENTER_EXTRA_SAN_DNS 无效：bad_host.example.com（...）`，退出码 2；不修改已有证书/CA，不输出私钥。
- 复用/重签：`leaf_ok` 要求当前 leaf 未过期、由当前 CA 签发、私钥匹配、且 SAN **覆盖**当前要求的全部项；缺项、损坏、换 CA 或 `--force` 时只重签对应叶子。DNS 大小写、IPv6 展开/压缩/大小写差异均按规范化比较，不会反复重签。
- 自定义 CA 模式：`--rotate-ca` 被拒绝（原行为会覆盖 `FEEDSTOCK_CA_*` 指向的文件）；固定测试 CA 默认仍只读。权限保持目录 `0755`、证书 `0644`、私钥 `0640`；输出仍只有路径与 SHA-256 指纹。
- 兼容性：默认无额外 env 时，产物集合、SAN、CA、权限与改动前脚本一致（已用改动前脚本做差分验证）。

#### 2. `docker/compose.connector-ca.yaml`

仅在显式启用连接器证书签发时叠加；未传该文件时基础栈行为不变：

```bash
docker compose --env-file <env-file> -f docker/compose.yaml -f docker/compose.connector-ca.yaml config
docker compose --env-file <env-file> -f docker/compose.yaml -f docker/compose.connector-ca.yaml up -d
```

- 只给 `center` 增加 6 个环境变量与 2 个只读 bind 挂载（容器内固定 `/certs/deploy-ca.crt`、`/certs/deploy-ca.key`），不覆盖其他 center env、不修改 db/embedding。
- host 变量：`CONNECTOR_CA_CERT_HOST_FILE`（默认 `../tmp/certs/ca.crt`）、`CONNECTOR_CA_KEY_HOST_FILE`（默认 `../tmp/certs/ca.key`，相对 `docker/`/Compose 项目目录）；实际部署应显式传绝对路径。
- 策略变量：`CONNECTOR_CERT_TTL`（默认 `720h`）、`CONNECTOR_CERT_ALLOWED_DOMAINS`（默认空）、`CONNECTOR_CERT_ALLOWED_CIDRS`（默认空）、`CONNECTOR_CERT_MAX_SANS`（默认 `8`），均以 `${VAR:-default}` 透传。
- 与任务 12 兼容：若基础 `docker/compose.yaml` 后续加入同名 env 透传，覆盖文件的固定容器路径与策略值优先；已用模拟基础 env 透传验证合并结果。
- CA 私钥只读挂载；center 以 uid `10001` + `HOST_GID` 运行，主机 CA 私钥需对该组可读（`gen-certs.sh` 产出的 `ca.key` 为 `0640` 组可读，需令 `HOST_GID` 与文件属组一致）。
- 仅需 `GET /api/v1/ca` 而不启用签发时**不要**使用本文件（它会挂载 CA 私钥并启用签发）；见下方给 14 的最小覆盖建议。

### 给 14 的接入要点

1. **调用顺序**：安装器生成/提供部署 CA 后，设置 `FEEDSTOCK_CA_CERT`、`FEEDSTOCK_CA_KEY`、`CENTER_EXTRA_SAN_DNS`/`CENTER_EXTRA_SAN_IPS`（实际访问主机；`WEB_ORIGIN` 保持一致），运行 `scripts/gen-certs.sh --dir <certs-dir>`。建议 `<certs-dir>` 为快照根下 `tmp/certs`（即脚本默认目录），这样基础 compose 的 `../tmp/certs/{ca.crt,center.crt,center.key}` 挂载可直接匹配；基础 compose 当前硬编码这些相对路径，若安装目录布局不同，需要 14/19 另行处理（不在 13 写入范围）。
2. **启用签发**：在 env 文件中设置 `CONNECTOR_CA_CERT_HOST_FILE=<certs-dir>/ca.crt`、`CONNECTOR_CA_KEY_HOST_FILE=<certs-dir>/ca.key`、`HOST_GID`（与证书文件属组一致）、`CONNECTOR_CERT_ALLOWED_DOMAINS`（部署域名，供连接器子域）、`CONNECTOR_CERT_ALLOWED_CIDRS`（连接器网段，按需），按需设置 `CONNECTOR_CERT_TTL`/`CONNECTOR_CERT_MAX_SANS`；Compose 追加 `-f docker/compose.connector-ca.yaml`。同机仅 loopback 时域名/CIDR 可留空。
3. **仅 `/ca`（组织 CA 只提供证书、不启用签发）**：不要传 `compose.connector-ca.yaml`；可在安装目录生成仅挂载证书的最小覆盖（或由 19 固化为仓库文件）：
   ```yaml
   services:
     center:
       environment:
         CONNECTOR_CA_CERT_FILE: /certs/deploy-ca.crt
       volumes:
         - type: bind
           source: ${CONNECTOR_CA_CERT_HOST_FILE:-../tmp/certs/ca.crt}
           target: /certs/deploy-ca.crt
           read_only: true
   ```
   此时 center 的 TLS 证书仍需组织预签 `center.crt`/`center.key`（`gen-certs.sh` 签发 center 需要 CA 私钥；该私钥不应仅为签发 center 而挂进中心）。
4. **连接器证书来源**：自动签发路径由任务 12/15 使用 `POST /api/v1/connectors/certificate/issue` 与 `GET /api/v1/ca`；`gen-certs.sh` 生成的 `connector.crt` 仍只用于开发/验收（不携带 `CENTER_EXTRA_SAN_*`，跨设备测试用 `EXTRA_SAN_IPS`）。
5. **CA 交接**：`<certs-dir>/ca.crt`（与 `ca.key` 分离）是安装器输出给连接器 `setup` 的信任锚；指纹按 ADR 0011 第 5.1 节独立计算。

### 验证命令与脱敏结果

全部在 worktree 内 `tmp/t13-tests/` 临时目录执行；固定测试 CA 与人工验收环境未触碰。临时测试脚本 `tmp/t13-tests/test_cert_scripts.py`（忽略目录，不提交）共 10 项通过。

- **自定义 CA + 额外 SAN**（临时自签 CA + `CENTER_EXTRA_SAN_DNS='Center.Example.Internal,alt.example.internal'` + `CENTER_EXTRA_SAN_IPS='192.0.2.10,2001:db8::10'` + `EXTRA_SAN_IPS='198.51.100.30'`）：
  - `openssl verify -CAfile <tmp deploy-ca.crt> center.crt connector.crt` → 两者 `OK`；固定测试 CA 不能验证通过。
  - center SAN：`DNS:localhost, IP Address:127.0.0.1, DNS:center.example.internal, DNS:alt.example.internal, IP Address:192.0.2.10, IP Address:2001:DB8:0:0:0:0:0:10`（默认保留、DNS 小写去重、IPv6 正确编码）。
  - connector SAN：默认 + 本机非回环 IPv4 + `IP Address:198.51.100.30`，不含 center 额外 SAN。
  - 权限：目录 `755`，`ca.crt`/`center.crt`/`connector.crt` `644`，`ca.key`/`center.key`/`connector.key` `640`；再次运行输出“复用”，证书/CA 哈希不变。
  - 输出仅路径与 SHA-256 指纹，无 `PRIVATE KEY` 或私钥正文。
- **重签感知**：仅加 `CENTER_EXTRA_SAN_DNS` → 仅 center 重签；再加 `CENTER_EXTRA_SAN_IPS` → 仅 center 重签且保留 DNS；大小写/展开形式变化不重签；换 CA → 两 leaf 重签；`--force` → 仅重签 leaf、CA 不变。
- **无效 SAN**：`bad_host.example.com`、`*.example.com`、`192.168.1.999`、`CENTER_EXTRA_SAN_DNS=192.0.2.10`、`10.0.0.0/24`、`2001:db8:::1`、`::1%eth0`、`[::1]`、空项、`EXTRA_SAN_IPS=not-an-ip` 等均非零退出（rc=2），stderr 指明变量与“无效”，无私钥内容，已有证书/CA 哈希不变，全新目录不产生证书/私钥。
- **默认场景**：临时目录、无额外 env → center SAN 精确为 `DNS:localhost,IP:127.0.0.1`；与改动前脚本基线对比：产物集合、center/connector SAN 集合、CA 内容与各文件权限一致；重复运行幂等；`sha256sum -c` 确认 `docker/certs/test-ca.{crt,key}` 未变。
- **自定义 CA 链**（临时中间 CA + 根 CA 合并 PEM）：`openssl verify -CAfile chain.crt center.crt` → `OK`；`ca.crt` 保留完整链（首张为签发 CA）。
- **Compose 渲染**：
  - `docker compose --env-file <tmp env> -f docker/compose.yaml -f docker/compose.connector-ca.yaml config --format json` → center 增加 6 个 `CONNECTOR_*` 变量（固定容器路径 + 透传策略值）与 `/certs/deploy-ca.{crt,key}` 只读 bind 挂载；基础挂载、其余 center 配置、db/embedding 均不变；未传覆盖文件时无 deploy CA 挂载、CA 相关 env 为空。
  - 默认策略渲染：`CONNECTOR_CERT_TTL=720h`、`CONNECTOR_CERT_MAX_SANS=8`、DOMAINS/CIDRS 为空，默认 host 路径解析到仓库 `tmp/certs/ca.{crt,key}`。
  - 模拟任务 12 基础 env 透传后合并：6 个变量取覆盖文件值、无重复挂载。
- `bash -n scripts/gen-certs.sh`、`bash scripts/check-docs.sh`、`git diff --check` 均通过。

### 遗留 / 风险 / 文档与集成

- **文档接入**：`docs/deployment.md` 第 3 节与 6.1 环境变量表、`docs/center-install.md` 尚未更新（按分工由 19/14 接入）：需补充 `CENTER_EXTRA_SAN_*`、`docker/compose.connector-ca.yaml`、`CONNECTOR_*` 与自定义 CA 行为；本 issue 与脚本头部注释已给出完整用法。
- **复用是“覆盖”语义**：从 env 移除某个额外 SAN 不会自动缩减已有 leaf 上的旧 SAN（当前要求已被覆盖即复用）；需要精确收缩时用 `--force` 重签或重建证书目录。
- **行为变化（有意）**：自定义 CA 模式下 `--rotate-ca` 直接拒绝，避免误覆盖 `FEEDSTOCK_CA_*` 指定文件；`EXTRA_SAN_IPS` 新增基本 IP 校验（非法值报错而非生成坏证书）；connector 开发证书不再继承 center 额外 SAN（默认场景不变）。
- **CA 文件形态**：`FEEDSTOCK_CA_CERT` 可为“签发 CA 在前”的证书链；只提供中间 CA 而无根 CA 时 `openssl verify` 会失败，需提供完整链或受信任根。
- **基础 compose 路径**：`../tmp/certs` 仍为硬编码相对路径；安装器需保持快照 `tmp/certs` 布局，或由 14/19 将证书路径参数化。
- 不提供 CRL/OCSP/CA 自动轮换；未改任务 11 契约与任务 12 实现；任务 12 合入后若基础 env 名称/默认值有变化，需重跑一次 `docker compose config` 合并检查。
