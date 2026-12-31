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

func downloadHelp() string {
	return `用法: feedstock-connector-agent download --work-root <目录> --project-id <uuid> --file-id <uuid> --out <路径> [--force] [--json]

下载已获授权的文件到本机指定路径。经中心校验并申请一次性 ticket 后直连连接器取数，校验 SHA-256 后原子写入目标。
目标已存在且未加 --force、目标是目录或不是普通文件时失败；失败不清理旧目标。download 不执行预检。

选项:
  --work-root <目录>   当前连接器实例的宿主机数据目录（必填）
  --project-id <uuid>  项目 ID（必填）
  --file-id <uuid>     文件 ID（必填）
  --out <路径>         目标文件路径（必填；相对路径按当前工作目录解析，父目录自动创建）
  --force              覆盖已存在的目标文件（仅替换目标本身，不写穿符号链接）
  --json               以 JSON 输出（stdout 仅 JSON）：file_id、project_id、path、bytes、sha256、content_hash
  --help, -h           显示本帮助
  --version            显示版本

示例:
  feedstock-connector-agent --work-root <work_root> download --project-id <uuid> --file-id <uuid> --out ./report.md
  feedstock-connector-agent --work-root <work_root> download --project-id <uuid> --file-id <uuid> --out ./report.md --force --json

说明:
  - 只写 --out；不写工作根或其他位置（容器形态下不复制源文件）。
  - 输出不包含实例自身凭据、证书或 ticket。
  - 需要连接器正在运行；实例不可用时请交由运维处理。

退出码:
  0 成功；1 下载/业务/API/网络失败；2 用法/输入/实例/配置错误
`
}

type downloadOptions struct {
	workRoot    string
	workRootSet bool
	projectID   string
	fileID      string
	out         string
	force       bool
	json        bool
}

