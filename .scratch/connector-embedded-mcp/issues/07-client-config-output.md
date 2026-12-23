Status: done
Type: task
Area: agent-access
Blocked by: none
Write scope: `scripts/connector-control.sh`、`scripts/connector-cli.sh`、`src/connector/windows/connector.ps1`、`src/connector/windows/feedstock-connector-cli.ps1`、`tests/connector/**`、`tests/deploy/**`、`docs/mcp.md`、`docs/connector.md`、`docs/connector-container.md`、`docs/connector-setup.md`、`docs/windows-connector-acceptance.md`、`docs/deployment.md`、`docs/acceptance-record.md`、`tests/connector/README.md`、`tests/deploy/README.md`、`.scratch/connector-embedded-mcp/spec.md`、`.scratch/connector-embedded-mcp/issues/07-client-config-output.md`

# 07 MCP 客户端配置输出格式修复

## 背景

用户从 `feedstock-connector mcp config` 的输出中复制 `mcp_servers` 片段到本地 MCP 客户端“添加 MCP 服务器 / 粘贴 JSON”后报错：

```text
无法识别的 JSON: Unexpected non-whitespace character after JSON at position 13 (line 1 column 14)
```

原因：
1. 输出字段是 `mcp_servers`（snake_case）且只是完整 JSON 的一个片段，直接粘贴不是合法完整 JSON 对象；
2. 客户端实际接受的格式是顶层 `mcpServers`（camelCase），服务条目无 `type` 字段，例如工作正常的配置：

```json
{
  "mcpServers": {
    "any_connectors": {
      "url": "http://127.0.0.1:4331/mcp",
      "headers": {
        "Authorization": "Bearer ac_..."
      }
    }
  }
}
```

需要让 `feedstock-connector mcp config` 直接生成可粘贴的客户端配置，且与上述格式一致；同时保持完整诊断 JSON 的自动化契约。

## 交付

1. **新增 `--client` 输出模式**（Linux `connector.sh`/全局 CLI、Windows `connector.ps1`/全局 CLI）：
   - `feedstock-connector mcp config --client` 在 stdout 只输出**可直接粘贴**的完整 JSON：
     ```json
     {
       "mcpServers": {
         "feedstock_mcp": {
           "url": "https://127.0.0.1:<CONNECTOR_PORT>/mcp",
           "headers": {
             "Authorization": "Bearer <PAT>"
           }
         }
       }
     }
     ```
     - 顶层键必须是 `mcpServers`（camelCase）；服务条目只含 `url` 与 `headers`（`headers.Authorization`），**默认不输出 `type`**（与用户客户端示例一致）。
     - 输出必须是完整、可解析 JSON 对象；不夹杂人读文本/前后缀；PAT 明文按设计输出。
     - 支持 `--home`/`FEEDSTOCK_CONNECTOR_HOME` 选择实例；PAT 缺失/未 setup/未安装/`--client` 与 `--json` 同时使用等错误按现有退出码（2）与中文提示；`listen_host` 非 loopback 提示仍写 stderr（不污染 stdout JSON）。
     - `mcp config --help`/`mcp --help` 明确 `--client` 输出可直接粘贴的客户端配置；如客户端要求显式声明传输类型，可按其文档补 `"type": "http"`。
   - `mcp config --json`（完整诊断）保持原有字段/顺序，**仅将 `mcp_servers` 字段改为 `mcpServers`**，并移除服务条目中的 `"type": "http"`（字段顺序：`transport,url,headers,ca_file,ca_fingerprint,data_dir,download_command,mcpServers,instructions`）；不再输出 `mcp_servers`。说明其用于诊断/自动化，不保证整段可直接粘贴为客户端配置。
   - 人读 `mcp config` 输出中的 `mcpServers` 示例同样改成上述可粘贴格式（无 `type`），并提示 `feedstock-connector mcp config --client` 可直接输出纯 JSON。
   - 全局 CLI（`scripts/connector-cli.sh`、`feedstock-connector-cli.ps1`）参数校验/转发需允许 `mcp config --client`（`--json` 白名单保持；不要把 `--client` 误当未知参数或全局参数）；实例控制入口 `connector.sh mcp config --client` / `connector.cmd mcp config --client` 也可直接使用。
