package agentcli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const maxDownloadBytes int64 = 1024 * 1024 * 1024

const downloadHelp = `用法:
  feedstock-connector-download --project-id <uuid> --file-id <uuid> --out <目标文件路径> [--force] [--json] [--home <安装目录>]
  feedstock-connector-download --config <connector.json> --project-id <uuid> --file-id <uuid> --out <目标文件路径> [--force] [--json] [--pat <令牌> | --pat-file <文件>]

下载已获授权的文件到本机指定路径。读取连接器部署配置与数据源账户 PAT，经中心校验并申请一次性 ticket，
直连连接器取数，校验 SHA-256 后原子写入目标。目标已存在且未加 --force、目标是目录或不是普通文件时失败；
失败不清理旧目标。

选项:
  --project-id <uuid>  项目 ID（必填）
  --file-id <uuid>     文件 ID（必填）
  --out <路径>         目标文件路径（必填；相对路径按当前工作目录解析，父目录自动创建）
  --force              覆盖已存在的目标文件（仅替换目标本身，不写穿符号链接）
  --json               以 JSON 输出（stdout 仅 JSON）：file_id、project_id、path、bytes、sha256、content_hash
  --home <安装目录>    临时选择已安装实例（默认使用当前实例指针或默认安装目录；PAT 取自实例数据目录）
  --config <路径>      未安装直跑：直接使用 connector.json，不读取实例状态
  --pat <令牌>         未安装直跑：直接提供 PAT（优先于 --pat-file 与环境变量）
  --pat-file <路径>    未安装直跑：从文件读取 PAT（须为可读普通文件，内容为单个令牌）
  --help, -h           显示本帮助
  --version            显示版本

说明:
  - 已安装实例模式（--home 或默认实例）只读实例的 connector.json 与 secrets/pat.txt，不接受 --pat/--pat-file，
    也不读取 FEEDSTOCK_PAT/FEEDSTOCK_PAT_FILE；--config 与 --home 不能同时使用。
  - 未安装直跑模式（--config）按优先级读取 PAT：--pat > --pat-file > FEEDSTOCK_PAT > FEEDSTOCK_PAT_FILE；
    四者均缺失时退出 2，且不会读取配置文件目录下的 secrets/pat.txt。
  - 直跑模式的相对 ca_cert_file 按配置文件所在目录解析；未配置 local_api_url 时使用 https://127.0.0.1:<listen_port>。
  - 只写 --out；不写连接器安装目录、data/、配置或日志。
  - 只读部署配置与 PAT；不输出 PAT、连接器凭据或 ticket。
  - 需要连接器正在运行；不可用时请交由运维处理。
`

type downloadOptions struct {
	home       string
	homeSet    bool
	config     string
	configSet  bool
	pat        string
	patSet     bool
	patFile    string
	patFileSet bool
	projectID  string
	fileID     string
	out        string
	force      bool
	json       bool
	help       bool
	version    bool
}

func parseDownloadArgs(args []string) (*downloadOptions, *Failure) {
	opts := &downloadOptions{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--help" || arg == "-h":
			opts.help = true
		case arg == "--version":
			opts.version = true
		case arg == "--force":
			opts.force = true
		case arg == "--json":
			opts.json = true
		case arg == "--home":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "--") || args[i+1] == "" {
				return nil, usageFailure("--home 需要一个安装目录参数", "运行 feedstock-connector-download --help 查看用法。")
			}
			opts.home = args[i+1]
			opts.homeSet = true
			i++
		case strings.HasPrefix(arg, "--home="):
			opts.home = strings.TrimPrefix(arg, "--home=")
			if opts.home == "" {
				return nil, usageFailure("--home 不能为空", "运行 feedstock-connector-download --help 查看用法。")
			}
			opts.homeSet = true
		case arg == "--config" || strings.HasPrefix(arg, "--config="):
			value, next, err := takeValue(args, i, "config")
			if err != nil {
				return nil, err
			}
			opts.config = value
			opts.configSet = true
			i = next
		case arg == "--pat" || strings.HasPrefix(arg, "--pat="):
			value, next, err := takeValue(args, i, "pat")
			if err != nil {
				return nil, err
			}
			opts.pat = value
			opts.patSet = true
			i = next
		case arg == "--pat-file" || strings.HasPrefix(arg, "--pat-file="):
			value, next, err := takeValue(args, i, "pat-file")
			if err != nil {
				return nil, err
			}
			opts.patFile = value
			opts.patFileSet = true
			i = next
		case arg == "--project-id" || strings.HasPrefix(arg, "--project-id="):
			value, next, err := takeValue(args, i, "project-id")
			if err != nil {
				return nil, err
			}
			opts.projectID = value
			i = next
		case arg == "--file-id" || strings.HasPrefix(arg, "--file-id="):
			value, next, err := takeValue(args, i, "file-id")
			if err != nil {
				return nil, err
			}
			opts.fileID = value
			i = next
		case arg == "--out" || strings.HasPrefix(arg, "--out="):
			value, next, err := takeValue(args, i, "out")
			if err != nil {
				return nil, err
			}
			opts.out = value
			i = next
		case strings.HasPrefix(arg, "-"):
			return nil, usageFailure("download 未知参数："+arg, "运行 feedstock-connector-download --help 查看用法。")
		default:
			return nil, usageFailure("download 不接受位置参数："+arg, "运行 feedstock-connector-download --help 查看用法。")
		}
	}
	if fail := validateModeFlags("download", opts.configSet, opts.homeSet, opts.patSet, opts.patFileSet); fail != nil {
		return nil, fail
	}
	return opts, nil
}

