package mcp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
)

const (
	maxErrorBodyBytes = 1 << 20
	emptySHA256       = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

var (
	fileHashPattern  = regexp.MustCompile(`^[a-f0-9]{64}$`)
	hexHashPattern   = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
	connectorFileIDQ = "file_id"
)

// downloadService 负责取票、直连连接器下载、流式校验与原子落盘。
type downloadService struct {
	cfg    *Config
	center *centerClient
	logger *Logger
}

func newDownloadService(cfg *Config, client *centerClient, logger *Logger) *downloadService {
	return &downloadService{cfg: cfg, center: client, logger: logger}
}

// ticketInfo 是校验并规范化后的取数票据（ticket 只保留在内存中，不写日志/结果/文件）。
type ticketInfo struct {
	Ticket       string
	ConnectorURL string
	FileHash     string
	ExpiresAt    time.Time
}

// fetchTicket 调用 POST /api/v1/files/fetch-ticket?file_id=<uuid> 并严格校验 Ticket。
func (d *downloadService) fetchTicket(ctx context.Context, call *callContext, fileID string) (*ticketInfo, *toolError) {
	q := url.Values{}
	q.Set("file_id", fileID)
	res, err := d.center.do(ctx, call.PAT, call.RequestID, "/api/v1/files/fetch-ticket", q, nil)
	if err != nil {
		return nil, toolFailureUnreachable(call.RequestID)
	}
	if res.ReqID != "" {
		call.RequestID = res.ReqID
	}
	if res.Status != http.StatusOK {
		te := toolFailureFromCenter(res, call.RequestID)
		call.RequestID = te.RequestID
		return nil, te
	}
	ticket, te := parseTicketResponse(res.Body, fileID, call.RequestID)
	if te != nil {
		call.RequestID = te.RequestID
		return nil, te
	}
	return ticket, nil
}

// parseTicketResponse 校验 Ticket schema 与 MCP 契约要求的安全字段。
func parseTicketResponse(raw []byte, fileID, rid string) (*ticketInfo, *toolError) {
	invalid := &toolError{Code: CodeCenterInvalidResponse, RequestID: rid}
	doc, err := decodeCenterObject(raw)
	if err != nil {
		return nil, invalid
	}
	if sv, ok := doc["schema_version"].(string); !ok || sv != "1" {
		return nil, invalid
	}
	ticket, ok := doc["ticket"].(string)
	if !ok || len(ticket) < 32 || len(ticket) > 512 {
		return nil, invalid
	}
	for _, r := range ticket {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return nil, invalid
		}
	}
	ticketFileID, ok := doc["file_id"].(string)
	if !ok {
		return nil, invalid
	}
	normID, valid := normalizeUUID(ticketFileID)
	if !valid || normID != fileID {
		return nil, invalid
	}
	fileHash, ok := doc["file_hash"].(string)
	if !ok || !fileHashPattern.MatchString(fileHash) {
		return nil, invalid
	}
	connectorURLRaw, ok := doc["connector_url"].(string)
	if !ok {
		return nil, invalid
	}
	connectorURL, err := normalizeConnectorURL(connectorURLRaw, fileID)
	if err != nil {
		return nil, invalid
	}
	expiresRaw, ok := doc["expires_at"].(string)
	if !ok {
		return nil, invalid
	}
	expiresAt, err := time.Parse(time.RFC3339Nano, expiresRaw)
	if err != nil {
		return nil, invalid
	}
	return &ticketInfo{Ticket: ticket, ConnectorURL: connectorURL, FileHash: fileHash, ExpiresAt: expiresAt}, nil
}

