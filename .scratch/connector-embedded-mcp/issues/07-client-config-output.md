Status: ready-for-agent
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