func takeValue(args []string, index int, flag string) (string, int, *Failure) {
	arg := args[index]
	if eq := strings.Index(arg, "="); eq >= 0 {
		value := arg[eq+1:]
		if value == "" {
			return "", index, usageFailure("--"+flag+" 需要一个非空值", "运行 feedstock-connector-download --help 查看用法。")
		}
		return value, index, nil
	}
	if index+1 >= len(args) || strings.HasPrefix(args[index+1], "--") {
		return "", index, usageFailure("--"+flag+" 需要一个值", "运行 feedstock-connector-download --help 查看用法。")
	}
	return args[index+1], index + 1, nil
}

func isUUID(value string) bool {
	if len(value) != 36 {
		return false
	}
	for i, r := range value {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return false
			}
		default:
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
				return false
			}
		}
	}
	return true
}

func isSha256Hex(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, r := range value {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}

func stringHasControl(value string) bool {
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func validateOutValue(raw string) (string, *Failure) {
	if raw == "" || strings.ContainsRune(raw, '\x00') {
		return "", usageFailure("--out 必须是非空文件路径", "请传入目标文件路径后重试。")
	}
	if strings.HasSuffix(raw, "/") || strings.HasSuffix(raw, "\\") || raw == "." || raw == ".." {
		return "", usageFailure("--out 必须是文件路径（不能是目录或以分隔符结尾）："+raw, "请将 --out 改为具体文件路径后重试。")
	}
	base := filepath.Base(raw)
	if base == "." || base == ".." || base == "" {
		return "", usageFailure("--out 必须是文件路径（不能是目录）："+raw, "请将 --out 改为具体文件路径后重试。")
	}
	if stringHasControl(raw) {
		return "", usageFailure("--out 包含不允许的控制字符", "请改用不含控制字符的文件路径后重试。")
	}
	if !filepath.IsAbs(raw) {
		abs, err := filepath.Abs(raw)
		if err != nil {
			return "", usageFailure("无法解析 --out 路径："+raw, "请检查目标路径后重试。")
		}
		raw = abs
	}
	return filepath.Clean(raw), nil
}

func inspectTarget(target string, force bool) *Failure {
	info, err := os.Lstat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return &Failure{Message: "无法检查目标路径：" + target, NextStep: "请检查目标路径与父目录权限后重试。", Code: "download.write_failed", Exit: 1}
	}
	if info.IsDir() {
		return &Failure{Message: "目标路径是目录，无法保存文件：" + target, NextStep: "请将 --out 改为具体文件路径后重试。", Code: "download.target_is_directory", Exit: 1}
	}
	if info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		if !force {
			return &Failure{Message: "目标文件已存在：" + target, NextStep: "如需覆盖请加 --force 后重试。", Code: "download.target_exists", Exit: 1}
		}
		return nil
	}
	return &Failure{Message: "目标路径不是普通文件：" + target, NextStep: "请更换目标路径后重试（仅支持普通文件或符号链接目标）。", Code: "download.target_not_regular", Exit: 1}
}