func (a *agent) runDownload(g globalOptions, args []string) int {
	opts := &downloadOptions{workRoot: g.workRoot, workRootSet: g.workRootSet}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--help" || arg == "-h":
			fmt.Fprint(a.stdout, downloadHelp())
			return 0
		case arg == "--version":
			return a.printVersion()
		case arg == "--force":
			opts.force = true
		case arg == "--json":
			opts.json = true
		case arg == "--work-root" || strings.HasPrefix(arg, "--work-root="):
			value, next, fail := takeValue(args, i, "work-root", "download")
			if fail != nil {
				return a.fail(fail)
			}
			if fail := checkWorkRootArgument(value); fail != nil {
				return a.fail(fail)
			}
			if opts.workRootSet {
				return a.fail(usageFailure("重复参数：--work-root", helpHint("download")))
			}
			opts.workRoot = value
			opts.workRootSet = true
			i = next
		case arg == "--project-id" || strings.HasPrefix(arg, "--project-id="):
			value, next, fail := takeValue(args, i, "project-id", "download")
			if fail != nil {
				return a.fail(fail)
			}
			opts.projectID = value
			i = next
		case arg == "--file-id" || strings.HasPrefix(arg, "--file-id="):
			value, next, fail := takeValue(args, i, "file-id", "download")
			if fail != nil {
				return a.fail(fail)
			}
			opts.fileID = value
			i = next
		case arg == "--out" || strings.HasPrefix(arg, "--out="):
			value, next, fail := takeValue(args, i, "out", "download")
			if fail != nil {
				return a.fail(fail)
			}
			opts.out = value
			i = next
		case arg == "--":
			return a.fail(positionalFailure("download"))
		case strings.HasPrefix(arg, "-"):
			return a.fail(unknownParamFailure("download"))
		default:
			return a.fail(positionalFailure("download"))
		}
	}
	if opts.projectID == "" {
		return a.fail(usageFailure("download 需要 --project-id <uuid>", helpHint("download")))
	}
	if opts.fileID == "" {
		return a.fail(usageFailure("download 需要 --file-id <uuid>", helpHint("download")))
	}
	if opts.out == "" {
		return a.fail(usageFailure("download 需要 --out <目标文件路径>", helpHint("download")))
	}
	if !opts.workRootSet || opts.workRoot == "" {
		return a.fail(usageFailure("download 需要 --work-root <目录>", helpHint("download")))
	}
	if !isUUID(opts.projectID) {
		return a.fail(usageFailure("--project-id 必须是 UUID", helpHint("download")))
	}
	if !isUUID(opts.fileID) {
		return a.fail(usageFailure("--file-id 必须是 UUID", helpHint("download")))
	}
	projectID := strings.ToLower(opts.projectID)
	fileID := strings.ToLower(opts.fileID)
	target, fail := validateOutValue(opts.out)
	if fail != nil {
		return a.fail(fail)
	}
	if fail := inspectTarget(target, opts.force); fail != nil {
		return a.fail(fail)
	}

	loaded, fail := loadWorkRoot(opts.workRoot)
	if fail != nil {
		return a.fail(fail)
	}
	a.redactor.addOwnSecrets(loaded)

	jsonClient, err := newHTTPClient(loaded.CAPEM, centerTimeoutMS, centerTimeoutMS)
	if err != nil {
		return a.fail(instanceUnavailableFailure())
	}
	fetchClient, err := newHTTPClient(loaded.CAPEM, 0, connectorHeaderTimeout)
	if err != nil {
		return a.fail(instanceUnavailableFailure())
	}
	requestID := generateRequestID()
	ctx := context.Background()

	detailURL, err := makeCenterURL(loaded.Config.CenterURL, "/api/v1/projects/detail", map[string]string{"project_id": projectID})
	if err != nil {
		return a.fail(instanceUnavailableFailure())
	}
	detailCtx, cancel := context.WithTimeout(ctx, centerTimeoutMS)
	detailRes, err := postCenterJSON(detailCtx, jsonClient, detailURL, loaded.PAT, requestID)
	cancel()
	if err != nil {
		return a.fail(failureFromTransport("center", err, requestID))
	}
	if detailRes.RequestID != "" {
		requestID = detailRes.RequestID
	}
	if detailRes.Status != 200 {
		return a.fail(failureFromResponse(detailRes, "center"))
	}
	var detail detailResponse
	if err := json.Unmarshal(detailRes.Body, &detail); err != nil || !isUUID(detail.ProjectID) || detail.Files == nil {
		return a.fail(invalidResponseFailure("center", requestID))
	}
	if !strings.EqualFold(detail.ProjectID, projectID) {
		return a.fail(invalidResponseFailure("center", requestID))
	}
	found := false
	for _, f := range detail.Files {
		if isUUID(f.FileID) && strings.EqualFold(f.FileID, fileID) {
			if f.Path == "" {
				return a.fail(invalidResponseFailure("center", requestID))
			}
			found = true
			break
		}
	}
	if !found {
		return a.fail(serverFailure("文件不存在或不属于该项目，或当前账户无权查看", nextStepForProblem("resource.not_found"), "resource.not_found", requestID))
	}

	ticketURL, err := makeCenterURL(loaded.Config.CenterURL, "/api/v1/files/fetch-ticket", map[string]string{"file_id": fileID})
	if err != nil {
		return a.fail(instanceUnavailableFailure())
	}
	ticketCtx, cancel := context.WithTimeout(ctx, centerTimeoutMS)
	ticketRes, err := postCenterJSON(ticketCtx, jsonClient, ticketURL, loaded.PAT, requestID)
	cancel()
	if err != nil {
		return a.fail(failureFromTransport("center", err, requestID))
	}
	if ticketRes.RequestID != "" {
		requestID = ticketRes.RequestID
	}
	if ticketRes.Status != 200 {
		return a.fail(failureFromResponse(ticketRes, "center"))
	}
	var ticketRaw ticketResponse
	if err := json.Unmarshal(ticketRes.Body, &ticketRaw); err != nil {
		return a.fail(invalidResponseFailure("center", requestID))
	}
	ticket, ok := validateTicket(ticketRaw, fileID)
	if !ok {
		return a.fail(invalidResponseFailure("center", requestID))
	}
	result, fail := fetchAndWrite(ctx, fetchClient, ticket, target, opts.force, requestID, projectID, fileID)
	if fail != nil {
		return a.fail(fail)
	}
	if opts.json {
		payload, err := json.Marshal(result)
		if err != nil {
			return a.fail(operationFailure("生成结果失败", "请稍后重试。"))
		}
		fmt.Fprintf(a.stdout, "%s\n", payload)
		return 0
	}
	fmt.Fprintf(a.stdout, "已下载文件到：%s\n  项目 ID: %s\n  文件 ID: %s\n  大小:    %d 字节\n  SHA-256: %s\n\n", result.Path, result.ProjectID, result.FileID, result.Bytes, result.SHA256)
	return 0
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
		return "", usageFailure("--out 必须是文件路径（不能是目录或以分隔符结尾）："+safeDisplay(raw), "请将 --out 改为具体文件路径后重试。")
	}
	base := filepath.Base(raw)
	if base == "." || base == ".." || base == "" {
		return "", usageFailure("--out 必须是文件路径（不能是目录）："+safeDisplay(raw), "请将 --out 改为具体文件路径后重试。")
	}
	if stringHasControl(raw) {
		return "", usageFailure("--out 包含不允许的控制字符", "请改用不含控制字符的文件路径后重试。")
	}
	if !filepath.IsAbs(raw) {
		abs, err := filepath.Abs(raw)
		if err != nil {
			return "", usageFailure("无法解析 --out 路径："+safeDisplay(raw), "请检查目标路径后重试。")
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
		return serverFailure("无法检查目标路径："+target, "请检查目标路径与父目录权限后重试。", "download.write_failed", "")
	}
	if info.IsDir() {
		return serverFailure("目标路径是目录，无法保存文件："+target, "请将 --out 改为具体文件路径后重试。", "download.target_is_directory", "")
	}
	if info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		if !force {
			return serverFailure("目标文件已存在："+target, "如需覆盖请加 --force 后重试。", "download.target_exists", "")
		}
		return nil
	}
	return serverFailure("目标路径不是普通文件："+target, "请更换目标路径后重试（仅支持普通文件或符号链接目标）。", "download.target_not_regular", "")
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
		return nil, serverFailure("连接器取数地址无效", "请交由运维处理。", "mcp.connector_invalid_response", requestID)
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
			return nil, invalidResponseFailure("connector", requestID)
		}
		return nil, failureFromResponse(&centerResponse{Status: resp.StatusCode, Header: resp.Header, Body: body, RequestID: requestID}, "connector")
	}
	contentType := strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
	if strings.ToLower(contentType) != "application/octet-stream" {
		return nil, serverFailure("连接器返回了非预期的取数响应（Content-Type 不是 application/octet-stream）", "请稍后重试；若持续失败，请交由运维处理。", "mcp.connector_invalid_response", requestID)
	}
	for _, value := range resp.Header.Values("Content-Encoding") {
		for _, part := range strings.Split(value, ",") {
			enc := strings.ToLower(strings.TrimSpace(part))
			if enc != "" && enc != "identity" {
				return nil, serverFailure("连接器返回了非预期的取数响应（Content-Encoding 不是 identity）", "请稍后重试；若持续失败，请交由运维处理。", "mcp.connector_invalid_response", requestID)
			}
		}
	}
	if values := resp.Header.Values("X-Feedstock-Content-Hash"); len(values) > 0 {
		headerHash := strings.ToLower(strings.TrimSpace(values[0]))
		if len(values) != 1 || !isSha256Hex(headerHash) || headerHash != ticket.fileHash {
			return nil, serverFailure("文件内容校验失败（响应头中的 X-Feedstock-Content-Hash 与预期不一致），未写入目标", "请稍后重试；若持续失败，请交由运维处理。", "mcp.download_hash_mismatch", requestID)
		}
	}
	var contentLength int64 = -1
	if raw := strings.TrimSpace(resp.Header.Get("Content-Length")); raw != "" {
		parsed, err := parseContentLength(raw)
		if err != nil {
			return nil, serverFailure("连接器返回了非预期的取数响应（Content-Length 无效）", "请稍后重试；若持续失败，请交由运维处理。", "mcp.connector_invalid_response", requestID)
		}
		if parsed > maxDownloadBytes {
			return nil, serverFailure("文件超过下载大小上限（1 GiB），未写入目标", "请确认文件大小；如需下载大文件请通过其他受控方式获取。", "mcp.download_too_large", requestID)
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
		return nil, serverFailure("下载内容不完整（连接中断或响应提前结束），未写入目标", "请稍后重试；若持续失败，请交由运维处理。", "mcp.download_incomplete", requestID)
	}
	if written > maxDownloadBytes {
		return nil, serverFailure("文件超过下载大小上限（1 GiB），未写入目标", "请确认文件大小；如需下载大文件请通过其他受控方式获取。", "mcp.download_too_large", requestID)
	}
	if contentLength >= 0 && written != contentLength {
		return nil, serverFailure("下载内容不完整（实际字节数与 Content-Length 不一致），未写入目标", "请稍后重试；若持续失败，请交由运维处理。", "mcp.download_incomplete", requestID)
	}
	actualHash := strings.ToLower(hex.EncodeToString(hasher.Sum(nil)))
	if actualHash != ticket.fileHash {
		return nil, serverFailure("文件内容校验失败（SHA-256 与预期不一致），未写入目标", "请稍后重试；若持续失败，请交由运维处理。", "mcp.download_hash_mismatch", requestID)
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
	return serverFailure("写入目标文件失败："+target+reason, "请检查目标目录权限与磁盘空间后重试。", "mcp.download_write_failed", "")
}
