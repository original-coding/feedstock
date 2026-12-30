package instance

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"github.com/original-coding/feedstock/src/internal/connector/config"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// StatusJSON is the fixed 8-field `status --json` contract.
type StatusJSON struct {
	InstallKind  string `json:"install_kind"`
	InstallDir   string `json:"install_dir"`
	ConfigPath   string `json:"config_path"`
	PATFile      string `json:"pat_file"`
	CenterURL    string `json:"center_url"`
	ProcessState string `json:"process_state"`
	Online       any    `json:"online"` // true | false | "unknown"
	ControlEntry string `json:"control_entry"`
}

// InfoJSON is the fixed 9-field `info --json` contract.
type InfoJSON struct {
	InstallFormat int     `json:"install_format"`
	InstallKind   string  `json:"install_kind"`
	InstallDir    string  `json:"install_dir"`
	ConfigPath    string  `json:"config_path"`
	PATFile       string  `json:"pat_file"`
	CenterURL     string  `json:"center_url"`
	ControlEntry  string  `json:"control_entry"`
	SourceVersion string  `json:"source_version"`
	MCPURL        *string `json:"mcp_url"`
}

// StatusResult pairs the JSON payload with the reason for an unknown online
// state, used to tailor human-readable next steps.
type StatusResult struct {
	Status       StatusJSON
	Reason       string
	DockerNotice bool
}

const (
	reasonOK            = "ok"
	reasonPATMissing    = "pat_missing"
	reasonPATInvalid    = "pat_invalid"
	reasonCAUnreadable  = "ca_unreadable"
	reasonTokenRejected = "token_rejected"
	reasonNotFound      = "not_found"
	reasonCenterError   = "center_error"
	reasonUnreachable   = "unreachable"
	reasonProtocol      = "protocol"
	reasonDockerUnavail = "docker_unavailable"
	processRunning      = "running"
	processStopped      = "stopped"
	processUnknown      = "unknown"
)

// CollectStatus reads the installation, local process state and center online
// state. Configuration or install-state failures return exit-code-2 errors;
// online query failures never fail the command.
func CollectStatus(ctx context.Context, inst *Instance, opts Options) (*StatusResult, *CLIError) {
	cfg, cfgErr := loadStrictConfig(inst)
	if cfgErr != nil {
		return nil, cfgErr
	}
	c := newRunContext(ctx, opts, false)
	state, dockerNotice := c.detectProcessState(inst)
	result := &StatusResult{
		Status: StatusJSON{
			InstallKind:  inst.Kind,
			InstallDir:   inst.Dir,
			ConfigPath:   inst.ConfigPath,
			PATFile:      inst.PATFile,
			CenterURL:    cfg.CenterURL,
			ProcessState: state,
			Online:       "unknown",
			ControlEntry: inst.ControlEntry,
		},
		Reason:       reasonPATMissing,
		DockerNotice: dockerNotice,
	}

	if inst.Kind == KindContainer && !containerStatusQueryAvailable(inst, opts) {
		result.Reason = reasonDockerUnavail
		return result, nil
	}

	patResult := readStatusPAT(inst.PATFile)
	if patResult.pat == "" {
		result.Reason = patResult.reason
		return result, nil
	}

	caPath := cfg.CACertFile
	if inst.Kind == KindContainer {
		mapped, mapErr := mapConfigPath(inst, caPath)
		if mapErr != nil {
			result.Reason = reasonCAUnreadable
			return result, nil
		}
		caPath = mapped
	}
	var caPEM []byte
	if caPath != "" {
		raw, readErr := readFileBounded(caPath, 4*1024*1024)
		if readErr != nil {
			result.Reason = reasonCAUnreadable
			return result, nil
		}
		caPEM = raw
	}
	online, reason := queryCenterOnline(ctx, cfg.CenterURL, cfg.ConnectorID, patResult.pat, caPEM, opts.OnlineTimeout)
	result.Status.Online = online
	result.Reason = reason
	return result, nil
}

type statusPAT struct {
	pat    string
	reason string
}

// readStatusPAT is a lenient PAT read for status: any problem becomes
// online:"unknown" rather than a command failure.
func readStatusPAT(path string) statusPAT {
	info, err := statFile(path)
	if err != nil {
		return statusPAT{reason: reasonPATMissing}
	}
	if !info.Mode().IsRegular() || info.Size() > 64*1024 {
		return statusPAT{reason: reasonPATInvalid}
	}
	raw, err := readFileBounded(path, 64*1024)
	if err != nil {
		return statusPAT{reason: reasonPATMissing}
	}
	if !utf8.Valid(raw) {
		return statusPAT{reason: reasonPATInvalid}
	}
	pat := strings.TrimSpace(string(raw))
	if pat == "" {
		return statusPAT{reason: reasonPATMissing}
	}
	for _, r := range pat {
		if r <= 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return statusPAT{reason: reasonPATInvalid}
		}
	}
	return statusPAT{pat: pat}
}

