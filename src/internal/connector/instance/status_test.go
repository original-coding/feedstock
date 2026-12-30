package instance

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStatusJSONOnlineStates(t *testing.T) {
	home := t.TempDir()
	var calls int32
	var lastAuth, lastQuery, lastMethod, lastPath string
	mode := "true"
	handler := func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		lastAuth = r.Header.Get("Authorization")
		lastQuery = r.URL.Query().Get("connector_id")
		lastMethod = r.Method
		lastPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		switch mode {
		case "true":
			_, _ = w.Write([]byte(`{"connector_id":"11111111-1111-4111-8111-111111111111","online":true}`))
		case "false":
			_, _ = w.Write([]byte(`{"connector_id":"11111111-1111-4111-8111-111111111111","online":false}`))
		case "401":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"code":"auth.token_invalid"}`))
		case "403":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"code":"access.denied"}`))
		case "404":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"resource.not_found"}`))
		case "500":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"code":"internal.error"}`))
		case "bad-json":
			_, _ = w.Write([]byte(`not json`))
		case "bad-online":
			_, _ = w.Write([]byte(`{"online":"yes"}`))
		case "empty":
			_, _ = w.Write([]byte(`{}`))
		}
	}
	server, caPEM := startTestCenter(t, handler)
	fixture := newInstall(t, installSpec{
		caCertPEM: caPEM,
		configMutate: func(m map[string]any) {
			m["center_url"] = server.URL
		},
	})
	opts := Options{Env: baseTestEnv(t, home), OnlineTimeout: 2 * time.Second}

	check := func(name, want string) runResult {
		t.Helper()
		atomic.StoreInt32(&calls, 0)
		res := runCLIWith(t, opts, "--home", fixture.Dir, "status", "--json")
		if res.Code != 0 {
			t.Fatalf("%s: exit=%d stderr=%s", name, res.Code, res.Err)
		}
		if res.Err != "" {
			t.Errorf("%s: stderr not empty: %s", name, res.Err)
		}
		for _, secret := range []string{"fspat_test_pat_0123456789", "fsc_test_credential_0123456789"} {
			if strings.Contains(res.Out, secret) || strings.Contains(res.Err, secret) {
				t.Errorf("%s: leaked secret", name)
			}
		}
		var raw map[string]any
		if err := json.Unmarshal([]byte(res.Out), &raw); err != nil {
			t.Fatalf("%s: invalid JSON: %v\n%s", name, err, res.Out)
		}
		keys := jsonKeysInOrder(t, res.Out)
		wantKeys := []string{"install_kind", "install_dir", "config_path", "pat_file", "center_url", "process_state", "online", "control_entry"}
		if strings.Join(keys, ",") != strings.Join(wantKeys, ",") {
			t.Errorf("%s: keys=%v want=%v", name, keys, wantKeys)
		}
		gotOnline := "unknown"
		switch v := raw["online"].(type) {
		case bool:
			if v {
				gotOnline = "true"
			} else {
				gotOnline = "false"
			}
		case string:
			gotOnline = v
		default:
			t.Errorf("%s: unexpected online type %T", name, raw["online"])
		}
		if gotOnline != want {
			t.Errorf("%s: online=%s want=%s\n%s", name, gotOnline, want, res.Out)
		}
		if raw["process_state"] != "stopped" {
			t.Errorf("%s: process_state=%v want stopped", name, raw["process_state"])
		}
		if raw["install_kind"] != "standalone" || raw["install_dir"] != fixture.Dir ||
			raw["config_path"] != fixture.ConfigPath || raw["pat_file"] != fixture.PATFile ||
			raw["control_entry"] != fixture.Control || raw["center_url"] != server.URL {
			t.Errorf("%s: field values wrong: %v", name, raw)
		}
		return res
	}

	check("online true", "true")
	if lastMethod != http.MethodPost || lastPath != "/api/v1/connectors/detail" || lastAuth != "Bearer fspat_test_pat_0123456789" || lastQuery != "11111111-1111-4111-8111-111111111111" {
		t.Errorf("center request wrong: method=%s path=%s auth=%q query=%q", lastMethod, lastPath, lastAuth, lastQuery)
	}
	mode = "false"
	check("online false", "false")
	for _, m := range []string{"401", "403", "404", "500", "bad-json", "bad-online", "empty"} {
		mode = m
		check("online "+m, "unknown")
	}

	// PAT missing: still valid JSON, exit 0, online unknown, human output points at setup.
	patBackup, _ := os.ReadFile(fixture.PATFile)
	os.Remove(fixture.PATFile)
	mode = "true"
	atomic.StoreInt32(&calls, 0)
	res := runCLIWith(t, opts, "--home", fixture.Dir, "status", "--json")
	if res.Code != 0 || !strings.Contains(res.Out, `"online": "unknown"`) {
		t.Errorf("missing PAT status: code=%d out=%s", res.Code, res.Out)
	}
	if atomic.LoadInt32(&calls) != 0 {
		t.Errorf("missing PAT should not call center")
	}
	human := runCLIWith(t, opts, "--home", fixture.Dir, "status")
	if human.Code != 0 || !strings.Contains(human.Out, "未找到可用的 PAT 文件") || !strings.Contains(human.Out, "feedstock-connector setup") {
		t.Errorf("missing PAT human output: code=%d\n%s", human.Code, human.Out)
	}
	writeTestFile(t, fixture.PATFile, string(patBackup), 0o600)

	// CA unreadable: online unknown, human explains CA.
	caBackup, _ := os.ReadFile(fixture.CAFile)
	os.Remove(fixture.CAFile)
	atomic.StoreInt32(&calls, 0)
	res = runCLIWith(t, opts, "--home", fixture.Dir, "status", "--json")
	if res.Code != 0 || !strings.Contains(res.Out, `"online": "unknown"`) || atomic.LoadInt32(&calls) != 0 {
		t.Errorf("unreadable CA status: code=%d out=%s calls=%d", res.Code, res.Out, calls)
	}
	human = runCLIWith(t, opts, "--home", fixture.Dir, "status")
	if !strings.Contains(human.Out, "CA 证书") {
		t.Errorf("unreadable CA human output: %s", human.Out)
	}
	writeTestFile(t, fixture.CAFile, string(caBackup), 0o600)

	// Center unreachable: online unknown, exit 0, human mentions center.
	writeCAFile(t, fixture.CAFile, caPEM)
	cfg := defaultConfigMap(19777)
	cfg["center_url"] = "https://127.0.0.1:1"
	rawCfg, _ := json.MarshalIndent(cfg, "", "  ")
	writeTestFile(t, fixture.ConfigPath, string(rawCfg), 0o600)
	res = runCLIWith(t, opts, "--home", fixture.Dir, "status", "--json")
	if res.Code != 0 || !strings.Contains(res.Out, `"online": "unknown"`) {
		t.Errorf("unreachable center: code=%d out=%s err=%s", res.Code, res.Out, res.Err)
	}
	human = runCLIWith(t, opts, "--home", fixture.Dir, "status")
	if !strings.Contains(human.Out, "无法连接中心") || !strings.Contains(human.Out, "feedstock-connector logs --lines 100") {
		t.Errorf("unreachable center human output: %s", human.Out)
	}
}