2. **文档更新**：
   - `docs/mcp.md`：客户端配置主流程改为 `feedstock-connector mcp config --client`；示例 JSON 用 `mcpServers`、无 `type`（注明不同客户端可能要求 `type`/其他字段，按客户端文档映射）；`--json` 字段表改为 `mcpServers` 并说明诊断用途；`--client` 行为/错误/PAT 敏感提示；`mcp config` 帮助与客户端示例同步。
   - `docs/connector.md`、`docs/connector-container.md`、`docs/connector-setup.md`、`docs/windows-connector-acceptance.md`、`docs/deployment.md` 等将所有 `mcp_servers`/含 `type` 的 `mcpServers` 示例同步为 `mcpServers` + 无 `type`；补充 `--client` 命令/验收项；`docs/acceptance-record.md` 按最终门禁刷新。
   - `tests/connector/README.md`、`tests/deploy/README.md` 同步字段/测试矩阵/`--client` 覆盖。
   - `.scratch/connector-embedded-mcp/spec.md`（§3.3/§5）同步 `--client`/`mcpServers`/无 `type` 决策（保留 `--json` 完整字段）。
3. **测试/实栈更新**：
   - 更新所有断言：`mcp_servers`→`mcpServers`、移除条目 `type`、JSON key 顺序/列表；检查 `test-control-entry.sh`、`test-container-install.sh`、`test-standalone-install.sh`、`test-global-cli.sh`、`test-windows-files.sh`、`tests/deploy/mcp_checks.py`、`run_deploy_verification.py`、`run_offline_package_verification.py`、`deploy_helpers.py`（若有）。
   - 新增 `--client` 用例：输出为合法完整 JSON；顶层仅 `mcpServers`；服务 key `feedstock_mcp`、字段仅 `url`/`headers`（无 `type`）；`url`/`Authorization` 正确；`--home` 实例选择；PAT 缺失/未 setup/`--client`+`--json` 错误退出 2、stdout 为空；`listen_host` 非 loopback 时 stdout 仍为纯 JSON、提示在 stderr；Windows 静态断言覆盖 `--client`/无 type/`mcpServers`。
   - e2e：真实安装后用 `mcp config --client` 输出解析并按该 JSON 配置/调用 `/mcp`（可用现有 MCP probe 以 `url`/`headers` 发起 initialize/tools/list/tools/call），验证可直接使用；`mcp config --json` 字段更新断言。
   - 运行：`npm test && npm run typecheck`、6 个 `tests/connector/test-*.sh`、`check-docs.sh`、`package-skills.sh`（若改 docs/data-governance 则无需；本任务通常不改）、`package-connector.sh`、`e2e-installers.sh`、`e2e-offline-packages.sh --rebuild`（如需）、`e2e.sh --with-gates`；按最终 HEAD 刷新 `docs/acceptance-record.md`（包摘要/测试数/链接数/e2e 结果/未完成项保持如实）。
   - `git -c core.whitespace=cr-at-eol diff --check`。

## 验收

- `feedstock-connector mcp config --client` 输出与用户客户端示例同构：顶层 `mcpServers`，`feedstock_mcp` 条目仅有 `url` 与 `headers.Authorization`（无 `type`），可直接粘贴并被客户端解析。
- 人读输出示例同样匹配；`--json` 完整诊断字段改为 `mcpServers`/无 `type`，自动化/e2e 同步。
- Linux/Windows/全局 CLI/实例入口行为一致；错误/PAT/listen_host/`--home` 边界正确。
- 文档/验收记录/测试同步，全部门禁通过；不以放宽断言绕过。

## Comments

### 实现记录（E07 MCP 客户端配置输出格式修复）

