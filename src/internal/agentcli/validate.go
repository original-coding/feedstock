package agentcli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

// maxIngestRequestBytes caps both the ingest request and the offline preflight
// input. It is a variable so tests can exercise the limit cheaply.
var maxIngestRequestBytes int64 = 64 * 1024 * 1024

const (
	maxTextRunes      = 4096
	maxProjectName    = 200
	maxTagRunes       = 64
	maxTagsLocal      = 10
	preflightPathHint = "必须是相对 POSIX 路径（1..4096 码点、无前导/尾随 /、无空段或 ./.. 段、无 NUL）"
	topKeysAllowed    = "['files', 'project', 'schema_version']"
	projectKeysAllow  = "['name', 'summary', 'tags']"
	fileKeysAllowed   = "['classification', 'content_hash', 'local_disk_path', 'path', 'summary']"
)

// PreflightResult is the outcome of the offline ingest-request preflight. It
// mirrors the retired Python checker's notes/errors split: errors block ingest,
// notes are advisory and never block.
type PreflightResult struct {
	Errors    []string
	Notes     []string
	FileCount int
	// Unverified counts files whose local_disk_path used the container /data
	// view while no work root was supplied (offline validate cannot hash-check
	// them). They are reported as a non-blocking note, never silently passed.
	Unverified int
}

// readRequestSource reads a request file or stdin with a hard size limit.
// Returned failures never echo request content or paths.
func readRequestSource(request string, stdin io.Reader) ([]byte, *Failure) {
	if request == "-" {
		if stdin == nil {
			return nil, usageFailure("无法读取标准输入中的接入请求", "请通过标准输入提供接入请求 JSON 后重试。")
		}
		raw, err := readLimited(stdin, maxIngestRequestBytes)
		if err != nil {
			if errors.Is(err, errTooLarge) {
				return nil, usageFailure("接入请求过大（超过本机限制）", "请缩小接入请求后重试。")
			}
			return nil, usageFailure("无法读取标准输入中的接入请求", "请检查输入后重试。")
		}
		return raw, nil
	}
	file, err := os.Open(request)
	if err != nil {
		return nil, usageFailure("无法读取接入请求文件", "请检查请求文件路径与权限后重试。")
	}
	defer file.Close()
	raw, err := readLimited(file, maxIngestRequestBytes)
	if err != nil {
		if errors.Is(err, errTooLarge) {
			return nil, usageFailure("接入请求文件过大（超过本机限制）", "请缩小接入请求后重试。")
		}
		return nil, usageFailure("无法读取接入请求文件", "请检查请求文件路径与权限后重试。")
	}
	return raw, nil
}

// runPreflight ports the retired Python check_ingest_request.py rules to Go:
// raw-text business-credential scan before JSON parsing, then top-level,
// project, files, path, tag, classification and hash-consistency checks.
//
// It is strictly offline: it never calls the center or the local connector API.
// It also does not scan source file contents for credentials, and does not
// replace server-side decisions (ownership, project maximum classification,
// existing-path classification, discoverability, snapshot hash).
//
// Hash-check path resolution:
//   - relative local_disk_path values resolve against cwd (unchanged behavior);
//   - host absolute paths are used as-is;
//   - container /data-view paths are mapped to dataRoot/... when the caller
//     supplied a container-form work root (ingest always resolves its work root
//     first; validate maps when --work-root is a container-form work root);
//   - when no work root was supplied, /data-view paths are not guessed at: the
//     hash is left unverified with a non-blocking note instead of a false
//     "missing file" failure or a silent pass;
//   - a standalone work root does not map /data paths; they are treated as host
//     paths (missing/unreadable unless the host actually has that path).
//
// Any read/UTF-8/JSON error is a usage-class failure (exit 2); validation
// problems are returned in PreflightResult.Errors (exit 1 at the CLI).
func runPreflight(raw []byte, cwd, dataRoot string, workRootKnown bool) (*PreflightResult, *Failure) {
	if !utf8.Valid(raw) {
		return nil, usageFailure("接入请求不是有效 UTF-8，无法解析", "请以 UTF-8 编码保存接入请求后重试。")
	}
	result := &PreflightResult{}
	rawText := string(raw)
	// Credential shapes are scanned on raw text before JSON parsing so encoded
	// or oddly structured requests cannot hide them.
	scanSecrets(rawText, &result.Errors)

	var decoded any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&decoded); err != nil {
		return nil, usageFailure("无法解析接入请求 JSON", "请检查请求文件是否为合法 JSON 后重试。")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		// Reject trailing JSON values/garbage (Python json.loads rejects them).
		return nil, usageFailure("无法解析接入请求 JSON", "请检查请求文件是否为合法 JSON 后重试。")
	}
	request, ok := decoded.(map[string]any)
	if !ok {
		result.Errors = append(result.Errors, "顶层必须是 JSON 对象")
		return result, nil
	}
	// Top-level keys.
	var unknownTop []string
	for key := range request {
		if key != "schema_version" && key != "project" && key != "files" {
			unknownTop = append(unknownTop, key)
		}
	}
	sort.Strings(unknownTop)
	for _, key := range unknownTop {
		result.Errors = append(result.Errors, "顶层未知字段: "+safeDisplay(key)+"（只允许 "+topKeysAllowed+"）")
	}
	if schemaVersion, ok := request["schema_version"].(string); !ok || schemaVersion != "1" {
		result.Errors = append(result.Errors, `schema_version 必须是字符串 "1"`)
	}

	checkProject(request["project"], result)
	files := checkFiles(request["files"], result, cwd, dataRoot, workRootKnown)
	result.FileCount = len(files)
	return result, nil
}