func TestStatusProcessOwnership(t *testing.T) {
	home := t.TempDir()
	fixture := newInstall(t, installSpec{})
	opts := Options{Env: baseTestEnv(t, home)}

	// Foreign process listed in the pid file: reported stopped, stop must not kill it.
	foreign := writeFakeSleep(t, t.TempDir())
	foreignPID := spawnScript(t, foreign)
	writePidFile(fixture.PidFile, foreignPID)
	res := runCLIWith(t, opts, "--home", fixture.Dir, "status", "--json")
	if res.Code != 0 || !strings.Contains(res.Out, `"process_state": "stopped"`) {
		t.Errorf("foreign pid should be stopped: code=%d out=%s", res.Code, res.Out)
	}
	stop := runCLIWith(t, opts, "--home", fixture.Dir, "stop")
	if stop.Code != 0 || !strings.Contains(stop.Out, "未终止该进程") {
		t.Errorf("stop foreign pid: code=%d out=%s err=%s", stop.Code, stop.Out, stop.Err)
	}
	if alive, _ := probeProcess(foreignPID); !alive {
		t.Errorf("stop killed a foreign process")
	}
	if _, err := os.Lstat(fixture.PidFile); err == nil {
		t.Errorf("stale foreign pid file was not cleaned")
	}

	// Owned process: reported running; stop terminates it and preserves data.
	connector := writeFakeConnector(t, t.TempDir())
	pid := spawnScript(t, connector, "serve", "--config", fixture.ConfigPath)
	writePidFile(fixture.PidFile, pid)
	res = runCLIWith(t, opts, "--home", fixture.Dir, "status", "--json")
	if res.Code != 0 || !strings.Contains(res.Out, `"process_state": "running"`) {
		t.Errorf("owned pid should be running: code=%d out=%s", res.Code, res.Out)
	}
	stop = runCLIWith(t, opts, "--home", fixture.Dir, "stop")
	if stop.Code != 0 || !strings.Contains(stop.Out, "连接器已停止") {
		t.Errorf("stop owned pid: code=%d out=%s err=%s", stop.Code, stop.Out, stop.Err)
	}
	if alive, _ := probeProcess(pid); alive {
		t.Errorf("stop did not terminate owned process")
	}
	if _, err := os.Lstat(fixture.PidFile); err == nil {
		t.Errorf("pid file not removed after stop")
	}
	if _, err := os.Stat(filepath.Join(fixture.DataDir, "secrets", "pat.txt")); err != nil {
		t.Errorf("stop removed data: %v", err)
	}

	// Stale (dead) pid file: reported stopped, stop cleans it and succeeds.
	dead := spawnScript(t, connector, "serve", "--config", fixture.ConfigPath)
	_ = terminateProcess(dead, true)
	time.Sleep(150 * time.Millisecond)
	writePidFile(fixture.PidFile, dead)
	res = runCLIWith(t, opts, "--home", fixture.Dir, "status", "--json")
	if res.Code != 0 || !strings.Contains(res.Out, `"process_state": "stopped"`) {
		t.Errorf("dead pid should be stopped: code=%d out=%s", res.Code, res.Out)
	}
	stop = runCLIWith(t, opts, "--home", fixture.Dir, "stop")
	if stop.Code != 0 || !strings.Contains(stop.Out, "未运行") {
		t.Errorf("stop stale pid: code=%d out=%s", stop.Code, stop.Out)
	}
}

