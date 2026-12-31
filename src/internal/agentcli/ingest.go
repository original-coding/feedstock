package agentcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

const maxIngestResponseBytes = 1024 * 1024

const ingestTempWriteHint = "请检查工作根数据目录的写权限后重试。"

func (a *agent) runIngest(g globalOptions, args []string) int {
	workRoot, workRootSet := g.workRoot, g.workRootSet
	request := ""
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--help" || arg == "-h":
			fmt.Fprint(a.stdout, ingestHelp())
			return 0
		case arg == "--version":
			return a.printVersion()
		case arg == "--work-root" || strings.HasPrefix(arg, "--work-root="):
			value, next, fail := takeValue(args, i, "work-root", "ingest")
			if fail != nil {
				return a.fail(fail)
			}
			if fail := checkWorkRootArgument(value); fail != nil {
				return a.fail(fail)
			}
			if workRootSet {
				return a.fail(usageFailure("重复参数：--work-root", helpHint("ingest")))
			}
			workRoot = value
			workRootSet = true
			i = next
		case arg == "--request" || strings.HasPrefix(arg, "--request="):
			value, next, fail := takeValue(args, i, "request", "ingest")
			if fail != nil {
				return a.fail(fail)
			}
			request = value
			i = next
		case arg == "--":
			return a.fail(positionalFailure("ingest"))
		case strings.HasPrefix(arg, "-"):
			return a.fail(unknownParamFailure("ingest"))
		default:
			return a.fail(positionalFailure("ingest"))
		}
	}
	if request == "" {
		return a.fail(usageFailure("ingest 需要 --request <文件|->", helpHint("ingest")))
	}
	if !workRootSet || workRoot == "" {
		return a.fail(usageFailure("ingest 需要 --work-root <目录>", helpHint("ingest")))
	}
	// Read the request, then resolve the work root so preflight can hash-check
	// container /data-view paths against the host mapping. Invalid/missing work
	// root is an instance error (exit 2) and takes precedence over request
	// validation; with a valid work root, validation errors exit 1 before any
	// .ingest-tmp copy or connector call.
	raw, fail := readRequestSource(request, a.stdin)
	if fail != nil {
		return a.fail(fail)
	}
	loaded, fail := loadWorkRoot(workRoot)
	if fail != nil {
		return a.fail(fail)
	}
	a.redactor.addOwnSecrets(loaded)

	cwd, err := os.Getwd()
	if err != nil {
		cwd = ""
	}
	dataRoot := ""
	if loaded.Container {
		dataRoot = loaded.Dir
	}
	result, fail := runPreflight(raw, cwd, dataRoot, true)
	if fail != nil {
		return a.fail(fail)
	}
	if len(result.Errors) > 0 {
		a.printPreflightNotes(a.stderr, result.Notes)
		return a.printPreflightErrors(a.stderr, result.Errors)
	}
	return a.submitIngest(loaded, raw)
}

func (a *agent) submitIngest(loaded *WorkRoot, requestBody []byte) int {
	toSend := requestBody
	cleanup := func() {}
	if loaded.Container {
		prepared, taskCleanup, prepFail := prepareContainerIngest(loaded, requestBody)
		if prepFail != nil {
			return a.fail(prepFail)
		}
		if taskCleanup != nil {
			toSend = prepared
			cleanup = taskCleanup
		}
	}
	defer cleanup()

	client, err := newHTTPClient(loaded.CAPEM, ingestTimeout, ingestTimeout)
	if err != nil {
		return a.fail(instanceUnavailableFailure())
	}
	target := strings.TrimRight(loaded.Config.LocalAPIURL, "/") + "/v1/projects/ingest"
	requestID := generateRequestID()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, target, bytes.NewReader(toSend))
	if err != nil {
		return a.fail(instanceUnavailableFailure())
	}
	req.Header.Set("Authorization", "Bearer "+loaded.PAT)
	req.Header.Set("X-Feedstock-Connector-Token", loaded.Config.Credential)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Request-Id", requestID)
	req.ContentLength = int64(len(toSend))
	resp, err := client.Do(req)
	if err != nil {
		return a.fail(failureFromTransport("ingest", err, requestID))
	}
	defer resp.Body.Close()
	if rid := strings.TrimSpace(resp.Header.Get("X-Request-Id")); validRequestID(rid) {
		requestID = rid
	}
	body, err := readLimited(resp.Body, maxIngestResponseBytes)
	if err != nil {
		return a.fail(operationFailure("连接器返回了过大的接入响应", "请稍后重试；若持续失败，请交由运维处理。"))
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if len(body) == 0 || body[len(body)-1] != '\n' {
			body = append(body, '\n')
		}
		_, _ = a.stdout.Write(body)
		return 0
	}
	return a.fail(ingestResponseFailure(resp.StatusCode, resp.Header, body, requestID))
}