// CollectInfo reads installation metadata and the local MCP URL without
// contacting the center or Docker.
func CollectInfo(inst *Instance) (*InfoJSON, *CLIError) {
	raw, rawErr := readRawConfig(inst)
	if rawErr != nil {
		return nil, rawErr
	}
	strictCfg, strictErr := config.Load(inst.ConfigPath)
	if strictErr != nil && !portOnlyConfigError(strictErr) {
		return nil, configErr("连接器配置无效："+strictErr.Error(), "请重新运行：feedstock-connector setup")
	}
	info := &InfoJSON{
		InstallFormat: 1,
		InstallKind:   inst.Kind,
		InstallDir:    inst.Dir,
		ConfigPath:    inst.ConfigPath,
		PATFile:       inst.PATFile,
		CenterURL:     raw.sanitizedCenterURL(),
		ControlEntry:  inst.ControlEntry,
		SourceVersion: inst.SourceVersion,
	}
	if strictErr == nil && strictCfg != nil {
		info.CenterURL = strictCfg.CenterURL
	}
	if info.SourceVersion == "" {
		if value, ok := raw.rawString("software_version"); ok {
			info.SourceVersion = strings.TrimSpace(value)
		}
	}
	if info.SourceVersion == "" {
		info.SourceVersion = "unknown"
	}
	if strictErr == nil && strictCfg != nil {
		url := fmt.Sprintf("http://127.0.0.1:%d/mcp", strictCfg.MCPListenPort)
		info.MCPURL = &url
	} else if port, portErr := resolveMCPPort(inst, raw); portErr == nil {
		url := fmt.Sprintf("http://127.0.0.1:%d/mcp", port)
		info.MCPURL = &url
	}
	return info, nil
}

// queryCenterOnline asks the center whether the connector is online. Only a
// 200 response with a boolean `online` yields true/false; everything else is
// "unknown" with a diagnostic reason.
func queryCenterOnline(ctx context.Context, centerURL, connectorID, pat string, caPEM []byte, timeout time.Duration) (any, string) {
	if pat == "" {
		return "unknown", reasonPATMissing
	}
	base, err := url.Parse(centerURL)
	if err != nil || base.Scheme != "https" || base.Host == "" {
		return "unknown", reasonUnreachable
	}
	base.Path = "/api/v1/connectors/detail"
	base.RawQuery = ""
	base.Fragment = ""
	query := base.Query()
	query.Set("connector_id", connectorID)
	base.RawQuery = query.Encode()

	var rootCAs *x509.CertPool
	if len(caPEM) > 0 {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(caPEM) {
			return "unknown", reasonCAUnreadable
		}
		rootCAs = pool
	}
	transport := &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout:   timeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
			RootCAs:    rootCAs,
		},
		ResponseHeaderTimeout: timeout,
		DisableKeepAlives:     true,
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, base.String(), nil)
	if err != nil {
		return "unknown", reasonUnreachable
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+pat)
	resp, err := client.Do(req)
	if err != nil {
		if reqCtx.Err() != nil {
			return "unknown", reasonUnreachable
		}
		return "unknown", reasonUnreachable
	}
	defer resp.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1024*1024+1))
	if readErr != nil || len(body) > 1024*1024 {
		return "unknown", reasonProtocol
	}
	if resp.StatusCode != http.StatusOK {
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return "unknown", reasonTokenRejected
		case http.StatusNotFound:
			return "unknown", reasonNotFound
		default:
			return "unknown", reasonCenterError
		}
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(body, &payload); err != nil || payload == nil {
		return "unknown", reasonProtocol
	}
	rawOnline, ok := payload["online"]
	if !ok {
		return "unknown", reasonProtocol
	}
	var online bool
	if err := json.Unmarshal(rawOnline, &online); err != nil {
		return "unknown", reasonProtocol
	}
	return online, reasonOK
}

func processStateLabel(state string) string {
	switch state {
	case processRunning:
		return "运行中"
	case processStopped:
		return "未运行"
	default:
		return "未知"
	}
}

func onlineStateLabel(online any) string {
	switch value := online.(type) {
	case bool:
		if value {
			return "在线（中心已确认）"
		}
		return "离线（中心尚未确认在线）"
	default:
		return "未知（无法向中心确认）"
	}
}