func checkProject(raw any, result *PreflightResult) {
	project, ok := raw.(map[string]any)
	if !ok {
		result.Errors = append(result.Errors, "project 必须是对象")
		return
	}
	var unknown []string
	for key := range project {
		if key != "name" && key != "summary" && key != "tags" {
			unknown = append(unknown, key)
		}
	}
	sort.Strings(unknown)
	for _, key := range unknown {
		result.Errors = append(result.Errors, "project 未知字段: "+safeDisplay(key)+"（只允许 "+projectKeysAllow+"）")
	}
	if !validProjectName(project["name"]) {
		result.Errors = append(result.Errors, `project.name 必须是 1..200 码点、非 "."/".."、不含 "/" 或 NUL 的字符串`)
	}
	if !validText(project["summary"], maxTextRunes) {
		result.Errors = append(result.Errors, "project.summary 必须是 1..4096 码点且不含 NUL 的字符串")
	}
	tagsRaw, present := project["tags"]
	if !present {
		result.Errors = append(result.Errors, "project.tags 必须是数组")
		return
	}
	tags, ok := tagsRaw.([]any)
	if !ok {
		result.Errors = append(result.Errors, "project.tags 必须是数组")
		return
	}
	if len(tags) > maxTagsLocal {
		result.Errors = append(result.Errors, "project.tags 在本机接入接口最多 10 个（中心上限 128；本地接入以 10 为准）")
	}
	if len(tags) == 0 {
		result.Notes = append(result.Notes, "project.tags 为空：建议给出 2–8 个用户会输入的短别名，并同时写进摘要")
	}
	for index, tag := range tags {
		if !validTag(tag) {
			result.Errors = append(result.Errors, fmt.Sprintf("project.tags[%d] 必须是 1..64 码点且不含 NUL 的字符串", index))
		}
	}
}

func checkFiles(raw any, result *PreflightResult, cwd, dataRoot string, workRootKnown bool) []any {
	files, ok := raw.([]any)
	if !ok || len(files) == 0 {
		result.Errors = append(result.Errors, "files 必须是非空数组（空列表会被拒绝: ingest.empty_files）")
		return nil
	}
	seenPaths := make(map[string]int)
	for index, entryRaw := range files {
		label := fmt.Sprintf("files[%d]", index)
		entry, ok := entryRaw.(map[string]any)
		if !ok {
			result.Errors = append(result.Errors, label+" 必须是对象")
			continue
		}
		var unknown []string
		for key := range entry {
			switch key {
			case "path", "local_disk_path", "summary", "content_hash", "classification":
			default:
				unknown = append(unknown, key)
			}
		}
		sort.Strings(unknown)
		for _, key := range unknown {
			result.Errors = append(result.Errors, label+" 未知字段: "+safeDisplay(key)+"（只允许 "+fileKeysAllowed+"）")
		}

		pathValue, _ := entry["path"].(string)
		pathOK := validPath(entry["path"])
		if !pathOK {
			result.Errors = append(result.Errors, label+".path "+preflightPathHint)
		} else if first, dup := seenPaths[pathValue]; dup {
			result.Errors = append(result.Errors, fmt.Sprintf("%s.path 与 files[%d] 重复: %s", label, first, safeDisplay(pathValue)))
		} else {
			seenPaths[pathValue] = index
		}

		localRaw, localIsString := entry["local_disk_path"].(string)
		localValid := localIsString && validStringLength(localRaw, maxTextRunes)
		if !localValid {
			result.Errors = append(result.Errors, label+".local_disk_path 必须是 1..4096 码点的字符串")
		}
		if !validText(entry["summary"], maxTextRunes) {
			result.Errors = append(result.Errors, label+".summary 必须是 1..4096 码点且不含 NUL 的字符串")
		}

		digestRaw, digestIsString := entry["content_hash"].(string)
		digestOK := digestIsString && isLowerSHA256Hex(digestRaw)
		if !digestOK {
			result.Errors = append(result.Errors, label+".content_hash 必须是 64 位小写十六进制 SHA-256")
		}

		if clsRaw, present := entry["classification"]; present {
			cls, _ := clsRaw.(string)
			if cls != "L1" && cls != "L2" {
				result.Errors = append(result.Errors, label+".classification 只允许 L1/L2（L3/L4 等会被拒绝）")
			}
		} else {
			result.Notes = append(result.Notes, label+" 未指定 classification：新路径默认 L2；已有路径沿用原密级")
		}

		// Hash consistency: relative paths resolve against cwd; container
		// /data-view paths map to the container-form work root when available.
		if localValid && localRaw != "" && digestOK {
			checkLocalHash(label, localRaw, digestRaw, result, cwd, dataRoot, workRootKnown)
		}
	}
	return files
}