// normalizeConnectorURL 校验连接器取数地址并附带 file_id 查询参数。
// 要求：https://、有 host、无 userinfo/fragment、无既有 file_id 参数、长度 ≤2048/4096。
func normalizeConnectorURL(raw, fileID string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || len(s) > 2048 {
		return "", errors.New("invalid connector url length")
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(u.Scheme, "https") || u.Opaque != "" || u.Host == "" || u.Hostname() == "" {
		return "", errors.New("invalid connector url")
	}
	// 拒绝 userinfo 与任何 fragment（含空的尾部 #），避免拼接 file_id 时落入 fragment。
	if u.User != nil || u.Fragment != "" || u.RawFragment != "" || strings.Contains(s, "#") {
		return "", errors.New("invalid connector url")
	}
	query, qerr := url.ParseQuery(u.RawQuery)
	if qerr != nil {
		return "", errors.New("invalid connector url query")
	}
	if _, has := query[connectorFileIDQ]; has {
		return "", errors.New("connector url already contains file_id")
	}
	// 规范 scheme 大小写，保留原始 host/path/query 编码。
	base := s
	if idx := strings.Index(base, "://"); idx >= 0 {
		base = "https" + base[idx:]
	}
	if u.RawQuery != "" {
		base += "&"
	} else {
		base = strings.TrimSuffix(base, "?")
		base += "?"
	}
	base += connectorFileIDQ + "=" + fileID
	if len(base) > 4096 {
		return "", errors.New("connector url too long")
	}
	return base, nil
}

// toolFailureFromConnector 把连接器非预期响应映射为工具错误：合法 problem 透传，
// 其余为 mcp.connector_invalid_response。
func toolFailureFromConnector(res *centerHTTPResult, fallbackRID string) *toolError {
	if pi, ok := parseProblem(res); ok {
		return &toolError{Code: pi.Code, Message: safeProblemMessage(pi), RequestID: preferredRequestID(pi, res, fallbackRID)}
	}
	return &toolError{Code: CodeConnectorInvalidResponse, RequestID: preferredRequestID(nil, res, fallbackRID)}
}

// downloadAndStore 直连连接器下载：预检响应头 → 临时文件 → 流式 SHA-256 → 原子重命名。
// 任何失败路径都会关闭并删除临时文件，不覆盖既有目标。
func (d *downloadService) downloadAndStore(ctx context.Context, call *callContext, ticket *ticketInfo, fileID, projectID string, detail map[string]any, fileMeta map[string]any) (map[string]any, *toolError) {
	reqCtx, cancel := context.WithTimeout(ctx, downloadTotal)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, ticket.ConnectorURL, nil)
	if err != nil {
		return nil, &toolError{Code: CodeConnectorUnreachable, RequestID: call.RequestID}
	}
	// ticket 只出现在发往连接器的 Authorization 头；绝不发送 PAT。
	req.Header.Set("Authorization", "Bearer "+ticket.Ticket)
	req.Header.Set("Accept", "application/octet-stream")
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("X-Request-Id", call.RequestID)

	resp, err := d.center.connector.Do(req)
	if err != nil {
		return nil, &toolError{Code: CodeConnectorUnreachable, RequestID: call.RequestID}
	}
	defer resp.Body.Close()

	if h := strings.TrimSpace(resp.Header.Get("X-Request-Id")); validRequestID(h) {
		call.RequestID = h
	}
	rid := call.RequestID

	if resp.StatusCode != http.StatusOK {
		body, rerr := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes+1))
		if rerr != nil || len(body) > maxErrorBodyBytes {
			return nil, &toolError{Code: CodeConnectorInvalidResponse, RequestID: rid}
		}
		cres := &centerHTTPResult{Status: resp.StatusCode, Header: resp.Header, Body: body, ReqID: rid}
		if candidate := strings.TrimSpace(resp.Header.Get("X-Request-Id")); validRequestID(candidate) {
			cres.ReqID = candidate
		}
		te := toolFailureFromConnector(cres, rid)
		call.RequestID = te.RequestID
		return nil, te
	}

	// 200 响应头预检：Content-Type / Content-Encoding / Content-Length / 文件名 / 响应头 hash。
	ct := resp.Header.Get("Content-Type")
	mediaType, _, merr := mime.ParseMediaType(ct)
	if merr != nil || !strings.EqualFold(mediaType, "application/octet-stream") {
		return nil, &toolError{Code: CodeConnectorInvalidResponse, RequestID: rid}
	}
	if encs := resp.Header.Values("Content-Encoding"); len(encs) > 0 {
		for _, enc := range encs {
			if !strings.EqualFold(strings.TrimSpace(enc), "identity") {
				return nil, &toolError{Code: CodeConnectorInvalidResponse, RequestID: rid}
			}
		}
	}
	contentLength := resp.ContentLength
	if contentLength >= 0 && contentLength > d.cfg.MaxDownloadBytes {
		return nil, &toolError{Code: CodeDownloadTooLarge, RequestID: rid}
	}
	filename, ferr := resolveDownloadFilename(resp.Header.Get("Content-Disposition"), stringField(fileMeta, "path"), fileID)
	if ferr != nil {
		return nil, &toolError{Code: CodeDownloadPathInvalid, RequestID: rid}
	}
	// 响应头 hash 若存在必须合法且等于 ticket.file_hash；空值/重复头同样视为非法。
	if hdrValues := resp.Header.Values("X-Feedstock-Content-Hash"); len(hdrValues) > 0 {
		hdrHash := strings.TrimSpace(hdrValues[0])
		if len(hdrValues) != 1 || !hexHashPattern.MatchString(hdrHash) || !strings.EqualFold(hdrHash, ticket.FileHash) {
			return nil, &toolError{Code: CodeDownloadHashMismatch, RequestID: rid}
		}
	}

	// 防御性目标路径校验：必须是下载目录的直接子项。
	target := filepath.Join(d.cfg.DownloadDir, filename)
	if !isDirectChild(d.cfg.DownloadDir, target, filename) {
		return nil, &toolError{Code: CodeDownloadPathInvalid, RequestID: rid}
	}
	if te := checkReplaceableTarget(target, rid); te != nil {
		return nil, te
	}

	// 创建唯一临时文件（0600，O_EXCL）。
	tmpPath, tmpFile, te := createTempDownload(d.cfg.DownloadDir, rid)
	if te != nil {
		return nil, te
	}
	renamed := false
	defer func() {
		if tmpFile != nil {
			_ = tmpFile.Close()
		}
		if !renamed {
			if rerr := os.Remove(tmpPath); rerr != nil && !os.IsNotExist(rerr) {
				d.logger.warn("download_temp_cleanup_failed", "request_id", rid)
			}
		}
	}()

	// 流式写入 + SHA-256 + 字节上限。
	hasher := sha256.New()
	total := int64(0)
	buf := make([]byte, 32*1024)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if int64(n) > d.cfg.MaxDownloadBytes-total {
				return nil, &toolError{Code: CodeDownloadTooLarge, RequestID: rid}
			}
			total += int64(n)
			_, _ = hasher.Write(buf[:n])
			if _, werr := tmpFile.Write(buf[:n]); werr != nil {
				return nil, &toolError{Code: CodeDownloadWriteFailed, RequestID: rid}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return nil, &toolError{Code: CodeDownloadIncomplete, RequestID: rid}
		}
	}

	if contentLength >= 0 && total != contentLength {
		return nil, &toolError{Code: CodeDownloadIncomplete, RequestID: rid}
	}
	actualHash := hex.EncodeToString(hasher.Sum(nil))
	if actualHash != ticket.FileHash {
		return nil, &toolError{Code: CodeDownloadHashMismatch, RequestID: rid}
	}

	// 刷盘、确保 0600、关闭。
	if serr := tmpFile.Sync(); serr != nil {
		return nil, &toolError{Code: CodeDownloadWriteFailed, RequestID: rid}
	}
	if cerr := tmpFile.Chmod(0o600); cerr != nil {
		return nil, &toolError{Code: CodeDownloadWriteFailed, RequestID: rid}
	}
	if clerr := tmpFile.Close(); clerr != nil {
		tmpFile = nil
		return nil, &toolError{Code: CodeDownloadWriteFailed, RequestID: rid}
	}
	tmpFile = nil

	// 原子替换：再次确认目标可替换，再同目录重命名。
	if te := checkReplaceableTarget(target, rid); te != nil {
		return nil, te
	}
	if rerr := os.Rename(tmpPath, target); rerr != nil {
		return nil, &toolError{Code: CodeDownloadWriteFailed, RequestID: rid}
	}
	renamed = true

	owner, _ := detail["owner"].(map[string]any)
	return map[string]any{
		"schema_version":   "1",
		"request_id":       rid,
		"file_id":          fileID,
		"project_id":       projectID,
		"project_name":     detail["project_name"],
		"connector_id":     detail["connector_id"],
		"owner":            owner,
		"path":             fileMeta["path"],
		"content_hash":     actualHash,
		"bytes":            total,
		"filename":         filename,
		"saved_path":       target,
		"classification":   fileMeta["classification"],
		"discoverability":  fileMeta["discoverability"],
		"access_status":    fileMeta["access_status"],
		"updated_at":       fileMeta["updated_at"],
		"connector_online": detail["connector_online"],
	}, nil
}

