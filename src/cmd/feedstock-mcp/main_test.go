package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestBinaryStdioSmoke 构建真实 feedstock-mcp 二进制并验证 --version/--help 与
// stdio initialize → tools/list → ping（不依赖中心或连接器）。
func TestBinaryStdioSmoke(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not available in PATH")
	}
	bin := filepath.Join(t.TempDir(), "feedstock-mcp")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, out)
	}

	// --version
	versionOut, err := exec.Command(bin, "--version").Output()
	if err != nil {
		t.Fatalf("--version failed: %v", err)
	}
	if strings.TrimSpace(string(versionOut)) != "feedstock-mcp 0.1.0" {
		t.Fatalf("--version output = %q", versionOut)
	}

	// --help（无配置、无网络）
	helpCmd := exec.Command(bin, "--help")
	helpOut, err := helpCmd.Output()
	if err != nil {
		t.Fatalf("--help failed: %v", err)
	}
	for _, want := range []string{"--transport", "--center-url", "--download-dir", "--allowed-origin", "--version"} {
		if !strings.Contains(string(helpOut), want) {
			t.Errorf("--help missing %q", want)
		}
	}

	// stdio: initialize → tools/list → ping；stdout 只有协议行，stderr 不含 PAT。
	dir := filepath.Join(t.TempDir(), "downloads")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const pat = "binary-smoke-secret-pat-0123456789"
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"binary-smoke","version":"1.0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"ping"}`,
	}, "\n") + "\n"
	cmd := exec.Command(bin, "--center-url", "https://localhost:8443", "--download-dir", dir)
	cmd.Env = append(os.Environ(), "FEEDSTOCK_MCP_PAT="+pat)
	cmd.Stdin = strings.NewReader(input)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("stdio run failed: %v (stderr=%s)", err, stderr.String())
	}
	if strings.Contains(stdout.String(), pat) || strings.Contains(stderr.String(), pat) {
		t.Fatalf("PAT leaked to stdio output")
	}
	lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("stdout lines = %d, want 3 (raw=%q)", len(lines), stdout.String())
	}
	var initResp, listResp, pingResp map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &initResp); err != nil {
		t.Fatalf("initialize response: %v", err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &listResp); err != nil {
		t.Fatalf("tools/list response: %v", err)
	}
	if err := json.Unmarshal([]byte(lines[2]), &pingResp); err != nil {
		t.Fatalf("ping response: %v", err)
	}
	if initResp["result"].(map[string]any)["serverInfo"].(map[string]any)["version"] != "0.1.0" {
		t.Fatalf("initialize result = %v", initResp)
	}
	tools := listResp["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 4 {
		t.Fatalf("tools/list returned %d tools", len(tools))
	}
	names := make([]string, 0, 4)
	for _, tool := range tools {
		names = append(names, tool.(map[string]any)["name"].(string))
	}
	wantNames := []string{"feedstock_search_projects", "feedstock_get_project", "feedstock_request_access", "feedstock_download_file"}
	for i, want := range wantNames {
		if names[i] != want {
			t.Fatalf("tool order = %v, want %v", names, wantNames)
		}
	}
	if pingResp["result"] == nil {
		t.Fatalf("ping result missing: %v", pingResp)
	}
}
