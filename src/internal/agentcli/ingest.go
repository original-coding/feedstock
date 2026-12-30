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
	"runtime"
	"strconv"
	"strings"
)

const (
	maxIngestRequestBytes  = 64 * 1024 * 1024
	maxIngestResponseBytes = 1024 * 1024
)

const ingestHelp = `用法:
  feedstock-connector-ingest --request <文件|-> [--home <安装目录>]
  feedstock-connector-ingest --config <connector.json> --request <文件|-> [--pat <令牌> | --pat-file <文件>]

读取连接器部署配置与数据源账户 PAT，把接入请求提交给本机连接器。请求文件为 ingest-request JSON；
--request - 从标准输入读取。成功时 stdout 输出接入结果 JSON，失败时 stderr 输出连接器错误。

选项:
  --request <文件|->   接入请求 JSON（必填）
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
  - 只读取部署配置、PAT 与请求源文件；不读取或修改其他连接器数据。
  - 已安装容器实例下接入允许把源文件复制到 <data>/.ingest-tmp/<任务>/ 后提交；该写入是接入流程的正常步骤，需要该目录写权限。
    未安装直跑模式不做容器路径映射或复制。
  - 不提供跳过 TLS 校验、重试或并发参数；不包含任何运维命令。
  - 需要连接器正在运行；不可用时请交由运维处理。
`

type ingestOptions struct {
	home       string
	homeSet    bool
	config     string
	configSet  bool
	pat        string
	patSet     bool
	patFile    string
	patFileSet bool
	request    string
	help       bool
	version    bool
}

func parseIngestArgs(args []string) (*ingestOptions, *Failure) {
	opts := &ingestOptions{}
	literal := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !literal && arg == "--" {
			literal = true
			continue
		}
		switch {
		case arg == "--help" || arg == "-h":
			opts.help = true
		case arg == "--version":
			opts.version = true
		case arg == "--home":
			if literal {
				return nil, usageFailure("ingest 未知参数："+arg, "运行 feedstock-connector-ingest --help 查看用法。")
			}
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "--") || args[i+1] == "" {
				return nil, usageFailure("--home 需要一个安装目录参数", "运行 feedstock-connector-ingest --help 查看用法。")
			}
			opts.home = args[i+1]
			opts.homeSet = true
			i++
		case strings.HasPrefix(arg, "--home="):
			if literal {
				return nil, usageFailure("ingest 未知参数："+arg, "运行 feedstock-connector-ingest --help 查看用法。")
			}
			opts.home = strings.TrimPrefix(arg, "--home=")
			if opts.home == "" {
				return nil, usageFailure("--home 不能为空", "运行 feedstock-connector-ingest --help 查看用法。")
			}
			opts.homeSet = true
		case arg == "--config" || strings.HasPrefix(arg, "--config="):
			if literal {
				return nil, usageFailure("ingest 未知参数："+arg, "运行 feedstock-connector-ingest --help 查看用法。")
			}
			value, next, fail := takeIngestValue(args, i, "config")
			if fail != nil {
				return nil, fail
			}
			opts.config = value
			opts.configSet = true
			i = next
		case arg == "--pat" || strings.HasPrefix(arg, "--pat="):
			if literal {
				return nil, usageFailure("ingest 未知参数："+arg, "运行 feedstock-connector-ingest --help 查看用法。")
			}
			value, next, fail := takeIngestValue(args, i, "pat")
			if fail != nil {
				return nil, fail
			}
			opts.pat = value
			opts.patSet = true
			i = next
		case arg == "--pat-file" || strings.HasPrefix(arg, "--pat-file="):
			if literal {
				return nil, usageFailure("ingest 未知参数："+arg, "运行 feedstock-connector-ingest --help 查看用法。")
			}
			value, next, fail := takeIngestValue(args, i, "pat-file")
			if fail != nil {
				return nil, fail
			}
			opts.patFile = value
			opts.patFileSet = true
			i = next
		case arg == "--request" || strings.HasPrefix(arg, "--request="):
			value, next, fail := takeIngestValue(args, i, "request")
			if fail != nil {
				return nil, fail
			}
			opts.request = value
			i = next
		case strings.HasPrefix(arg, "-"):
			return nil, usageFailure("ingest 未知参数："+arg, "运行 feedstock-connector-ingest --help 查看用法。")
		default:
			return nil, usageFailure("ingest 不接受位置参数："+arg, "运行 feedstock-connector-ingest --help 查看用法。")
		}
	}
	if fail := validateModeFlags("ingest", opts.configSet, opts.homeSet, opts.patSet, opts.patFileSet); fail != nil {
		return nil, fail
	}
	return opts, nil
}

func takeIngestValue(args []string, index int, flag string) (string, int, *Failure) {
	arg := args[index]
	if eq := strings.Index(arg, "="); eq >= 0 {
		value := arg[eq+1:]
		if value == "" {
			return "", index, usageFailure("--"+flag+" 需要一个非空值", "运行 feedstock-connector-ingest --help 查看用法。")
		}
		return value, index, nil
	}
	if index+1 >= len(args) || strings.HasPrefix(args[index+1], "--") {
		return "", index, usageFailure("--"+flag+" 需要一个值", "运行 feedstock-connector-ingest --help 查看用法。")
	}
	return args[index+1], index + 1, nil
}