func TestInfoJSONAndConfigErrors(t *testing.T) {
	home := t.TempDir()
	var calls int32
	server, caPEM := startTestCenter(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_, _ = w.Write([]byte(`{"online":true}`))
	})
	fixture := newInstall(t, installSpec{
		caCertPEM:  caPEM,
		listenPort: 19888,
		configMutate: func(m map[string]any) {
			m["center_url"] = server.URL
			m["software_version"] = "0.2.0-cfg"
		},
	})
	opts := Options{Env: baseTestEnv(t, home)}
	res := runCLIWith(t, opts, "--home", fixture.Dir, "info", "--json")
	if res.Code != 0 || res.Err != "" {
		t.Fatalf("info --json: code=%d err=%s", res.Code, res.Err)
	}
	keys := jsonKeysInOrder(t, res.Out)
	want := []string{"install_format", "install_kind", "install_dir", "config_path", "pat_file", "center_url", "control_entry", "source_version", "mcp_url"}
	if strings.Join(keys, ",") != strings.Join(want, ",") {
		t.Errorf("info keys = %v, want %v", keys, want)
	}
	var payload map[string]any
	_ = json.Unmarshal([]byte(res.Out), &payload)
	if payload["install_format"] != float64(1) || payload["install_kind"] != "standalone" ||
		payload["install_dir"] != fixture.Dir || payload["config_path"] != fixture.ConfigPath ||
		payload["pat_file"] != fixture.PATFile || payload["center_url"] != server.URL ||
		payload["control_entry"] != fixture.Control || payload["source_version"] != "1.2.3" ||
		payload["mcp_url"] != "http://127.0.0.1:19889/mcp" {
		t.Errorf("info payload = %v", payload)
	}
	if atomic.LoadInt32(&calls) != 0 {
		t.Errorf("info must not query the center")
	}
	for _, secret := range []string{"fspat_test_pat_0123456789", "fsc_test_credential_0123456789"} {
		if strings.Contains(res.Out, secret) || strings.Contains(res.Err, secret) {
			t.Errorf("info leaked secret")
		}
	}

	human := runCLIWith(t, opts, "--home", fixture.Dir, "info")
	if human.Code != 0 || !strings.Contains(human.Out, "feedstock 连接器安装信息") || !strings.Contains(human.Out, "MCP 地址") || !strings.Contains(human.Out, "http://127.0.0.1:19889/mcp") {
		t.Errorf("human info wrong: code=%d\n%s", human.Code, human.Out)
	}

	// source_version fallback: install.env SOURCE_VERSION -> config software_version -> unknown.
	envRaw, _ := os.ReadFile(fixture.EnvPath)
	writeTestFile(t, fixture.EnvPath, strings.ReplaceAll(string(envRaw), "SOURCE_VERSION=1.2.3\n", ""), 0o644)
	res = runCLIWith(t, opts, "--home", fixture.Dir, "info", "--json")
	_ = json.Unmarshal([]byte(res.Out), &payload)
	if payload["source_version"] != "0.2.0-cfg" {
		t.Errorf("source_version fallback to config = %v", payload["source_version"])
	}
	cfgRaw, _ := os.ReadFile(fixture.ConfigPath)
	writeTestFile(t, fixture.ConfigPath, strings.ReplaceAll(string(cfgRaw), `"software_version": "0.2.0-cfg",`, ""), 0o600)
	payload = nil
	res = runCLIWith(t, opts, "--home", fixture.Dir, "info", "--json")
	if res.Code != 0 {
		t.Fatalf("info without software_version: code=%d err=%q", res.Code, res.Err)
	}
	_ = json.Unmarshal([]byte(res.Out), &payload)
	if payload["source_version"] != "unknown" {
		t.Errorf("source_version fallback to unknown = %v", payload["source_version"])
	}
	writeTestFile(t, fixture.EnvPath, string(envRaw), 0o644)
	writeTestFile(t, fixture.ConfigPath, string(cfgRaw), 0o600)

	// MCP port underivable: info succeeds with mcp_url null.
	cfg := defaultConfigMap(19888)
	cfg["listen_port"] = 65535
	cfg["public_fetch_origin"] = "https://127.0.0.1:65535"
	cfg["local_api_url"] = "https://127.0.0.1:65535"
	rawCfg, _ := json.MarshalIndent(cfg, "", "  ")
	writeTestFile(t, fixture.ConfigPath, string(rawCfg), 0o600)
	res = runCLIWith(t, opts, "--home", fixture.Dir, "info", "--json")
	if res.Code != 0 || !strings.Contains(res.Out, `"mcp_url": null`) {
		t.Errorf("underivable mcp_url: code=%d out=%s err=%s", res.Code, res.Out, res.Err)
	}
	writeTestFile(t, fixture.ConfigPath, string(cfgRaw), 0o600)

	// Missing/malformed config -> exit 2, no stdout.
	os.Remove(fixture.ConfigPath)
	for _, cmd := range []string{"info", "status"} {
		res = runCLIWith(t, opts, "--home", fixture.Dir, cmd, "--json")
		if res.Code != 2 || res.Out != "" || !strings.Contains(res.Err, "setup") {
			t.Errorf("%s missing config: code=%d out=%q err=%q", cmd, res.Code, res.Out, res.Err)
		}
	}
	writeTestFile(t, fixture.ConfigPath, "{not json", 0o600)
	for _, cmd := range []string{"info", "status"} {
		res = runCLIWith(t, opts, "--home", fixture.Dir, cmd, "--json")
		if res.Code != 2 || res.Out != "" || !strings.Contains(res.Err, "配置") {
			t.Errorf("%s malformed config: code=%d out=%q err=%q", cmd, res.Code, res.Out, res.Err)
		}
	}
}

