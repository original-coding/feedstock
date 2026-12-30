package instance

import (
	"encoding/json"
	"fmt"
	"strings"
)

type mcpHeaders struct {
	Authorization string `json:"Authorization"`
}

type mcpServerEntry struct {
	URL     string     `json:"url"`
	Headers mcpHeaders `json:"headers"`
}

// mcpServers keeps the fixed feedstock_mcp key and field order (url, headers).
type mcpServers struct {
	FeedstockMCP mcpServerEntry `json:"feedstock_mcp"`
}

type mcpClientConfig struct {
	MCPServers mcpServers `json:"mcpServers"`
}

// MCPConfigJSON is the full `mcp config --json` diagnostic payload.
type MCPConfigJSON struct {
	Transport       string     `json:"transport"`
	URL             string     `json:"url"`
	Headers         mcpHeaders `json:"headers"`
	CAFile          *string    `json:"ca_file"`
	CAFingerprint   *string    `json:"ca_fingerprint"`
	DataDir         string     `json:"data_dir"`
	DownloadCommand string     `json:"download_command"`
	MCPServers      mcpServers `json:"mcpServers"`
	Instructions    string     `json:"instructions"`
}

// RunMCPConfig renders the offline local MCP configuration. mode is "client",
// "json", or "human". Errors return exit code 2 with empty stdout.
func RunMCPConfig(inst *Instance, mode string) (string, *CLIError) {
	raw, rawErr := readRawConfig(inst)
	if rawErr != nil {
		return "", rawErr
	}
	if cfgErr := validateOfflineConfig(inst); cfgErr != nil {
		return "", cfgErr
	}
	pat, patErr := readPATFile(inst.PATFile)
	if patErr != nil {
		return "", patErr
	}
	mcpPort, portErr := resolveMCPPort(inst, raw)
	if portErr != nil {
		return "", portErr
	}
	url := fmt.Sprintf("http://127.0.0.1:%d/mcp", mcpPort)
	auth := "Bearer " + pat
	caFile, caFP := caFileForInstance(inst, raw)
	instructions := instructionsBase
	if inst.Kind == KindContainer {
		instructions = instructionsContainer
	}

	servers := mcpServers{FeedstockMCP: mcpServerEntry{URL: url, Headers: mcpHeaders{Authorization: auth}}}

	if mode == "client" {
		payload := mcpClientConfig{MCPServers: servers}
		out, err := marshalIndented(payload)
		if err != nil {
			return "", runtimeErr("无法生成 MCP 客户端配置", "请重新运行：feedstock-connector mcp config --client")
		}
		return out, nil
	}

	config := MCPConfigJSON{
		Transport:       "streamable-http",
		URL:             url,
		Headers:         mcpHeaders{Authorization: auth},
		DataDir:         inst.DataDir,
		DownloadCommand: downloadCommand,
		MCPServers:      servers,
		Instructions:    instructions,
	}
	if caFile != "" {
		value := caFile
		config.CAFile = &value
	}
	if caFP != "" {
		value := caFP
		config.CAFingerprint = &value
	}

	if mode == "json" {
		out, err := marshalIndented(config)
		if err != nil {
			return "", runtimeErr("无法生成 MCP 配置 JSON", "请重新运行：feedstock-connector mcp config --json")
		}
		return out, nil
	}

	var b strings.Builder
	b.WriteString("feedstock 本地 MCP 配置（仅同主机本地使用）\n")
	fmt.Fprintf(&b, "  MCP 地址:      %s\n", url)
	fmt.Fprintf(&b, "  MCP 端口:      %d（仅 127.0.0.1；Host 白名单 127.0.0.1/localhost/[::1]:%d）\n", mcpPort, mcpPort)
	b.WriteString("  传输方式:      streamable-http（明文 HTTP 回环，无需 CA）\n")
	fmt.Fprintf(&b, "  Authorization: %s\n", auth)
	b.WriteString("  PAT（敏感）:   上述 Authorization 含数据源账户 PAT 明文；请勿写入日志或提交仓库。\n")
	if caFile != "" {
		fmt.Fprintf(&b, "  CA 文件:       %s\n", caFile)
	} else {
		b.WriteString("  CA 文件:       系统信任（未配置文件型 CA，或 CA 文件不存在）\n")
	}
	if caFP != "" {
		fmt.Fprintf(&b, "  CA 指纹:       %s\n", caFP)
	} else {
		b.WriteString("  CA 指纹:       （无法计算）\n")
	}
	fmt.Fprintf(&b, "  数据目录:      %s\n", inst.DataDir)
	if inst.Kind == KindContainer {
		b.WriteString("                 （容器内挂载为 /data）\n")
	}
	fmt.Fprintf(&b, "  下载命令:      %s\n", downloadCommand)
	b.WriteString("  mcpServers 示例（可直接粘贴到本机 MCP 客户端）:\n")
	b.WriteString("    {\n")
	b.WriteString("      \"mcpServers\": {\n")
	b.WriteString("        \"feedstock_mcp\": {\n")
	fmt.Fprintf(&b, "          \"url\": %q,\n", url)
	fmt.Fprintf(&b, "          \"headers\": { \"Authorization\": %q }\n", auth)
	b.WriteString("        }\n")
	b.WriteString("      }\n")
	b.WriteString("    }\n")
	fmt.Fprintf(&b, "  说明:          %s\n", instructions)
	b.WriteString("  提示: 运行 feedstock-connector mcp config --client 可直接输出上述纯 JSON（stdout 无其他内容）。\n")
	b.WriteString("  提示: MCP 走明文 HTTP 回环，无需 CA；如需浏览器/HTTPS 客户端信任部署 CA，可运行 feedstock-connector ca trust。\n")
	b.WriteString("  提示: 输出含敏感 PAT，请勿写入日志或提交仓库；PAT 过期/撤销需重新运行 feedstock-connector setup。\n")
	return b.String(), nil
}

func marshalIndented(value any) (string, error) {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return "", err
	}
	return string(raw) + "\n", nil
}