func stringField(m map[string]any, key string) string {
	if s, ok := m[key].(string); ok {
		return s
	}
	return ""
}

// isDirectChild 校验 target 是 dir 的直接子项且 filename 不含路径分隔符。
func isDirectChild(dir, target, filename string) bool {
	if filename == "" || filename == "." || filename == ".." {
		return false
	}
	if strings.ContainsAny(filename, `/\`) {
		return false
	}
	if filepath.Base(target) != filename {
		return false
	}
	return filepath.Clean(filepath.Dir(target)) == filepath.Clean(dir)
}

// checkReplaceableTarget 要求既有目标必须是普通文件（不跟随符号链接）。
func checkReplaceableTarget(target, rid string) *toolError {
	info, err := os.Lstat(target)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return &toolError{Code: CodeDownloadWriteFailed, RequestID: rid}
	}
	if !info.Mode().IsRegular() {
		return &toolError{Code: CodeDownloadWriteFailed, RequestID: rid}
	}
	return nil
}

// createTempDownload 在下载目录内创建 0600 的唯一临时文件（.feedstock-tmp-<32hex>）。
func createTempDownload(dir, rid string) (string, *os.File, *toolError) {
	for attempt := 0; attempt < 8; attempt++ {
		name := downloadTempPrefix + randomHex32()
		path := filepath.Join(dir, name)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			if cerr := f.Chmod(0o600); cerr != nil {
				_ = f.Close()
				_ = os.Remove(path)
				return "", nil, &toolError{Code: CodeDownloadWriteFailed, RequestID: rid}
			}
			return path, f, nil
		}
		if os.IsExist(err) {
			continue
		}
		return "", nil, &toolError{Code: CodeDownloadWriteFailed, RequestID: rid}
	}
	return "", nil, &toolError{Code: CodeDownloadWriteFailed, RequestID: rid}
}

func randomHex32() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		seed := fmt.Sprintf("%d-%d", time.Now().UnixNano(), fallbackIDCounter.Add(1))
		sum := sha256.Sum256([]byte(seed))
		copy(b[:], sum[:16])
	}
	return hex.EncodeToString(b[:])
}
