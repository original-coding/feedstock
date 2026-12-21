package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// 契约资产必须与 spec/mcp 的机器可读镜像逐值一致；二进制运行时不读取仓库文件。
func TestEmbeddedContractsMatchSpec(t *testing.T) {
	for _, name := range []string{"tools.json", "server.json"} {
		embedded, err := assetsFS.ReadFile("assets/" + name)
		if err != nil {
			t.Fatalf("read embedded %s: %v", name, err)
		}
		specBytes, err := os.ReadFile(filepath.Join("..", "..", "spec", "mcp", name))
		if err != nil {
			t.Fatalf("read spec %s: %v", name, err)
		}
		var want, got any
		if err := json.Unmarshal(specBytes, &want); err != nil {
			t.Fatalf("parse spec %s: %v", name, err)
		}
		if err := json.Unmarshal(embedded, &got); err != nil {
			t.Fatalf("parse embedded %s: %v", name, err)
		}
		if !reflect.DeepEqual(want, got) {
			t.Fatalf("embedded %s differs from spec/mcp/%s; regenerate the embedded copy", name, name)
		}
	}
}

func TestVersionMatchesServerMetadata(t *testing.T) {
	meta, err := loadServerMetadata()
	if err != nil {
		t.Fatalf("load server metadata: %v", err)
	}
	if meta.InitializeResult.ServerInfo.Version != Version {
		t.Fatalf("Version = %q, serverInfo.version = %q", Version, meta.InitializeResult.ServerInfo.Version)
	}
	if meta.InitializeResult.ServerInfo.Name != ServerName {
		t.Fatalf("ServerName = %q, serverInfo.name = %q", ServerName, meta.InitializeResult.ServerInfo.Name)
	}
	if got := versionLine(); got != "feedstock-mcp 0.1.0" {
		t.Fatalf("versionLine() = %q", got)
	}
}

func TestLocalErrorCodesMatchErrorsJSON(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "spec", "mcp", "errors.json"))
	if err != nil {
		t.Fatalf("read errors.json: %v", err)
	}
	var doc struct {
		LocalToolCodes map[string]string `json:"local_tool_codes"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse errors.json: %v", err)
	}
	ours := map[string]bool{}
	for _, code := range localToolCodes() {
		ours[code] = true
	}
	for code := range doc.LocalToolCodes {
		if !ours[code] {
			t.Errorf("spec/mcp/errors.json defines %q but implementation does not", code)
		}
	}
	for code := range ours {
		if _, ok := doc.LocalToolCodes[code]; !ok {
			t.Errorf("implementation defines %q which is absent from spec/mcp/errors.json", code)
		}
	}
}