// checkLocalHash verifies content_hash against the local source file, applying
// container /data mapping only when a container-form work root is available.
func checkLocalHash(label, localRaw, digestRaw string, result *PreflightResult, cwd, dataRoot string, workRootKnown bool) {
	containerPath := isContainerDataPath(localRaw)
	resolved := localRaw
	if containerPath {
		if dataRoot != "" {
			mapped, err := mapContainerDataPath(dataRoot, localRaw)
			if err != nil {
				result.Errors = append(result.Errors, label+".local_disk_path 不存在或不可读: "+safeDisplay(localRaw))
				return
			}
			resolved = mapped
		} else if !workRootKnown {
			// No work root supplied: do not guess or silently pass. Report a
			// non-blocking note so the caller can re-run with --work-root.
			result.Unverified++
			result.Notes = append(result.Notes, label+".local_disk_path 使用容器视图路径；未提供 --work-root，无法在离线预检中核对 content_hash（接入时会核对；建议使用与 ingest 相同的工作根重新 validate）")
			return
		}
		// Standalone work root: /data paths are not mapped; treat them as host
		// paths below (missing/unreadable unless present on the host).
	}
	actual, err := sha256OfLocalFile(resolved, cwd)
	if err != nil {
		result.Errors = append(result.Errors, label+".local_disk_path 不存在或不可读: "+safeDisplay(localRaw))
		return
	}
	if actual != digestRaw {
		result.Errors = append(result.Errors, fmt.Sprintf("%s.content_hash 与本地文件不符（实际 %s）", label, actual))
	}
}

func sha256OfLocalFile(path, cwd string) (string, error) {
	resolved := path
	if !filepath.IsAbs(resolved) {
		if cwd == "" {
			return "", errors.New("cwd unavailable")
		}
		resolved = filepath.Join(cwd, resolved)
	}
	file, err := os.Open(resolved)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hasher := sha256.New()
	if _, err := io.Copy(hasher, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func validStringLength(value string, max int) bool {
	count := utf8.RuneCountInString(value)
	return count >= 1 && count <= max
}

func validProjectName(raw any) bool {
	value, ok := raw.(string)
	if !ok || !validStringLength(value, maxProjectName) || value == "." || value == ".." {
		return false
	}
	return !strings.ContainsAny(value, "/\x00")
}

func validPath(raw any) bool {
	value, ok := raw.(string)
	if !ok || !validStringLength(value, maxTextRunes) || strings.ContainsRune(value, 0) {
		return false
	}
	if strings.HasPrefix(value, "/") || strings.HasSuffix(value, "/") {
		return false
	}
	for _, segment := range strings.Split(value, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

func validText(raw any, max int) bool {
	value, ok := raw.(string)
	if !ok || !validStringLength(value, max) {
		return false
	}
	return !strings.ContainsRune(value, 0)
}

func validTag(raw any) bool {
	value, ok := raw.(string)
	if !ok || !validStringLength(value, maxTagRunes) {
		return false
	}
	return !strings.ContainsRune(value, 0)
}

func isLowerSHA256Hex(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, r := range value {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')) {
			return false
		}
	}
	return true
}

// preflightOKOutput is the human-readable success message of `validate`. It
// intentionally avoids naming the instance's own credentials or CA and keeps
// the server-side checks that preflight cannot perform.
func preflightOKOutput(result *PreflightResult) string {
	const tip = "[提示] 仍需确认：当前账户归属与权限、连接器在线、已有路径密级未变、新文件密级不超过项目最高密级、discoverability 计划。\n"
	if result.Unverified > 0 {
		verified := result.FileCount - result.Unverified
		if verified < 0 {
			verified = 0
		}
		return fmt.Sprintf("[OK] 结构与字段约束通过；%d 个文件中 %d 个的 content_hash 已与本地文件核对，%d 个容器视图路径因未提供工作根未离线核对（接入时会核对）。\n%s",
			result.FileCount, verified, result.Unverified, tip)
	}
	return fmt.Sprintf("[OK] 结构与字段约束通过；%d 个文件的 content_hash 与本地文件一致。\n%s", result.FileCount, tip)
}

// printPreflightNotes writes advisory notes (never blocking).
func (a *agent) printPreflightNotes(w io.Writer, notes []string) {
	for _, note := range notes {
		_, _ = fmt.Fprintf(w, "[INFO] %s\n", a.redactor.scrub(note))
	}
}

// printPreflightErrors writes the error list and returns exit code 1.
func (a *agent) printPreflightErrors(w io.Writer, errs []string) int {
	_, _ = fmt.Fprintf(w, "[FAIL] %d 个问题:\n", len(errs))
	for _, msg := range errs {
		_, _ = fmt.Fprintf(w, "  - %s\n", a.redactor.scrub(msg))
	}
	return 1
}