type detailFile struct {
	FileID      string `json:"file_id"`
	Path        string `json:"path"`
	ContentHash string `json:"content_hash"`
}

type detailResponse struct {
	ProjectID string       `json:"project_id"`
	Files     []detailFile `json:"files"`
}

type ticketResponse struct {
	SchemaVersion string `json:"schema_version"`
	Ticket        string `json:"ticket"`
	FileID        string `json:"file_id"`
	FileHash      string `json:"file_hash"`
	ConnectorURL  string `json:"connector_url"`
	ExpiresAt     string `json:"expires_at"`
}

type ticketInfo struct {
	ticket       string
	connectorURL string
	fileHash     string
}

func validateTicket(raw ticketResponse, fileID string) (*ticketInfo, bool) {
	if raw.SchemaVersion != "1" {
		return nil, false
	}
	if len(raw.Ticket) < 32 || len(raw.Ticket) > 512 || stringHasControl(raw.Ticket) {
		return nil, false
	}
	if !isUUID(raw.FileID) || !strings.EqualFold(raw.FileID, fileID) {
		return nil, false
	}
	if !isSha256Hex(raw.FileHash) {
		return nil, false
	}
	connectorURL := normalizeConnectorURL(raw.ConnectorURL, fileID)
	if connectorURL == "" {
		return nil, false
	}
	if _, err := time.Parse(time.RFC3339Nano, raw.ExpiresAt); err != nil {
		return nil, false
	}
	return &ticketInfo{ticket: raw.Ticket, connectorURL: connectorURL, fileHash: strings.ToLower(raw.FileHash)}, true
}