分支 `e07-client-config`（基于 `fix/mcp-client-config@ce3f2cc`），验收基线提交 `ebacefc040dc`（`ebacefc`）。修复用户反馈：`mcp config` 输出从 `mcp_servers` 片段改为可直接粘贴的完整 `mcpServers` 客户端 JSON（无 `type`），`--json` 诊断字段同步改为 `mcpServers`/无 `type`。

#### 1. `mcp config --client`（Linux 控制入口 / 全局 CLI / Windows 模板）

`feedstock-connector mcp config --client` 在 stdout 只输出一个完整、可直接粘贴的 JSON 对象（无前后缀/人读文本/诊断字段）：

```json
{
  "mcpServers": {
    "feedstock_mcp": {
      "url": "https://127.0.0.1:<CONNECTOR_PORT>/mcp",
      "headers": {
        "Authorization": "Bearer <PAT>"
      }
    }
  }
}
```

- 顶层键仅 `mcpServers`；服务 key `feedstock_mcp`；服务条目仅 `url` 与 `headers`（`headers.Authorization`），**不输出 `type`**；PAT 明文按设计输出；`url` 端口优先级保持 config `listen_port` > `install.env CONNECTOR_PORT` > 9044。
- 支持 `--home`/`FEEDSTOCK_CONNECTOR_HOME` 选择实例；全局 CLI 把 `--client` 作为命令参数原样转发（不是全局参数、不被误判为未知参数）；实例控制入口 `connector.sh mcp config --client` / `connector.cmd mcp config --client` 可直接使用。
- 错误与边界（均为退出 2、stdout 为空、中文提示）：PAT 缺失/不可读/空/格式非法；未 setup（缺 `connector.json`）；未安装（缺 `install.env`）；`--client` 与 `--json` 同时使用（任意顺序、`--json` 在前/在后、全局 `--json` 形式）；未知参数/重复 `--client`。`--client` 与 `--json` 互斥在全局 CLI 层与实例控制入口层均校验。
- `listen_host` 非 loopback：stderr 输出中文提示，`--client` 的 stdout 仍只有纯 JSON（人读/`--json` 行为保持）。
- PAT 符号链接规则与现有 `--json` 一致（跟随到可读普通文件可用，悬空/目录拒绝）。
- Windows `connector.ps1` `Invoke-McpConfig` 与 `feedstock-connector-cli.ps1` 同步：`--client` 解析与输出、`--client`/`--json` 互斥、`Test-McpArgs` 接受 `--client`、帮助与转发；保持 UTF-8 BOM + CRLF。

#### 2. `mcp config --json`、人读与帮助

- `--json` 字段/顺序保持为 `transport,url,headers,ca_file,ca_fingerprint,data_dir,download_command,mcpServers,instructions`：`mcp_servers` → `mcpServers`，服务条目移除 `type`，不再输出 `mcp_servers`；说明其用于诊断/自动化，不保证整段可直接粘贴（`docs/mcp.md`、帮助与 spec 同步注明）。
- 人读输出：`mcpServers 示例（可直接粘贴到本机 MCP 客户端）` 改为无 `type` 的上述可粘贴格式；新增提示 `运行 feedstock-connector mcp config --client 可直接输出上述纯 JSON（stdout 无其他内容）`；保留 URL、Authorization、PAT 敏感标注、CA/指纹、数据目录、下载命令、说明。
- 帮助（`mcp --help`、`mcp config --help`、`help mcp`、Windows 控制入口/全局 CLI 帮助）明确 `--client` 输出可直接粘贴、与 `--json` 互斥、`--json` 字段 `mcpServers`；说明如客户端要求显式传输类型可按其文档补 `"type": "http"`、字段名不同按客户端文档映射。
- 未改 MCP 端点/工具/ingest/download 业务逻辑与错误语义。

#### 3. 测试与实栈更新