func TestContainerStatusFallbackAndInfoOffline(t *testing.T) {
	home := t.TempDir()
	fixture := newInstall(t, installSpec{kind: KindContainer, listenPort: 19888})
	dockerDir := t.TempDir()
	_, state := writeFakeDocker(t, dockerDir)
	logPath := filepath.Join(dockerDir, "docker.log")
	env := baseTestEnv(t, home,
		"PATH="+dockerDir+":"+os.Getenv("PATH"),
		"FAKE_DOCKER_STATE="+state,
		"FAKE_DOCKER_LOG="+logPath,
	)
	opts := Options{Env: env}

	// info never invokes Docker, even offline.
	res := runCLIWith(t, opts, "--home", fixture.Dir, "info", "--json")
	if res.Code != 0 {
		t.Fatalf("container info: code=%d err=%s", res.Code, res.Err)
	}
	if _, err := os.Stat(logPath); err == nil {
		raw, _ := os.ReadFile(logPath)
		if strings.TrimSpace(string(raw)) != "" {
			t.Errorf("container info invoked docker: %s", raw)
		}
	}
	var info map[string]any
	_ = json.Unmarshal([]byte(res.Out), &info)
	if info["mcp_url"] != "http://127.0.0.1:19889/mcp" {
		t.Errorf("container info mcp_url = %v", info["mcp_url"])
	}

	// Docker daemon unavailable: status still emits fixed fields, online unknown, exit 0.
	os.Remove(filepath.Join(state, "daemon.ok"))
	res = runCLIWith(t, opts, "--home", fixture.Dir, "status", "--json")
	if res.Code != 0 || res.Err != "" {
		t.Fatalf("container fallback status: code=%d err=%s", res.Code, res.Err)
	}
	keys := jsonKeysInOrder(t, res.Out)
	wantKeys := "install_kind,install_dir,config_path,pat_file,center_url,process_state,online,control_entry"
	if strings.Join(keys, ",") != wantKeys {
		t.Errorf("fallback keys = %v", keys)
	}
	if !strings.Contains(res.Out, `"process_state": "unknown"`) || !strings.Contains(res.Out, `"online": "unknown"`) {
		t.Errorf("fallback values wrong: %s", res.Out)
	}
	human := runCLIWith(t, opts, "--home", fixture.Dir, "status")
	if human.Code != 0 || !strings.Contains(human.Out, "Docker") || !strings.Contains(human.Out, "feedstock-connector logs --lines 100") {
		t.Errorf("fallback human status: code=%d\n%s", human.Code, human.Out)
	}

	// Restore daemon; container running -> process_state running, online queried (unreachable -> unknown).
	writeTestFile(t, filepath.Join(state, "daemon.ok"), "1\n", 0o644)
	writeTestFile(t, filepath.Join(state, "container.state"), "running\n", 0o644)
	res = runCLIWith(t, opts, "--home", fixture.Dir, "status", "--json")
	if res.Code != 0 || !strings.Contains(res.Out, `"process_state": "running"`) || !strings.Contains(res.Out, `"online": "unknown"`) {
		t.Errorf("container running status: code=%d\n%s", res.Code, res.Out)
	}
	logRaw, _ := os.ReadFile(logPath)
	if !strings.Contains(string(logRaw), "compose -p test-project") || !strings.Contains(string(logRaw), "ps -q connector") {
		t.Errorf("container status did not query compose: %s", logRaw)
	}
	// Container stopped.
	writeTestFile(t, filepath.Join(state, "container.state"), "exited\n", 0o644)
	res = runCLIWith(t, opts, "--home", fixture.Dir, "status", "--json")
	if res.Code != 0 || !strings.Contains(res.Out, `"process_state": "stopped"`) {
		t.Errorf("container stopped status: code=%d\n%s", res.Code, res.Out)
	}
}