func normalizeConnectorURL(raw, fileID string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2048 || strings.Contains(raw, "#") {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.Fragment != "" {
		return ""
	}
	q := parsed.Query()
	if q.Has("file_id") {
		return ""
	}
	q.Add("file_id", fileID)
	parsed.RawQuery = q.Encode()
	out := parsed.String()
	if len(out) > 4096 {
		return ""
	}
	return out
}

func makeCenterURL(base, path string, query map[string]string) (string, error) {
	u, err := url.Parse(strings.TrimRight(base, "/") + path)
	if err != nil {
		return "", err
	}
	q := u.Query()
	for k, v := range query {
		q.Set(k, v)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func RunDownload(args []string, stdout, stderr io.Writer) int {
	opts, fail := parseDownloadArgs(args)
	if fail != nil {
		return printFailure(stderr, fail)
	}
	if opts.help {
		fmt.Fprint(stdout, downloadHelp)
		return 0
	}
	if opts.version {
		fmt.Fprintf(stdout, "feedstock-connector-download %s\n", Version)
		return 0
	}
	if opts.projectID == "" {
		return printFailure(stderr, usageFailure("download 需要 --project-id <uuid>", "运行 feedstock-connector-download --help 查看用法。"))
	}
	if opts.fileID == "" {
		return printFailure(stderr, usageFailure("download 需要 --file-id <uuid>", "运行 feedstock-connector-download --help 查看用法。"))
	}
	if opts.out == "" {
		return printFailure(stderr, usageFailure("download 需要 --out <目标文件路径>", "运行 feedstock-connector-download --help 查看用法。"))
	}
	if !isUUID(opts.projectID) {
		return printFailure(stderr, usageFailure("--project-id 必须是 UUID："+opts.projectID, "运行 feedstock-connector-download --help 查看用法。"))
	}
	if !isUUID(opts.fileID) {
		return printFailure(stderr, usageFailure("--file-id 必须是 UUID："+opts.fileID, "运行 feedstock-connector-download --help 查看用法。"))
	}
	projectID := strings.ToLower(opts.projectID)
	fileID := strings.ToLower(opts.fileID)
	target, fail := validateOutValue(opts.out)
	if fail != nil {
		return printFailure(stderr, fail)
	}
	if fail := inspectTarget(target, opts.force); fail != nil {
		return printFailure(stderr, fail)
	}

	var (
		loaded *LoadedConfig
		err    error
	)
	if opts.configSet {
		loaded, err = loadDirectConnectorConfig(opts.config)
		if err != nil {
			return printFailure(stderr, err)
		}
		pat, fail := resolveDirectPAT(directPATOptions{pat: opts.pat, patSet: opts.patSet, patFile: opts.patFile, patFileSet: opts.patFileSet}, "download")
		if fail != nil {
			return printFailure(stderr, fail)
		}
		loaded.PAT = pat
	} else {
		inst, err := ResolveInstance(opts.home, opts.homeSet)
		if err != nil {
			return printFailure(stderr, err)
		}
		loaded, err = loadConnectorConfig(inst)
		if err != nil {
			return printFailure(stderr, err)
		}
	}
	jsonClient, err := newHTTPClient(loaded.CAPEM, centerTimeoutMS, centerTimeoutMS)
	if err != nil {
		return printFailure(stderr, usageFailure("连接器 CA 配置无效；请交由运维处理。", "请交由运维处理。"))
	}
	fetchClient, err := newHTTPClient(loaded.CAPEM, 0, connectorHeaderTimeout)
	if err != nil {
		return printFailure(stderr, usageFailure("连接器 CA 配置无效；请交由运维处理。", "请交由运维处理。"))
	}
	requestID := generateRequestID()
	ctx := context.Background()

	detailURL, err := makeCenterURL(loaded.Config.CenterURL, "/api/v1/projects/detail", map[string]string{"project_id": projectID})
	if err != nil {
		return printFailure(stderr, usageFailure("连接器配置中的中心地址无效；请交由运维处理。", "请交由运维处理。"))
	}
	detailCtx, cancel := context.WithTimeout(ctx, centerTimeoutMS)
	detailRes, err := postCenterJSON(detailCtx, jsonClient, detailURL, loaded.PAT, requestID)
	cancel()
	if err != nil {
		return printFailure(stderr, failureFromTransport("center", err, requestID))
	}
	if detailRes.RequestID != "" {
		requestID = detailRes.RequestID
	}
	if detailRes.Status != 200 {
		return printFailure(stderr, failureFromResponse(detailRes, "center"))
	}
	var detail detailResponse
	if err := json.Unmarshal(detailRes.Body, &detail); err != nil || !isUUID(detail.ProjectID) || detail.Files == nil {
		return printFailure(stderr, &Failure{Message: "中心返回了非预期的项目详情响应", NextStep: "请稍后重试；若持续失败，请交由运维处理。", Code: "mcp.center_invalid_response", RequestID: requestID, Exit: 1})
	}
	if !strings.EqualFold(detail.ProjectID, projectID) {
		return printFailure(stderr, &Failure{Message: "中心返回了非预期的项目详情响应", NextStep: "请稍后重试；若持续失败，请交由运维处理。", Code: "mcp.center_invalid_response", RequestID: requestID, Exit: 1})
	}
	found := false
	for _, f := range detail.Files {
		if isUUID(f.FileID) && strings.EqualFold(f.FileID, fileID) {
			if f.Path == "" {
				return printFailure(stderr, &Failure{Message: "中心返回了非预期的项目详情响应", NextStep: "请稍后重试；若持续失败，请交由运维处理。", Code: "mcp.center_invalid_response", RequestID: requestID, Exit: 1})
			}
			found = true
			break
		}
	}
	if !found {
		return printFailure(stderr, &Failure{Message: "文件不存在或不属于该项目，或当前账户无权查看", NextStep: nextStepForProblem("resource.not_found"), Code: "resource.not_found", RequestID: requestID, Exit: 1})
	}

	ticketURL, err := makeCenterURL(loaded.Config.CenterURL, "/api/v1/files/fetch-ticket", map[string]string{"file_id": fileID})
	if err != nil {
		return printFailure(stderr, usageFailure("连接器配置中的中心地址无效；请交由运维处理。", "请交由运维处理。"))
	}
	ticketCtx, cancel := context.WithTimeout(ctx, centerTimeoutMS)
	ticketRes, err := postCenterJSON(ticketCtx, jsonClient, ticketURL, loaded.PAT, requestID)
	cancel()
	if err != nil {
		return printFailure(stderr, failureFromTransport("center", err, requestID))
	}
	if ticketRes.RequestID != "" {
		requestID = ticketRes.RequestID
	}
	if ticketRes.Status != 200 {
		return printFailure(stderr, failureFromResponse(ticketRes, "center"))
	}
	var ticketRaw ticketResponse
	if err := json.Unmarshal(ticketRes.Body, &ticketRaw); err != nil {
		return printFailure(stderr, &Failure{Message: "中心返回了非预期的取数 ticket 响应", NextStep: "请稍后重试；若持续失败，请交由运维处理。", Code: "mcp.center_invalid_response", RequestID: requestID, Exit: 1})
	}
	ticket, ok := validateTicket(ticketRaw, fileID)
	if !ok {
		return printFailure(stderr, &Failure{Message: "中心返回了非预期的取数 ticket 响应", NextStep: "请稍后重试；若持续失败，请交由运维处理。", Code: "mcp.center_invalid_response", RequestID: requestID, Exit: 1})
	}
	result, fail := fetchAndWrite(ctx, fetchClient, ticket, target, opts.force, requestID, projectID, fileID)
	if fail != nil {
		return printFailure(stderr, fail)
	}
	if opts.json {
		payload, err := json.Marshal(result)
		if err != nil {
			return printFailure(stderr, operationFailure("生成结果失败", "请稍后重试。"))
		}
		fmt.Fprintf(stdout, "%s\n", payload)
		return 0
	}
	fmt.Fprintf(stdout, "已下载文件到：%s\n  项目 ID: %s\n  文件 ID: %s\n  大小:    %d 字节\n  SHA-256: %s\n\n", result.Path, result.ProjectID, result.FileID, result.Bytes, result.SHA256)
	return 0
}

type downloadResult struct {
	FileID      string `json:"file_id"`
	ProjectID   string `json:"project_id"`
	Path        string `json:"path"`
	Bytes       int64  `json:"bytes"`
	SHA256      string `json:"sha256"`
	ContentHash string `json:"content_hash"`
}

func fetchAndWrite(ctx context.Context, client *http.Client, ticket *ticketInfo, target string, force bool, requestID, projectID, fileID string) (*downloadResult, *Failure) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ticket.connectorURL, nil)
	if err != nil {
		return nil, &Failure{Message: "连接器取数地址无效", NextStep: "请交由运维处理。", Code: "mcp.connector_invalid_response", RequestID: requestID, Exit: 1}
	}
	req.Header.Set("Authorization", "Bearer "+ticket.ticket)
	req.Header.Set("Accept", "application/octet-stream")
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("X-Request-Id", requestID)
	resp, err := client.Do(req)
	if err != nil {
		return nil, failureFromTransport("connector", err, requestID)
	}
	defer resp.Body.Close()
	if rid := strings.TrimSpace(resp.Header.Get("X-Request-Id")); validRequestID(rid) {
		requestID = rid
	}
	if resp.StatusCode != 200 {
		body, readErr := readLimited(resp.Body, maxErrorBodyBytes)
		if readErr != nil {
			return nil, &Failure{Message: "连接器返回了非预期的取数响应", NextStep: "请稍后重试；若持续失败，请交由运维处理。", Code: "mcp.connector_invalid_response", RequestID: requestID, Exit: 1}
		}
		return nil, failureFromResponse(&centerResponse{Status: resp.StatusCode, Header: resp.Header, Body: body, RequestID: requestID}, "connector")
	}
	contentType := strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
	if strings.ToLower(contentType) != "application/octet-stream" {
		return nil, &Failure{Message: "连接器返回了非预期的取数响应（Content-Type 不是 application/octet-stream）", NextStep: "请稍后重试；若持续失败，请交由运维处理。", Code: "mcp.connector_invalid_response", RequestID: requestID, Exit: 1}
	}
	for _, value := range resp.Header.Values("Content-Encoding") {
		for _, part := range strings.Split(value, ",") {
			enc := strings.ToLower(strings.TrimSpace(part))
			if enc != "" && enc != "identity" {
				return nil, &Failure{Message: "连接器返回了非预期的取数响应（Content-Encoding 不是 identity）", NextStep: "请稍后重试；若持续失败，请交由运维处理。", Code: "mcp.connector_invalid_response", RequestID: requestID, Exit: 1}
			}
		}
	}
	if values := resp.Header.Values("X-Feedstock-Content-Hash"); len(values) > 0 {
		headerHash := strings.ToLower(strings.TrimSpace(values[0]))
		if len(values) != 1 || !isSha256Hex(headerHash) || headerHash != ticket.fileHash {
			return nil, &Failure{Message: "文件内容校验失败（响应头中的 X-Feedstock-Content-Hash 与预期不一致），未写入目标", NextStep: "请稍后重试；若持续失败，请交由运维处理。", Code: "mcp.download_hash_mismatch", RequestID: requestID, Exit: 1}
		}
	}
	var contentLength int64 = -1
	if raw := strings.TrimSpace(resp.Header.Get("Content-Length")); raw != "" {
		parsed, err := parseContentLength(raw)
		if err != nil {
			return nil, &Failure{Message: "连接器返回了非预期的取数响应（Content-Length 无效）", NextStep: "请稍后重试；若持续失败，请交由运维处理。", Code: "mcp.connector_invalid_response", RequestID: requestID, Exit: 1}
		}
		if parsed > maxDownloadBytes {
			return nil, &Failure{Message: "文件超过下载大小上限（1 GiB），未写入目标", NextStep: "请确认文件大小；如需下载大文件请通过其他受控方式获取。", Code: "mcp.download_too_large", RequestID: requestID, Exit: 1}
		}
		contentLength = parsed
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return nil, writeFailure(target, err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".feedstock-download-*")
	if err != nil {
		return nil, writeFailure(target, err)
	}
	tmpPath := tmp.Name()
	renamed := false
	defer func() {
		if tmp != nil {
			_ = tmp.Close()
		}
		if !renamed {
			_ = os.Remove(tmpPath)
		}
	}()
	hasher := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(tmp, hasher), io.LimitReader(resp.Body, maxDownloadBytes+1))
	if copyErr != nil {
		return nil, &Failure{Message: "下载内容不完整（连接中断或响应提前结束），未写入目标", NextStep: "请稍后重试；若持续失败，请交由运维处理。", Code: "mcp.download_incomplete", RequestID: requestID, Exit: 1}
	}
	if written > maxDownloadBytes {
		return nil, &Failure{Message: "文件超过下载大小上限（1 GiB），未写入目标", NextStep: "请确认文件大小；如需下载大文件请通过其他受控方式获取。", Code: "mcp.download_too_large", RequestID: requestID, Exit: 1}
	}
	if contentLength >= 0 && written != contentLength {
		return nil, &Failure{Message: "下载内容不完整（实际字节数与 Content-Length 不一致），未写入目标", NextStep: "请稍后重试；若持续失败，请交由运维处理。", Code: "mcp.download_incomplete", RequestID: requestID, Exit: 1}
	}
	actualHash := strings.ToLower(hex.EncodeToString(hasher.Sum(nil)))
	if actualHash != ticket.fileHash {
		return nil, &Failure{Message: "文件内容校验失败（SHA-256 与预期不一致），未写入目标", NextStep: "请稍后重试；若持续失败，请交由运维处理。", Code: "mcp.download_hash_mismatch", RequestID: requestID, Exit: 1}
	}
	if err := tmp.Sync(); err != nil {
		return nil, writeFailure(target, err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		return nil, writeFailure(target, err)
	}
	if err := tmp.Close(); err != nil {
		return nil, writeFailure(target, err)
	}
	tmp = nil
	if fail := inspectTarget(target, force); fail != nil {
		return nil, fail
	}
	if err := os.Rename(tmpPath, target); err != nil {
		return nil, writeFailure(target, err)
	}
	renamed = true
	_ = os.Chmod(target, 0o600)
	return &downloadResult{FileID: fileID, ProjectID: projectID, Path: target, Bytes: written, SHA256: actualHash, ContentHash: actualHash}, nil
}

func parseContentLength(raw string) (int64, error) {
	if raw == "" {
		return -1, errors.New("empty")
	}
	for _, r := range raw {
		if r < '0' || r > '9' {
			return 0, errors.New("invalid")
		}
	}
	var value int64
	for _, r := range raw {
		if value > (1<<63-1-int64(r-'0'))/10 {
			return 0, errors.New("overflow")
		}
		value = value*10 + int64(r-'0')
	}
	return value, nil
}

func writeFailure(target string, err error) *Failure {
	reason := ""
	if err != nil && err.Error() != "" {
		reason = "（" + err.Error() + "）"
	}
	return &Failure{Message: "写入目标文件失败：" + target + reason, NextStep: "请检查目标目录权限与磁盘空间后重试。", Code: "mcp.download_write_failed", Exit: 1}
}