- `tests/connector/test-control-entry.sh`（838 passed）：`--json` 字段/`mcpServers`/无 `type`/无 `mcp_servers`、人读无 `type` 与 `--client` 提示；新增 `--client`：完整 JSON 解析、顶层仅 `mcpServers`、条目仅 `url`/`headers`、与 `--json` 的 `mcpServers` 深度一致、无 `type`/无 `mcp_servers`/无人读文本；`--home` 与 `FEEDSTOCK_CONNECTOR_HOME` 选第二实例（URL 端口）；PAT 缺失/空/无效/符号链接/未 setup、`--client`+`--json`（双向与全局 CLI）、未知/重复参数退出 2 且 stdout 空；非 loopback 时纯 JSON + stderr 提示；容器离线不调用 Docker；帮助与 Windows 静态契约（`--client`/`mcpServers`/无 `mcp_servers`/无 `type = 'http'`/`$serverEntry` 仅 `url`/`headers`/`$clientDoc`）。
- `tests/connector/test-global-cli.sh`（pass 792）：`mcp config --client` 转发（`--home` 前置/后置、`--client` 原样保留、不追加 `--json`）、全局前置 `--client` 按未知参数退出 2、`--client` 与 `--json` 互斥（两种顺序）/重复/未知参数退出 2 且不触达控制入口、无有效实例退出 2；帮助 `--client`/可直接粘贴/`mcpServers`/无 `mcp_servers`；Windows 静态 `--client`/互斥/`Test-McpArgs`/转发。
- `tests/connector/test-container-install.sh`（pass 514）：`--json` 字段 `mcpServers`/无 `type`/无 `mcp_servers`；`--client` 容器离线不调用 Docker、`--home` 选实例、纯 JSON 顶层仅 `mcpServers`/条目仅 `url`/`headers`、`--client --json` 退出 2 stdout 空、人读无 `type` 且提示 `--client`。
- `tests/connector/test-standalone-install.sh`（pass 362）：真实独立包安装后 `--json` 字段 `mcpServers`/无 `type`；`--client` 合法 JSON/顶层仅 `mcpServers`/条目仅 `url`/`headers`/PAT 正确/无 `type`/无 `mcp_servers`/无人读文本/`--home` 选实例/`--client --json` 退出 2 stdout 空；人读提示 `--client` 且无 `type`。
- `tests/connector/test-windows-files.sh`（114 passed）：`--client`/`--json` 的 `mcpServers`、无 `mcp_servers`、无 `type = 'http'`、`$serverEntry` 仅 `url`/`headers`、`$clientDoc` 顶层 `mcpServers`、帮助与互斥提示、`Test-McpArgs` 允许 `--client`、转发 `$cmdArgs`。
- `tests/deploy/mcp_checks.py`：`MCP_CONFIG_JSON_FIELDS` 改 `mcpServers`；`assert_mcp_config_data` 断言条目仅 `url`/`headers`（无 `type`）且无 `mcp_servers`；新增 `MCP_CLIENT_*` 常量与 `assert_mcp_client_config_data`；`McpProbe` 支持 `headers`/`from_client_config`（`headers` 原样发送，不重拼 PAT）。
- `tests/deploy/run_deploy_verification.py`：2.13 新增 `--client`（A/B/`--home`/环境变量）断言与互斥/未安装/未 setup 错误；**用 `--client` 输出解析出的 `url`/`headers` 直接构造 `McpProbe` 调用 `/mcp` 的 `initialize`/`tools/list`/`search`/`get_project`**；2.10 PAT 缺失新增 `--client` 退出 2/stdout 空；2.1 Windows 静态新增 `--client`/`mcpServers`/无 `mcp_servers`；人读新增 `--client` 提示与无 `type` 断言；报告记录 `client_fields`/`client_entry_fields`/`client_used_for_mcp`。
- `tests/deploy/run_offline_package_verification.py`：容器 `mcp config` 新增 `--client`（顶层/条目/与 `--json` 条目一致/互斥/PAT 缺失/未安装/未 setup），并以 `--client` 的 `url`/`headers` 直接调用 `/mcp` initialize/tools/list/search/get_project；人读新增 `--client` 提示与无 `type` 断言；报告记录 `client_*`。
- 文档/规划：`docs/mcp.md`（主流程 `--client`、示例无 `type`、`--client`/`--json` 分工与字段表 `mcpServers`、客户端 `type`/字段映射、PAT 敏感/CA 信任）、`docs/connector.md`、`docs/connector-container.md`、`docs/connector-setup.md`、`docs/windows-connector-acceptance.md`、`docs/deployment.md`、`tests/connector/README.md`、`tests/deploy/README.md`、`.scratch/connector-embedded-mcp/spec.md` §3.3/§5、`docs/acceptance-record.md`；另为保持当前状态一致，最小同步 `docs/adr/0013-connector-hosted-local-mcp.md` 第 6 条与 `spec/mcp/README.md` §3.3/§6（仅配置输出字段，不改 MCP 契约行为）。