func RunIngest(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	opts, fail := parseIngestArgs(args)
	if fail != nil {
		return printFailure(stderr, fail)
	}
	if opts.help {
		fmt.Fprint(stdout, ingestHelp)
		return 0
	}
	if opts.version {
		fmt.Fprintf(stdout, "feedstock-connector-ingest %s\n", Version)
		return 0
	}
	if opts.request == "" {
		return printFailure(stderr, usageFailure("ingest 需要 --request <文件|->", "运行 feedstock-connector-ingest --help 查看用法。"))
	}

	var (
		loaded *LoadedConfig
		inst   *Instance
		err    error
	)
	if opts.configSet {
		loaded, err = loadDirectConnectorConfig(opts.config)
		if err != nil {
			return printFailure(stderr, err)
		}
		pat, fail := resolveDirectPAT(directPATOptions{pat: opts.pat, patSet: opts.patSet, patFile: opts.patFile, patFileSet: opts.patFileSet}, "ingest")
		if fail != nil {
			return printFailure(stderr, fail)
		}
		loaded.PAT = pat
	} else {
		inst, err = ResolveInstance(opts.home, opts.homeSet)
		if err != nil {
			return printFailure(stderr, err)
		}
		loaded, err = loadConnectorConfig(inst)
		if err != nil {
			return printFailure(stderr, err)
		}
	}

	var requestBody []byte
	if opts.request == "-" {
		requestBody, err = readLimited(stdin, maxIngestRequestBytes)
		if err != nil {
			return printFailure(stderr, operationFailure("无法读取标准输入中的接入请求", "请检查输入后重试。"))
		}
	} else {
		requestPath := opts.request
		if !filepath.IsAbs(requestPath) {
			requestPath, err = filepath.Abs(requestPath)
			if err != nil {
				return printFailure(stderr, usageFailure("无法解析接入请求路径："+opts.request, "请检查路径后重试。"))
			}
		}
		requestBody, err = os.ReadFile(requestPath)
		if err != nil {
			return printFailure(stderr, operationFailure("接入请求文件不存在或不可读："+opts.request, "请检查路径与文件权限后重试。"))
		}
		if int64(len(requestBody)) > maxIngestRequestBytes {
			return printFailure(stderr, usageFailure("接入请求文件过大", "请检查请求文件后重试。"))
		}
	}

	toSend := requestBody
	cleanup := func() {}
	if inst != nil && inst.Kind == "container" {
		prepared, taskCleanup, fail := prepareContainerIngest(inst, requestBody)
		if fail != nil {
			return printFailure(stderr, fail)
		}
		if taskCleanup != nil {
			toSend = prepared
			cleanup = taskCleanup
		}
	}
	defer cleanup()

	client, err := newHTTPClient(loaded.CAPEM, ingestTimeout, ingestTimeout)
	if err != nil {
		return printFailure(stderr, usageFailure("连接器 CA 配置无效；请交由运维处理。", "请交由运维处理。"))
	}
	target := strings.TrimRight(loaded.Config.LocalAPIURL, "/") + "/v1/projects/ingest"
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, target, bytes.NewReader(toSend))
	if err != nil {
		return printFailure(stderr, usageFailure("连接器本机 API 地址无效；请交由运维处理。", "请交由运维处理。"))
	}
	req.Header.Set("Authorization", "Bearer "+loaded.PAT)
	req.Header.Set("X-Feedstock-Connector-Token", loaded.Config.Credential)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.ContentLength = int64(len(toSend))
	resp, err := client.Do(req)
	if err != nil {
		return printFailure(stderr, failureFromTransport("ingest", err, ""))
	}
	defer resp.Body.Close()
	body, err := readLimited(resp.Body, maxIngestResponseBytes)
	if err != nil {
		return printFailure(stderr, operationFailure("连接器返回了过大的接入响应", "请稍后重试；若持续失败，请交由运维处理。"))
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		if len(body) == 0 || body[len(body)-1] != '\n' {
			body = append(body, '\n')
		}
		_, _ = stdout.Write(body)
		return 0
	}
	trimmed := strings.TrimSpace(string(body))
	if trimmed != "" && len(trimmed) <= 4096 {
		fmt.Fprintln(stderr, trimmed)
	} else {
		fmt.Fprintf(stderr, "错误：连接器拒绝了接入请求（HTTP %d）\n", resp.StatusCode)
	}
	return 1
}

type containerPath struct {
	original string
	real     string
	kind     string
}

const ingestTempWriteHint = "请检查该目录的写权限。"