func statusNextSteps(status StatusJSON, reason string, dockerNotice bool) []string {
	steps := make([]string, 0, 4)
	if status.ProcessState == processStopped {
		steps = append(steps, "启动连接器：feedstock-connector start")
	} else if status.ProcessState == processUnknown {
		if dockerNotice {
			steps = append(steps, "检查 Docker 服务与连接器镜像后重试：feedstock-connector status")
		} else {
			steps = append(steps, "确认进程/容器状态；需要时启动：feedstock-connector start")
		}
		steps = append(steps, "查看日志：feedstock-connector logs --lines 100")
	}
	if status.Online == "unknown" {
		switch reason {
		case reasonPATMissing:
			steps = append(steps, "未找到可用的 PAT 文件（"+status.PATFile+"）；请重新完成配置：feedstock-connector setup")
		case reasonPATInvalid:
			steps = append(steps, "PAT 文件内容无效；请重新完成配置：feedstock-connector setup")
		case reasonCAUnreadable:
			steps = append(steps, "无法读取配置中的 CA 证书文件；请检查配置或重新运行：feedstock-connector setup")
		case reasonTokenRejected:
			steps = append(steps, "中心拒绝了状态查询（PAT 可能无效、过期或被停用）；请重新运行：feedstock-connector setup")
		case reasonNotFound:
			steps = append(steps, "中心未找到该连接器，或当前 PAT 无权查看该连接器；请确认账户与连接器归属，或重新运行：feedstock-connector setup")
		case reasonCenterError:
			steps = append(steps, "中心返回异常响应；请稍后重试：feedstock-connector status")
		case reasonProtocol:
			steps = append(steps, "中心响应格式异常；请确认 center_url 与 CA 配置，或查看日志：feedstock-connector logs --lines 100")
		case reasonDockerUnavail:
			// Docker notice already added above.
		default:
			steps = append(steps, "无法连接中心；请检查网络、中心地址与 CA 信任，或查看日志：feedstock-connector logs --lines 100")
		}
	} else if value, ok := status.Online.(bool); ok {
		if !value {
			if status.ProcessState == processRunning {
				steps = append(steps, "连接器进程已运行，但中心尚未确认在线（首次心跳前或心跳失败）；稍后重试：feedstock-connector status")
				steps = append(steps, "若持续离线，请查看日志：feedstock-connector logs --lines 100")
			} else {
				steps = append(steps, "中心当前未确认该连接器在线；启动连接器后稍等片刻再查看：feedstock-connector start")
			}
		} else if status.ProcessState == processStopped {
			steps = append(steps, "中心仍在宽限期内显示在线（最多约 60 秒）；连接器进程未运行，需要时启动：feedstock-connector start")
		}
	}
	if len(steps) == 0 {
		steps = append(steps, "查看日志：feedstock-connector logs --lines 100")
		steps = append(steps, "查看机器可读状态：feedstock-connector status --json")
	}
	return steps
}

func formatStatusHuman(result *StatusResult) string {
	status := result.Status
	var b strings.Builder
	b.WriteString("feedstock 连接器状态\n")
	fmt.Fprintf(&b, "  安装类型:   %s\n", status.InstallKind)
	fmt.Fprintf(&b, "  安装目录:   %s\n", status.InstallDir)
	fmt.Fprintf(&b, "  配置文件:   %s\n", status.ConfigPath)
	fmt.Fprintf(&b, "  PAT 文件:   %s\n", status.PATFile)
	fmt.Fprintf(&b, "  中心地址:   %s\n", status.CenterURL)
	fmt.Fprintf(&b, "  控制入口:   %s\n", status.ControlEntry)
	fmt.Fprintf(&b, "  进程状态:   %s (%s)\n", processStateLabel(status.ProcessState), status.ProcessState)
	fmt.Fprintf(&b, "  中心在线:   %s (%s)\n", onlineStateLabel(status.Online), onlineValueString(status.Online))
	if result.DockerNotice || result.Reason == reasonDockerUnavail {
		b.WriteString("\n提示：Docker 或连接器镜像不可用，无法在容器内查询在线状态；以上信息来自安装目录。\n")
	}
	b.WriteString("\n下一步:\n")
	for _, step := range statusNextSteps(status, result.Reason, result.DockerNotice) {
		fmt.Fprintf(&b, "  - %s\n", step)
	}
	return b.String()
}

func onlineValueString(online any) string {
	switch value := online.(type) {
	case bool:
		if value {
			return "true"
		}
		return "false"
	default:
		return "unknown"
	}
}

func formatInfoHuman(info *InfoJSON) string {
	mcpURL := "（未知）"
	if info.MCPURL != nil {
		mcpURL = *info.MCPURL + "（仅本机 HTTP 回环；无需 CA）"
	}
	var b strings.Builder
	b.WriteString("feedstock 连接器安装信息\n")
	fmt.Fprintf(&b, "  安装格式:   %d\n", info.InstallFormat)
	fmt.Fprintf(&b, "  安装类型:   %s\n", info.InstallKind)
	fmt.Fprintf(&b, "  安装目录:   %s\n", info.InstallDir)
	fmt.Fprintf(&b, "  配置文件:   %s\n", info.ConfigPath)
	fmt.Fprintf(&b, "  PAT 文件:   %s\n", info.PATFile)
	fmt.Fprintf(&b, "  中心地址:   %s\n", info.CenterURL)
	fmt.Fprintf(&b, "  控制入口:   %s\n", info.ControlEntry)
	fmt.Fprintf(&b, "  MCP 地址:   %s\n", mcpURL)
	fmt.Fprintf(&b, "  版本:       %s\n", info.SourceVersion)
	b.WriteString("\n下一步:\n")
	b.WriteString("  - 查看运行状态：feedstock-connector status\n")
	b.WriteString("  - 查看日志：feedstock-connector logs --lines 100\n")
	return b.String()
}