#### 4. 门禁结果（验收基线 `ebacefc`，18:03–18:20 CST）

| 命令 | 退出码 / 耗时 | 脱敏摘要 |
| --- | --- | --- |
| `cd src/connector && npm test` | 0 / 8s | 247 tests / 247 pass（0 fail / 0 skipped） |
| `cd src/connector && npm run typecheck` | 0 / 1s | 通过 |
| `bash tests/connector/test-control-entry.sh` | 0 / 24s | 838 passed，0 failed |
| `bash tests/connector/test-global-cli.sh` | 0 / 7s | pass: 792，fail: 0 |
| `bash tests/connector/test-container-install.sh` | 0 / 6s | pass: 514，fail: 0 |
| `bash tests/connector/test-standalone-install.sh` | 0 / 15s | pass: 362，fail: 0 |
| `bash tests/connector/test-windows-files.sh` | 0 / <1s | 114 passed，0 failed |
| `bash tests/connector/test-skill-package.sh` | 0 / 1s | 全部断言通过 |
| `bash scripts/check-docs.sh` | 0 / 1s | OK（79 Markdown / 784 相对链接；README 87/120、AGENTS 100/180） |
| `bash scripts/package-skills.sh` | 0 / 1s | 9 文件、53,080 字节、sha256 `24a3ae2b…d57289f21` |
| `bash scripts/package-connector.sh` | 0 / 21s | `verify: PASS`（Linux full-smoke + Windows 结构/哈希/条目；原生 SKIPPED）；Linux `317469dc…`、Windows `36698a20…`（commit `ebacefc`） |
| `bash scripts/e2e-installers.sh`（默认） | 0 / 121s（验证 62.7s） | 27/27 用例；2.13 `--client` 直接驱动 `/mcp` 通过；扫描 140 目标 / 16 条已知秘密 / 5 类兜底模式 → 0 命中（`mcp config` 14 目标仅 PAT 例外，落盘脱敏）；无残留、9143/9644 空闲、开发/人工验收栈健康 |
| `bash scripts/e2e-offline-packages.sh --rebuild` | 0 / 174s | 离线包校验、中心安装、容器连接器安装/升级/卸载/重装、MCP（非 loopback `172.27.152.155 → 403`）、PAT 生命周期、`ingest`、MCP 三工具、`mcp config --client/--json`、`download` 全部通过；扫描 70 目标（`mcp config` 12 目标仅 PAT 例外）/ 15 条已知秘密 / 5 类兜底模式 → 0 命中；无残留、9153/9654 空闲 |
| `bash scripts/e2e.sh --with-gates` | 0 / 272s | 全绿：reset 2s、dev-up 15s、backend 60/60（49s）、connector-package+smoke 23s、web 79s、log-scan 0 命中、docs 0s、go-test 71s、contract-check 21s、embedding 3s、web-check 6s；最终重建连接器包 Linux `c72ec451…`、Windows `861bc95b…` |
| `bash scripts/package-center.sh` + `bash scripts/e2e-installers.sh --no-build` | 0 / 113s（验证 55.7s）；最终 HEAD 复跑 112s（验证 55.3s） | 复用最终连接器包 Linux `c72ec451…` / Windows `861bc95b…` 与中心发布包 `2c335b69…`；27/27 通过；扫描 140 目标 / 16 条已知秘密 / 5 类兜底模式 → 0 命中；无残留、栈健康 |
| `git -c core.whitespace=cr-at-eol diff --check` | 0 / — | 通过 |