func TestContainerStatusOnlineUsesHostMappedCA(t *testing.T) {
	home := t.TempDir()
	// Start a real test center and configure the container /data CA path.
	var calls int32
	server, serverCA := startTestCenter(t, func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		_, _ = w.Write([]byte(`{"online":true}`))
	})
	fixture := newInstall(t, installSpec{
		kind:      KindContainer,
		caCertPEM: serverCA,
		configMutate: func(m map[string]any) {
			m["center_url"] = server.URL
			m["ca_cert_file"] = "/data/secrets/ca.crt"
		},
	})
	dockerDir := t.TempDir()
	_, state := writeFakeDocker(t, dockerDir)
	writeTestFile(t, filepath.Join(state, "container.state"), "running\n", 0o644)
	env := baseTestEnv(t, home,
		"PATH="+dockerDir+":"+os.Getenv("PATH"),
		"FAKE_DOCKER_STATE="+state,
		"FAKE_DOCKER_LOG="+filepath.Join(dockerDir, "docker.log"),
	)
	res := runCLIWith(t, Options{Env: env, OnlineTimeout: 2 * time.Second}, "--home", fixture.Dir, "status", "--json")
	if res.Code != 0 || !strings.Contains(res.Out, `"online": true`) {
		t.Errorf("container online true: code=%d out=%s err=%s", res.Code, res.Out, res.Err)
	}
	if atomic.LoadInt32(&calls) != 1 {
		t.Errorf("expected one center query, got %d", calls)
	}
}