// ingestResponseFailure projects a non-2xx ingest response. Structured problem
// responses keep their business code/message; self-auth problems are projected
// to the generic instance-unavailable error; arbitrary bodies are never echoed.
func ingestResponseFailure(status int, header http.Header, body []byte, requestID string) *Failure {
	response := &centerResponse{Status: status, Header: header, Body: body, RequestID: requestID}
	if p := parseProblem(response); p != nil {
		return failureFromProblem(p, requestID, "ingest")
	}
	return &Failure{
		Message:   fmt.Sprintf("连接器拒绝了接入请求（HTTP %d）", status),
		NextStep:  "请检查接入请求与连接器状态后重试；若持续失败，请交由运维处理。",
		RequestID: requestID,
		Exit:      1,
	}
}

type containerPath struct {
	original string
	real     string
	kind     string
}

// prepareContainerIngest implements the container ingest copy semantics:
//   - only host regular readable source files named by local_disk_path are
//     copied into <work-root>/.ingest-tmp/<task>/ (dir 0700, files 0600);
//   - the request's local_disk_path values for those files are rewritten to
//     /data/.ingest-tmp/<task>/<name>; /data/... paths stay unchanged;
//   - the original request bytes are never modified; the task directory is
//     removed after the request completes (including on failure).
//
// It is only called when connector.json uses the container /data path view;
// standalone/Windows/demo instances never copy or rewrite.
func prepareContainerIngest(workRoot *WorkRoot, requestBody []byte) ([]byte, func(), *Failure) {
	var root map[string]any
	if err := json.Unmarshal(requestBody, &root); err != nil || root == nil {
		return nil, nil, usageFailure("接入请求 JSON 无效，无法解析本地源文件路径", "请检查请求文件是否为合法 JSON 后重试。")
	}
	files, _ := root["files"].([]any)
	if files == nil {
		return requestBody, nil, nil
	}
	seen := make(map[string]bool)
	cwd, err := os.Getwd()
	if err != nil {
		return nil, nil, usageFailure("无法确定当前工作目录", "请检查运行环境后重试。")
	}
	var paths []containerPath
	for _, item := range files {
		file, ok := item.(map[string]any)
		if !ok {
			continue
		}
		raw, ok := file["local_disk_path"].(string)
		if !ok || raw == "" || seen[raw] {
			continue
		}
		seen[raw] = true
		classified, fail := classifyContainerPath(cwd, raw)
		if fail != nil {
			return nil, nil, fail
		}
		paths = append(paths, *classified)
	}
	hasHost := false
	for _, p := range paths {
		if p.kind == "host" {
			hasHost = true
			break
		}
	}
	if !hasHost {
		return requestBody, nil, nil
	}

	rootDir := filepath.Join(workRoot.Dir, ".ingest-tmp")
	if info, err := os.Lstat(rootDir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return nil, nil, operationFailure("无法创建接入任务临时目录", ingestTempWriteHint)
		}
		// Only chmod when needed to avoid unnecessary metadata writes.
		if info.Mode().Perm() != 0o700 {
			if err := os.Chmod(rootDir, 0o700); err != nil {
				return nil, nil, operationFailure("无法设置接入任务临时目录权限", ingestTempWriteHint)
			}
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(rootDir, 0o700); err != nil {
			return nil, nil, operationFailure("无法创建接入任务临时目录", ingestTempWriteHint)
		}
	} else {
		return nil, nil, operationFailure("无法访问接入任务临时目录", ingestTempWriteHint)
	}
	taskDir, err := os.MkdirTemp(rootDir, "task.")
	if err != nil {
		return nil, nil, operationFailure("无法创建接入任务临时目录", ingestTempWriteHint)
	}
	cleanup := func() { _ = os.RemoveAll(taskDir) }
	cleanupOnError := true
	defer func() {
		if cleanupOnError {
			cleanup()
		}
	}()
	pidFile := filepath.Join(taskDir, ".owner-pid")
	if err := os.WriteFile(pidFile, []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o600); err != nil {
		return nil, nil, operationFailure("无法写入接入任务临时目录持有进程标记", ingestTempWriteHint)
	}

	// Ownership: non-root relies on the host user matching the container user;
	// root chowns task entries to the work-root directory owner. install.env is
	// never consulted.
	needChown, ownerUID, ownerGID, ownerErr := containerTaskOwnership(workRoot.Dir)
	if ownerErr != nil {
		return nil, nil, operationFailure("无法读取工作根归属", "请检查工作根数据目录权限后重试。")
	}
	if needChown {
		for _, target := range []string{rootDir, taskDir, pidFile} {
			if err := chownPath(target, ownerUID, ownerGID); err != nil {
				return nil, nil, operationFailure("无法设置接入任务临时目录归属", "请检查工作根数据目录权限后重试。")
			}
		}
	}

	taskID := filepath.Base(taskDir)
	pathMap := make(map[string]string)
	for i, p := range paths {
		if p.kind != "host" {
			continue
		}
		name := fmt.Sprintf("%04d-%s", i+1, sanitizeFileName(filepath.Base(p.real)))
		dest := filepath.Join(taskDir, name)
		if err := copyFile(p.real, dest); err != nil {
			return nil, nil, operationFailure("复制源文件失败："+safeDisplay(p.original), "请检查源文件权限、数据目录磁盘空间后重试。")
		}
		// copyFile creates the destination with mode 0600.
		if needChown {
			if err := chownPath(dest, ownerUID, ownerGID); err != nil {
				return nil, nil, operationFailure("无法设置复制文件归属", "请检查工作根数据目录权限后重试。")
			}
		}
		pathMap[p.original] = "/data/.ingest-tmp/" + taskID + "/" + name
	}
	for _, item := range files {
		file, ok := item.(map[string]any)
		if !ok {
			continue
		}
		raw, ok := file["local_disk_path"].(string)
		if !ok {
			continue
		}
		if mapped, exists := pathMap[raw]; exists {
			file["local_disk_path"] = mapped
		}
	}
	rewritten, err := json.Marshal(root)
	if err != nil {
		return nil, nil, operationFailure("无法改写接入请求", "请稍后重试。")
	}
	cleanupOnError = false
	return append(rewritten, '\n'), cleanup, nil
}