#### 5. 包摘要（最终构建，commit `ebacefc`）

- 连接器 Linux 独立包：41 文件、44,121,727 字节、sha256 `c72ec45153170e5471ba177cb8c35b9aaa9f42dfee3b5c57c657ee36978bcef2`。
- 连接器 Windows 包：49 文件、33,414,988 字节、sha256 `861bc95bc55eb5cc643ccdaad28fe02d4bf14ac030d5b1101292cd59bf6be4b3`（结构/哈希/条目/模板静态检查；原生 SKIPPED）。
- 中心源码发布包：346 文件、6,012,524 字节、sha256 `2c335b69b8b19779c0b8b1f902d9cf47a896b6190973bf4b09d181d87ace837f`。
- 中心离线包：10 文件、390,973,489 字节、sha256 `8a76e691bbc6955669ab4f1ddfe0dfb0336a22eaed7d0853cb8d641b7fcb7eec`；`center_tar_sha256=713d44a9…`、`embedding_tar_sha256=df036260…`。
- 连接器容器离线包：11 文件、70,629,575 字节、sha256 `7c9233a3ab45f871ae4c31e5a7197e8ef1e5c0c29b24d54e6df3f90522ac43ea`；`image_tar_sha256=a2c9ef47…`；`contents=installer-control-cli-and-image`。
- SKILL：9 文件、53,080 字节、sha256 `24a3ae2b3fb7c272a73292de601a2ff6fcad20fa9b1468ce105ca48d57289f21`。
- 说明：连接器包哈希随构建时间戳变化；`e2e-installers` 默认使用同 commit 的 `317469dc…`/`36698a20…`，`e2e.sh` 重建最终包后经 `--no-build` 复验 27/27；离线包与中心离线包未受 `e2e.sh` 重建影响。

#### 6. 验收记录与未覆盖项

- `docs/acceptance-record.md` 已按最终 HEAD 刷新：验收基线 `ebacefc`、门禁表/包摘要/`mcp config --client` 与 `--json` 覆盖、最终 HEAD 复跑；未完成项（Windows 原生实机、系统信任 root、L5 等）保持如实，未把远端 MCP/文件系统/下载列为待办。
- 未覆盖/边界：
  - Windows 原生 `mcp config --client` 仅静态断言（BOM/CRLF/帮助/互斥/输出结构/无 `mcp_servers`/无 `type = 'http'`）；真实 PowerShell 5.1 执行、客户端粘贴与 `/mcp` 调用待人工验收。
  - 第三方 MCP 客户端兼容性未逐一验证：以用户提供的可用 `mcpServers` 示例为基准（`url` + `headers`，无 `type`）；不同客户端若要求显式 `type` 或不同字段名需按客户端文档映射（文档已注明）。
  - `--client` 不含 CA/诊断字段；CA 信任按客户端方式另行配置（`--json` 提供 `ca_file`/`ca_fingerprint`）。
  - 实栈未单独构造 `listen_host` 非 loopback 的 `mcp config --client`（由 `test-control-entry.sh` 与离线容器非 loopback `/mcp` 覆盖）；PAT 轮换后 `--client` 输出新 PAT 由同一读取路径保证（`--json`/控制入口已覆盖，未在实栈额外断言）。
  - 未改 `src/connector/README.md`（仍写 `mcp config [--json]`；`--json` 仍受支持，该文件属连接器包输入，避免无谓重建）；如后续需要可补一句 `--client`。
  - 用户截图中的 PAT 已暴露：本任务未在任何文件/日志/测试中使用该 PAT（测试均使用既有 fixture token）；如为真实或共享凭据，应按凭据轮换流程更新并重跑 `setup`/重新生成客户端配置。
  - 未 push/PR；未删除 worktree；未触碰人工验收环境。
