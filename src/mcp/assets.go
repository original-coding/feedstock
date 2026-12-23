// Package mcp 实现 feedstock 的独立 agent 侧 MCP 进程：stdio 与 Streamable HTTP
// 传输、四个工具的参数映射、中心 API 调用、直连连接器下载与安全落盘。
//
// 契约见 spec/mcp/README.md；工具清单以嵌入的 spec/mcp/tools.json 为唯一事实源。
package mcp

import (
	"embed"
	"encoding/json"
	"fmt"
)

// ServerName 是 MCP serverInfo 的固定标识；CLI/发布包文件名仍使用 BinaryName。
// Version 必须与 spec/mcp/server.json 的 server_info.version 及 --version 输出一致。
const (
	ServerName = "feedstock_mcp"
	BinaryName = "feedstock-mcp"
	Version    = "0.1.0"
)

// assetsFS 内嵌 tools.json 与 server.json 的可执行副本；二进制运行时不依赖仓库文件。
//
//go:embed assets/*.json
var assetsFS embed.FS

type serverInfo struct {
	Name    string `json:"name"`
	Title   string `json:"title"`
	Version string `json:"version"`
}

type initializeResult struct {
	ProtocolVersion string         `json:"protocolVersion"`
	Capabilities    map[string]any `json:"capabilities"`
	ServerInfo      serverInfo     `json:"serverInfo"`
	Instructions    string         `json:"instructions"`
}

type serverMetadata struct {
	SchemaVersion          string           `json:"schema_version"`
	ProtocolVersions       []string         `json:"protocol_versions"`
	DefaultProtocolVersion string           `json:"default_protocol_version"`
	InitializeResult       initializeResult `json:"initialize_result"`
	ToolsFile              string           `json:"tools_file"`
	ToolOrder              []string         `json:"tool_order"`
}

func loadServerMetadata() (*serverMetadata, error) {
	raw, err := assetsFS.ReadFile("assets/server.json")
	if err != nil {
		return nil, fmt.Errorf("read embedded server.json: %w", err)
	}
	var meta serverMetadata
	if err := json.Unmarshal(raw, &meta); err != nil {
		return nil, fmt.Errorf("parse embedded server.json: %w", err)
	}
	if meta.InitializeResult.ServerInfo.Name != ServerName || meta.InitializeResult.ServerInfo.Version != Version {
		return nil, fmt.Errorf("embedded server.json metadata does not match binary version")
	}
	return &meta, nil
}

func versionLine() string { return BinaryName + " " + Version }