func prepareContainerIngest(inst *Instance, requestBody []byte) ([]byte, func(), *Failure) {
	var root map[string]any
	if err := json.Unmarshal(requestBody, &root); err != nil || root == nil {
		return nil, nil, usageFailure("接入请求 JSON 无效，无法解析 local_disk_path", "请检查请求文件是否为合法 JSON 后重试。")
	}
	files, _ := root["files"].([]any)
	if files == nil {
		return requestBody, nil, nil
	}
	seen := make(map[string]bool)
	order := make([]string, 0)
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
		order = append(order, raw)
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

	rootDir := filepath.Join(inst.DataDir, ".ingest-tmp")
	if info, err := os.Lstat(rootDir); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return nil, nil, operationFailure("无法创建接入任务临时目录："+rootDir, ingestTempWriteHint)
		}
		// 目录已是 0700 时不再 chmod，避免不必要的元数据写入阻断接入。
		if info.Mode().Perm() != 0o700 {
			if err := os.Chmod(rootDir, 0o700); err != nil {
				return nil, nil, operationFailure("无法设置接入任务临时目录权限："+rootDir, ingestTempWriteHint)
			}
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(rootDir, 0o700); err != nil {
			return nil, nil, operationFailure("无法创建接入任务临时目录："+rootDir, ingestTempWriteHint)
		}
	} else {
		return nil, nil, operationFailure("无法访问接入任务临时目录："+rootDir, ingestTempWriteHint)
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
	// os.MkdirTemp 已按 0700 创建任务目录，无需再次 chmod。
	pidFile := filepath.Join(taskDir, ".owner-pid")
	if err := os.WriteFile(pidFile, []byte(fmt.Sprintf("%d\n", os.Getpid())), 0o600); err != nil {
		return nil, nil, operationFailure("无法写入接入任务临时目录持有进程标记", ingestTempWriteHint)
	}
	needChown, ownerUID, ownerGID := containerTaskOwnership(inst)
	if needChown {
		if err := os.Chown(rootDir, ownerUID, ownerGID); err != nil {
			return nil, nil, operationFailure("无法设置接入任务临时目录归属", ingestTempWriteHint)
		}
		if err := os.Chown(taskDir, ownerUID, ownerGID); err != nil {
			return nil, nil, operationFailure("无法设置接入任务临时目录归属", ingestTempWriteHint)
		}
		if err := os.Chown(pidFile, ownerUID, ownerGID); err != nil {
			return nil, nil, operationFailure("无法设置接入任务临时目录归属", ingestTempWriteHint)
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
			return nil, nil, operationFailure("复制源文件失败："+p.original, "请检查源文件权限、数据目录磁盘空间后重试。")
		}
		// copyFile 以 0600 创建目标文件，无需再次 chmod。
		if needChown {
			if err := os.Chown(dest, ownerUID, ownerGID); err != nil {
				return nil, nil, operationFailure("无法设置复制文件归属："+name, ingestTempWriteHint)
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
	if stringHasControl(raw) {
		return nil, usageFailure("local_disk_path 包含不允许的控制字符", "请改用不含控制字符的普通文件路径后重试。")
	}
	if raw == "/data" || strings.HasPrefix(raw, "/data/") {
		if !canonicalContainerPath(raw) {
			return nil, usageFailure("local_disk_path 必须是规范化路径（不能包含 .、..、// 或末尾 /）："+raw, "请改写路径后重试。")
		}
		return &containerPath{original: raw, real: raw, kind: "data"}, nil
	}
	real := raw
	if !filepath.IsAbs(real) {
		real = filepath.Join(cwd, raw)
	}
	if !canonicalContainerPath(filepath.ToSlash(real)) {
		return nil, usageFailure("local_disk_path 必须是规范化路径（不能包含 .、..、// 或末尾 /）："+raw, "请改写路径后重试。")
	}
	resolved, err := filepath.EvalSymlinks(real)
	if err != nil {
		return nil, operationFailure("接入请求引用的源文件不存在："+raw, "请确认 local_disk_path 是可读的普通文件后重试。")
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, operationFailure("接入请求引用的源文件不存在："+raw, "请确认 local_disk_path 是可读的普通文件后重试。")
	}
	if info.IsDir() {
		return nil, usageFailure("local_disk_path 指向目录，仅支持普通文件："+raw, "请把 local_disk_path 改为具体普通文件路径后重试。")
	}
	if !info.Mode().IsRegular() {
		return nil, usageFailure("local_disk_path 不是普通文件："+raw, "请把 local_disk_path 改为具体普通文件路径后重试。")
	}
	if f, err := os.Open(resolved); err != nil {
		return nil, operationFailure("接入请求引用的源文件不可读："+raw, "请检查文件权限后重试。")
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

func containerTaskOwnership(inst *Instance) (bool, int, int) {
	if runtime.GOOS == "windows" {
		return false, 0, 0
	}
	hostUID := inst.Env["HOST_UID"]
	if hostUID == "" {
		hostUID = strconv.Itoa(os.Getuid())
	}
	connectorUID := inst.Env["CONNECTOR_UID"]
	if hostUID != "0" || connectorUID == "" || connectorUID == "0" {
		return false, 0, 0
	}
	hostGID := inst.Env["HOST_GID"]
	if hostGID == "" {
		hostGID = connectorUID
	}
	uid, err1 := strconv.Atoi(connectorUID)
	gid, err2 := strconv.Atoi(hostGID)
	if err1 != nil || err2 != nil {
		return false, 0, 0
	}
	return true, uid, gid
}