func classifyContainerPath(cwd, raw string) (*containerPath, *Failure) {
	display := safeDisplay(raw)
	if stringHasControl(raw) {
		return nil, usageFailure("本地源文件路径包含不允许的控制字符", "请改用不含控制字符的普通文件路径后重试。")
	}
	if raw == "/data" || strings.HasPrefix(raw, "/data/") {
		if !canonicalContainerPath(raw) {
			return nil, usageFailure("本地源文件路径必须是规范化路径（不能包含 .、..、// 或末尾 /）："+display, "请改写路径后重试。")
		}
		return &containerPath{original: raw, real: raw, kind: "data"}, nil
	}
	real := raw
	if !filepath.IsAbs(real) {
		real = filepath.Join(cwd, raw)
	}
	if !canonicalContainerPath(filepath.ToSlash(real)) {
		return nil, usageFailure("本地源文件路径必须是规范化路径（不能包含 .、..、// 或末尾 /）："+display, "请改写路径后重试。")
	}
	resolved, err := filepath.EvalSymlinks(real)
	if err != nil {
		return nil, operationFailure("接入请求引用的源文件不存在："+display, "请确认本地源文件是可读的普通文件后重试。")
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, operationFailure("接入请求引用的源文件不存在："+display, "请确认本地源文件是可读的普通文件后重试。")
	}
	if info.IsDir() {
		return nil, usageFailure("本地源文件路径指向目录，仅支持普通文件："+display, "请把本地源文件路径改为具体普通文件后重试。")
	}
	if !info.Mode().IsRegular() {
		return nil, usageFailure("本地源文件路径不是普通文件："+display, "请把本地源文件路径改为具体普通文件后重试。")
	}
	if f, err := os.Open(resolved); err != nil {
		return nil, operationFailure("接入请求引用的源文件不可读："+display, "请检查文件权限后重试。")
	} else {
		_ = f.Close()
	}
	return &containerPath{original: raw, real: resolved, kind: "host"}, nil
}

func canonicalContainerPath(value string) bool {
	if value == "/data" {
		return true
	}
	if strings.HasSuffix(value, "/") || strings.Contains(value, "//") {
		return false
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

func sanitizeFileName(name string) string {
	if name == "" {
		return "file"
	}
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if len(out) > 80 {
		out = out[:80]
	}
	if out == "" {
		return "file"
	}
	return out
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