func TestInfoAndMCPConfigRejectInvalidNonPortConfig(t *testing.T) {
	home := t.TempDir()
	fixture := newInstall(t, installSpec{})
	opts := Options{Env: baseTestEnv(t, home)}

	// Unknown field: invalid config.
	cfg := defaultConfigMap(19443)
	cfg["unknown_field"] = true
	rawCfg, _ := json.MarshalIndent(cfg, "", "  ")
	writeTestFile(t, fixture.ConfigPath, string(rawCfg), 0o600)
	for _, cmd := range [][]string{{"info", "--json"}, {"mcp", "config", "--json"}} {
		args := append([]string{"--home", fixture.Dir}, cmd...)
		res := runCLIWith(t, opts, args...)
		if res.Code != 2 || res.Out != "" || !strings.Contains(res.Err, "配置") {
			t.Errorf("invalid config %v: code=%d out=%q err=%q", cmd, res.Code, res.Out, res.Err)
		}
	}
	// Missing required field (credential): invalid config.
	delete(cfg, "unknown_field")
	delete(cfg, "credential")
	rawCfg, _ = json.MarshalIndent(cfg, "", "  ")
	writeTestFile(t, fixture.ConfigPath, string(rawCfg), 0o600)
	for _, cmd := range [][]string{{"info", "--json"}, {"mcp", "config", "--json"}} {
		args := append([]string{"--home", fixture.Dir}, cmd...)
		res := runCLIWith(t, opts, args...)
		if res.Code != 2 || res.Out != "" {
			t.Errorf("missing credential %v: code=%d out=%q err=%q", cmd, res.Code, res.Out, res.Err)
		}
	}
}
