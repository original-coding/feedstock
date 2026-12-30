package setup

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/original-coding/feedstock/src/internal/connector/config"
)

const caHelp = `feedstock-connector ca — 获取/导出/信任部署 CA（宿主侧执行；不要求连接器运行）

用法: feedstock-connector ca download [--out <文件>] [--force] [--json]
      feedstock-connector ca trust [--yes] [--json]
      feedstock-connector ca --help

说明:
  - 要求当前实例已完成 setup（全局 CLI 可用 --home <安装目录> 临时选择实例）。
  - CA 来源：优先实例 <data>/secrets/ca.crt；本地缺失时从实例配置中心 GET /api/v1/ca 获取，并用实例 CA
    或系统信任校验 TLS；校验响应头 X-Feedstock-CA-SHA256 与证书 SHA-256 指纹一致后才使用。
    ca trust 从中心获取时会保存稳定副本到 <data>/deployment-ca.crt（不覆盖 secrets/ca.crt），
    失败/拒绝/非 TTY 时的手工命令与 JSON ca_file 指向该持久路径，进程退出后仍可使用。
  - 容器/独立包均在宿主侧执行（不进入容器运行）；不修改实例 CA 或连接器配置。
  - 不打印 PAT、连接器凭据、私钥或证书内容。

ca download:
  导出部署 CA 到本机文件；不修改系统信任、不修改实例 <data>/secrets/ca.crt。
  --out <文件>   精确目标路径；默认当前目录 feedstock-deployment-ca.crt；父目录自动创建。
  --force        目标已存在时覆盖（原子替换；目标为符号链接时替换链接本身，不写穿）。
  --json         输出 JSON（stdout 仅 JSON）：ca_file、sha256、source（instance|center）、bytes。

ca trust:
  先检查系统是否已信任；已信任输出 already_trusted 并退出 0（不提示、不修改）。
  未信任时交互确认（默认是，空回车=是）；--yes 跳过确认；EOF/读取失败按取消处理（退出 1，不安装）；
  标准输入非 TTY 且未传 --yes 时不等待输入，退出 2 并提示加 --yes。
  --yes 下 Linux 非 root 以 sudo -n 免密尝试，失败给出手工命令并退出 1；交互 TTY 允许 sudo 提示密码。
  安装后复检；支持 Debian/Ubuntu、RHEL/Fedora、SUSE、Arch、Alpine（锚文件 feedstock-connector-ca.crt）；
  不修改浏览器独立 NSS 信任库（浏览器可能需重启或单独信任）。
  --yes          非交互安装（跳过确认）
  --json         输出 JSON（stdout 仅 JSON）：ca_file、ca_fingerprint、platform、trusted（布尔）、
                 action（already_trusted|installed|failed）、store、manual_command（失败时为命令，否则 null）、message。

退出码:
  0  download 成功 / 已受信任 / 安装并复检成功
  1  ca download 目标已存在（未加 --force）、目标不可写，或 ca trust 安装/复检失败（含交互拒绝）
  2  用法错误、实例未配置、CA 不可用（本地与中心均不可用）、非 TTY 未加 --yes

示例:
  feedstock-connector ca download
  feedstock-connector ca download --out ./certs/deployment-ca.crt --force
  feedstock-connector ca download --json
  feedstock-connector ca trust
  feedstock-connector ca trust --yes
  feedstock-connector ca trust --yes --json
  feedstock-connector --home /opt/feedstock-connector ca trust --yes

下一步:
  安装后浏览器/HTTPS 客户端信任部署 CA；MCP 走本地 HTTP 回环，无需 CA。
  导出文件后可按组织流程分发到其他主机，在目标主机运行 feedstock-connector ca trust 或手动导入。
`

// RunCA executes `feedstock-connector ca ...` (args after `ca`). It supports the
// host-side `download` and `trust` subcommands and shares the Option system with Run.
func RunCA(args []string, opts ...Option) int {
	o := &runOptions{}
	o.resolveOptions(opts)
	if o.ctx == nil {
		o.ctx = context.Background()
	}
	return runCA(o, args)
}

func runCA(o *runOptions, args []string) int {
	if len(args) == 0 {
		return caUsage(o, "ca 需要子命令 download 或 trust", "示例: feedstock-connector ca download --out ./feedstock-deployment-ca.crt | feedstock-connector ca trust --yes")
	}
	switch args[0] {
	case "--help", "-h", "help":
		o.stdoutf("%s", caHelp)
		return 0
	case "download":
		return runCADownload(o, args[1:])
	case "trust":
		return runCATrust(o, args[1:])
	default:
		return caUsage(o, fmt.Sprintf("ca 未知子命令：%s", args[0]), "示例: feedstock-connector ca download [--out <文件>] [--force] [--json] | feedstock-connector ca trust [--yes] [--json]")
	}
}

func caUsage(o *runOptions, message, nextStep string) int {
	o.stderrf("错误：%s\n", message)
	if nextStep == "" {
		nextStep = "运行 feedstock-connector ca --help 查看用法。"
	}
	o.stderrf("下一步：%s\n", nextStep)
	return 2
}

func caDie(o *runOptions, message, nextStep string) int {
	o.stderrf("错误：%s\n", message)
	if nextStep == "" {
		nextStep = "请检查后重试。"
	}
	o.stderrf("下一步：%s\n", nextStep)
	return 1
}

// caLease is the CA material acquired for download/trust.
type caLease struct {
	source      string // instance | center
	caFile      string // instance CA file path (for source=instance); center CA is persisted when needed
	raw         []byte
	fingerprint string
	centerURL   string
}

func (o *runOptions) caDataDir() string {
	cwd := o.cwd
	if abs, err := filepath.Abs(cwd); err == nil {
		cwd = abs
	}
	if o.dataDir != "" {
		return resolveFrom(cwd, o.dataDir)
	}
	if home, ok := o.envLookup("FEEDSTOCK_CONNECTOR_HOME"); ok {
		candidate := resolveFrom(cwd, home)
		if _, err := os.Stat(filepath.Join(candidate, "connector.json")); err == nil {
			return candidate
		}
		return filepath.Join(candidate, "data")
	}
	return cwd
}

// resolveInstanceConfigPath maps a connector.json path to a host path for
// host-side CA commands. Container installs write the /data view into
// connector.json, so /data/... must be resolved against the host dataDir;
// relative paths resolve against dataDir; other absolute paths are kept.
// Paths escaping dataDir are rejected.
func resolveInstanceConfigPath(dataDir, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	within := func(host string) (string, error) {
		check, err := filepath.Rel(dataDir, host)
		if err != nil || check == ".." || strings.HasPrefix(check, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("连接器部署配置包含越界的数据目录路径：%s", raw)
		}
		return filepath.Clean(host), nil
	}
	if raw == "/data" || strings.HasPrefix(raw, "/data/") {
		rel := strings.TrimPrefix(raw, "/data")
		rel = strings.TrimPrefix(rel, "/")
		return within(filepath.Join(dataDir, filepath.FromSlash(rel)))
	}
	if filepath.IsAbs(raw) {
		return filepath.Clean(raw), nil
	}
	return within(filepath.Join(dataDir, filepath.FromSlash(raw)))
}

// acquireInstanceCA returns the deployment CA for an instance: the local
// <data>/secrets/ca.crt when present, otherwise fetched from the instance center
// over verified TLS and checked against X-Feedstock-CA-SHA256.
func acquireInstanceCA(o *runOptions, dataDir string) (*caLease, error) {
	configPath := filepath.Join(dataDir, "connector.json")
	if _, err := os.Stat(configPath); err != nil {
		return nil, setupErrorf(2, "实例尚未完成 setup（缺少 %s）；请先运行 feedstock-connector setup，或检查实例选择", configPath)
	}
	cfg, cfgErr := config.Load(configPath)
	if cfgErr != nil {
		return nil, setupErrorf(2, "实例尚未完成 setup 或配置无效：%s；请重新运行 feedstock-connector setup", cfgErr.Error())
	}
	localCA := filepath.Join(dataDir, "secrets", "ca.crt")
	if _, lstatErr := os.Lstat(localCA); lstatErr == nil {
		info, statErr := os.Stat(localCA)
		if statErr != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return nil, setupErrorf(2, "本地 CA 文件不可读或为空：%s；请检查 data/secrets/ca.crt，或重新运行 feedstock-connector setup。", localCA)
		}
		raw, readErr := os.ReadFile(localCA)
		if readErr != nil || len(raw) == 0 {
			return nil, setupErrorf(2, "本地 CA 文件不可读或为空：%s；请检查 data/secrets/ca.crt，或重新运行 feedstock-connector setup。", localCA)
		}
		if bytes.Contains(raw, []byte("PRIVATE KEY")) {
			return nil, setupErrorf(2, "本地 CA 文件包含私钥标记；拒绝处理：%s；请只放入部署 CA 证书（PEM）；私钥不应位于 ca.crt。", localCA)
		}
		chain, parseErr := parseCABundle(string(raw))
		if parseErr != nil {
			return nil, setupErrorf(2, "本地 CA 文件无效（无法解析部署 CA 证书）：%s；请重新运行 feedstock-connector setup 或放入有效的部署 CA。", localCA)
		}
		return &caLease{source: "instance", caFile: localCA, raw: raw, fingerprint: chain.fingerprint, centerURL: cfg.CenterURL}, nil
	}

	center := strings.TrimRight(strings.TrimSpace(cfg.CenterURL), "/")
	if center == "" {
		return nil, setupErrorf(2, "本地 CA 文件缺失（%s），且实例未配置有效的 HTTPS 中心地址（connector.json center_url）；请重新运行 feedstock-connector setup，或把部署 CA 放到 %s 后重试。", localCA, localCA)
	}
	var tlsCA []byte
	if cfg.CACertFile != "" {
		caPath, mapErr := resolveInstanceConfigPath(dataDir, cfg.CACertFile)
		if mapErr != nil {
			return nil, setupErrorf(2, "实例 CA 文件路径无效：%s；请重新运行 feedstock-connector setup，或把部署 CA 放到 %s 后重试。", mapErr.Error(), localCA)
		}
		if data, err := os.ReadFile(caPath); err == nil && len(bytes.TrimSpace(data)) > 0 {
			pool := x509.NewCertPool()
			if !pool.AppendCertsFromPEM(data) {
				return nil, setupErrorf(2, "从中心获取部署 CA 失败：实例 CA 文件无效（%s）；请重新运行 feedstock-connector setup，或把部署 CA 放到 %s 后重试。", caPath, localCA)
			}
			tlsCA = data
		}
	}
	client, clientErr := newSetupCenterClient(center, tlsCA)
	if clientErr != nil {
		return nil, setupErrorf(2, "从中心获取部署 CA 失败：%s/api/v1/ca（TLS 校验或网络不可达）；请确认中心可达且本机信任其 TLS（实例 CA 或系统信任）；也可先把部署 CA 放到 %s 后重试。", center, localCA)
	}
	pemText, headerFingerprint, _, fetchErr := client.downloadCAVerified(o.ctx, tlsCA)
	if fetchErr != nil {
		return nil, setupErrorf(2, "从中心获取部署 CA 失败：%s/api/v1/ca（TLS 校验或网络不可达）；请确认中心可达且本机信任其 TLS（实例 CA 或系统信任）；也可先把部署 CA 放到 %s 后重试。", center, localCA)
	}
	raw := []byte(pemText)
	if len(raw) == 0 {
		return nil, setupErrorf(2, "中心返回的部署 CA 为空；拒绝信任；请确认中心部署 CA 配置后重试。")
	}
	header := strings.ToLower(strings.TrimSpace(headerFingerprint))
	if !isLowerHex64(header) {
		return nil, setupErrorf(2, "中心 CA 响应缺少或包含无效的 X-Feedstock-CA-SHA256 指纹响应头；拒绝信任；请确认中心版本包含部署 CA 接口（GET /api/v1/ca）后重试。")
	}
	if bytes.Contains(raw, []byte("PRIVATE KEY")) {
		return nil, setupErrorf(2, "中心返回内容包含私钥标记；拒绝信任；请检查中心部署 CA 配置；不要返回私钥。")
	}
	chain, parseErr := parseCABundle(pemText)
	if parseErr != nil {
		return nil, setupErrorf(2, "中心返回的部署 CA 无效（%s）；拒绝信任；请确认中心部署 CA 配置后重试。", parseErr.Error())
	}
	if chain.fingerprint != header {
		return nil, setupErrorf(2, "中心 CA 响应头中的指纹与响应体证书独立计算结果不一致；拒绝信任（期望 %s，实际 %s）；请确认中心与响应未被篡改，或改从本地 CA 文件获取。", header, chain.fingerprint)
	}
	return &caLease{source: "center", raw: raw, fingerprint: chain.fingerprint, centerURL: center}, nil
}

func atomicWriteCAFile(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".feedstock-ca.*")
	if err != nil {
		return err
	}
	temp := file.Name()
	cleanup := func() {
		_ = file.Close()
		_ = os.Remove(temp)
	}
	if _, err := file.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := file.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(temp)
		return err
	}
	if err := os.Chmod(temp, mode); err != nil {
		_ = os.Remove(temp)
		return err
	}
	if err := os.Rename(temp, path); err != nil {
		_ = os.Remove(temp)
		return err
	}
	if dirHandle, err := os.Open(dir); err == nil {
		_ = dirHandle.Sync()
		_ = dirHandle.Close()
	}
	return nil
}

func persistCenterCA(dataDir string, raw []byte) (string, error) {
	target := filepath.Join(dataDir, "deployment-ca.crt")
	if info, err := os.Lstat(target); err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
		return "", fmt.Errorf("稳定 CA 路径是目录，无法保存：%s", target)
	}
	if err := atomicWriteCAFile(target, raw, 0o644); err != nil {
		return "", err
	}
	return target, nil
}

func parseCADownloadArgs(o *runOptions, args []string) (out string, outSet, force, jsonOutput, help bool, code int) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--help" || arg == "-h":
			return "", false, false, false, true, 0
		case arg == "--force":
			force = true
		case arg == "--json":
			jsonOutput = true
		case arg == "--out" || strings.HasPrefix(arg, "--out="):
			value := ""
			if arg == "--out" {
				if i+1 >= len(args) || strings.HasPrefix(args[i+1], "--") {
					return "", false, false, false, false, caUsage(o, "ca download --out 需要一个文件路径", "示例：feedstock-connector ca download --out ./feedstock-deployment-ca.crt")
				}
				i++
				value = args[i]
			} else {
				value = strings.TrimPrefix(arg, "--out=")
				if value == "" {
					return "", false, false, false, false, caUsage(o, "ca download --out 必须是非空文件路径", "示例：feedstock-connector ca download --out ./feedstock-deployment-ca.crt")
				}
			}
			out = value
			outSet = true
		case strings.HasPrefix(arg, "-"):
			return "", false, false, false, false, caUsage(o, fmt.Sprintf("ca download 未知参数：%s", arg), "运行 feedstock-connector ca --help 查看用法。")
		default:
			return "", false, false, false, false, caUsage(o, fmt.Sprintf("ca download 不接受位置参数：%s", arg), "运行 feedstock-connector ca --help 查看用法。")
		}
	}
	return out, outSet, force, jsonOutput, false, 0
}

func runCADownload(o *runOptions, args []string) int {
	out, outSet, force, jsonOutput, help, code := parseCADownloadArgs(o, args)
	if help {
		o.stdoutf("%s", caHelp)
		return 0
	}
	if code != 0 {
		return code
	}
	cwd := o.cwd
	if abs, err := filepath.Abs(cwd); err == nil {
		cwd = abs
	}
	var target string
	if outSet {
		if strings.ContainsAny(out, "\x00\x01\x02\x03\x04\x05\x06\x07\x08\x09\x0a\x0b\x0c\x0d\x0e\x0f\x10\x11\x12\x13\x14\x15\x16\x17\x18\x19\x1a\x1b\x1c\x1d\x1e\x1f\x7f") {
			return caUsage(o, "ca download --out 包含不允许的控制字符", "请改用不含控制字符的文件路径后重试。")
		}
		if strings.HasSuffix(out, "/") || strings.HasSuffix(out, `\`) {
			return caUsage(o, fmt.Sprintf("ca download --out 必须是文件路径（不能是目录或以分隔符结尾）：%s", out), "请将 --out 改为具体文件路径后重试。")
		}
		base := filepath.Base(out)
		if base == "" || base == "." || base == ".." || base == "/" {
			return caUsage(o, fmt.Sprintf("ca download --out 必须是文件路径（不能是目录）：%s", out), "请将 --out 改为具体文件路径后重试。")
		}
		target = resolveFrom(cwd, out)
	} else {
		target = filepath.Join(cwd, "feedstock-deployment-ca.crt")
	}

	dataDir := o.caDataDir()
	lease, err := acquireInstanceCA(o, dataDir)
	if err != nil {
		return reportSetupError(o, err)
	}
	localCA := filepath.Join(dataDir, "secrets", "ca.crt")
	if lease.source == "instance" && filepath.Clean(target) == filepath.Clean(localCA) {
		return caDie(o, fmt.Sprintf("目标文件与实例 CA 文件相同：%s", target), "请改用其他 --out 路径；ca download 不会覆盖实例 CA。")
	}
	targetCheck := func() (exists bool, isDir bool) {
		info, lstatErr := os.Lstat(target)
		if lstatErr != nil {
			return false, false
		}
		if info.IsDir() {
			return true, true
		}
		return true, false
	}
	if exists, isDir := targetCheck(); isDir {
		return caDie(o, fmt.Sprintf("目标路径是目录，无法保存 CA：%s", target), "请将 --out 改为具体文件路径后重试。")
	} else if exists && !force {
		return caDie(o, fmt.Sprintf("目标文件已存在：%s", target), "如需覆盖请加 --force 后重试：feedstock-connector ca download --out <路径> --force")
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return caDie(o, fmt.Sprintf("无法创建目标目录：%s", dir), "请检查目标路径与权限后重试。")
	}
	if exists, isDir := targetCheck(); isDir {
		return caDie(o, fmt.Sprintf("目标路径是目录，无法保存 CA：%s", target), "请将 --out 改为具体文件路径后重试。")
	} else if exists && !force {
		return caDie(o, fmt.Sprintf("目标文件已存在：%s", target), "如需覆盖请加 --force 后重试：feedstock-connector ca download --out <路径> --force")
	}
	if err := atomicWriteCAFile(target, lease.raw, 0o644); err != nil {
		return caDie(o, fmt.Sprintf("无法写入目标文件：%s", target), "请检查目标目录权限与磁盘空间后重试。")
	}

	if jsonOutput {
		payload := struct {
			CAFile string `json:"ca_file"`
			SHA256 string `json:"sha256"`
			Source string `json:"source"`
			Bytes  int    `json:"bytes"`
		}{CAFile: target, SHA256: lease.fingerprint, Source: lease.source, Bytes: len(lease.raw)}
		data, _ := json.Marshal(payload)
		o.stdoutf("%s\n", data)
		return 0
	}
	o.stdoutf("已导出部署 CA 到：%s\n", target)
	o.stdoutf("  SHA-256: %s\n", lease.fingerprint)
	if lease.source == "instance" {
		o.stdoutf("  来源:    实例 CA 文件（%s）\n", lease.caFile)
	} else {
		o.stdoutf("  来源:    中心 %s/api/v1/ca\n", strings.TrimRight(lease.centerURL, "/"))
	}
	o.stdoutf("  大小:    %d 字节\n", len(lease.raw))
	o.stdoutf("  说明:    仅写入本机文件；未修改系统信任与实例 CA。\n")
	o.stdoutf("下一步: 安装到系统受信任根证书存储：feedstock-connector ca trust\n")
	return 0
}

func parseCATrustArgs(o *runOptions, args []string) (yes, jsonOutput, help bool, code int) {
	for _, arg := range args {
		switch {
		case arg == "--help" || arg == "-h":
			return false, false, true, 0
		case arg == "--yes":
			yes = true
		case arg == "--json":
			jsonOutput = true
		case strings.HasPrefix(arg, "-"):
			return false, false, false, caUsage(o, fmt.Sprintf("ca trust 未知参数：%s", arg), "运行 feedstock-connector ca --help 查看用法。")
		default:
			return false, false, false, caUsage(o, fmt.Sprintf("ca trust 不接受位置参数：%s", arg), "运行 feedstock-connector ca --help 查看用法。")
		}
	}
	return yes, jsonOutput, false, 0
}

type caTrustResult struct {
	CAFile        string  `json:"ca_file"`
	CAFingerprint string  `json:"ca_fingerprint"`
	Platform      string  `json:"platform"`
	Trusted       bool    `json:"trusted"`
	Action        string  `json:"action"`
	Store         string  `json:"store"`
	ManualCommand *string `json:"manual_command"`
	Message       string  `json:"message"`
}

func emitCATrustResult(o *runOptions, jsonOutput bool, result caTrustResult, installEnvPath string, exitCode int) int {
	state := "not_installed"
	switch result.Action {
	case "already_trusted":
		state = "trusted"
	case "installed":
		state = "installed"
	}
	if installEnvPath != "" {
		_ = updateInstallEnvTrust(installEnvPath, state, result.Store)
	}
	if jsonOutput {
		data, _ := json.Marshal(result)
		o.stdoutf("%s\n", data)
		return exitCode
	}
	switch result.Action {
	case "already_trusted":
		store := result.Store
		if store == "" {
			store = "系统信任库"
		}
		o.stdoutf("部署 CA 已受系统信任（%s），无需安装。\n", store)
	case "installed":
		store := result.Store
		if store == "" {
			store = "系统信任库"
		}
		o.stdoutf("部署 CA 已安装到系统受信任根证书存储（%s）。\n", store)
	default:
		o.stderrf("错误：%s\n", result.Message)
		if result.ManualCommand != nil && *result.ManualCommand != "" {
			o.stderrf("手工命令: %s\n", *result.ManualCommand)
		}
	}
	return exitCode
}

func runCATrust(o *runOptions, args []string) int {
	yes, jsonOutput, help, code := parseCATrustArgs(o, args)
	if help {
		o.stdoutf("%s", caHelp)
		return 0
	}
	if code != 0 {
		return code
	}
	dataDir := o.caDataDir()
	lease, err := acquireInstanceCA(o, dataDir)
	if err != nil {
		return reportSetupError(o, err)
	}
	if lease.source == "center" {
		stablePath, persistErr := persistCenterCA(dataDir, lease.raw)
		if persistErr != nil {
			return caDie(o, persistErr.Error(), "请检查数据目录权限与磁盘空间后重试；或把部署 CA 放到数据目录 secrets/ca.crt 后重试。")
		}
		lease.caFile = stablePath
	}
	caFile := lease.caFile
	fingerprint := lease.fingerprint
	platform := o.platform
	if platform == "" {
		platform = "linux"
	}
	installEnvPath := o.installEnvPath
	if !o.installEnvSet {
		installEnvPath = o.resolveInstallEnvPath(dataDir)
	}

	trustEnv := o.trustEnv(o.isElevated())
	inspection := inspectSystemTrust(trustEnv, caFile, string(lease.raw))
	manual := inspection.Manual
	store := inspection.Store
	buildResult := func(trusted bool, action, resultStore, resultManual, message string) caTrustResult {
		var manualPtr *string
		if resultManual != "" {
			value := resultManual
			manualPtr = &value
		}
		return caTrustResult{
			CAFile: caFile, CAFingerprint: fingerprint, Platform: platform,
			Trusted: trusted, Action: action, Store: resultStore,
			ManualCommand: manualPtr, Message: message,
		}
	}

	if inspection.Status == "trusted" {
		return emitCATrustResult(o, jsonOutput, buildResult(true, "already_trusted", inspection.Store, "", "部署 CA 已受系统信任，无需安装"), installEnvPath, 0)
	}
	if inspection.Status == "ca_missing" {
		return caUsage(o, fmt.Sprintf("CA 文件不可用：%s", inspection.Detail), "请重新获取或检查部署 CA 文件后重试。")
	}

	interactive := o.terminalIsTTY()
	allowPassword := false
	if !yes {
		if !interactive {
			message := "部署 CA 尚未受系统信任；标准输入不是终端，无法交互确认。请加 --yes 非交互安装，或手动执行手工命令"
			return emitCATrustResult(o, jsonOutput, buildResult(false, "failed", store, manual, message), installEnvPath, 2)
		}
		confirmTerm := o.terminal
		if confirmTerm == nil {
			confirmTerm = newFileTerminal(o.stdin, o.stderr, o.ctx, o.platform)
		}
		answer, promptErr := confirmTerm.Prompt("系统信任：未检测到部署 CA 已受信任。是否将部署 CA 安装到系统受信任根证书存储？[Y/n]: ")
		if promptErr != nil {
			message := "已取消（未读取到确认输入，EOF 或读取失败）；未安装；部署 CA 仍未受系统信任"
			if errors.Is(promptErr, ErrInterrupted) {
				return 130
			}
			return emitCATrustResult(o, jsonOutput, buildResult(false, "failed", store, manual, message), installEnvPath, 1)
		}
		switch strings.ToLower(strings.TrimSpace(answer)) {
		case "", "y", "yes", "是":
			allowPassword = true
		case "n", "no", "否":
			message := "已取消，未安装；部署 CA 仍未受系统信任"
			return emitCATrustResult(o, jsonOutput, buildResult(false, "failed", store, manual, message), installEnvPath, 1)
		default:
			return caUsage(o, fmt.Sprintf("无法识别的确认输入：%s", answer), "请输入 y 或 n 后重试（或加 --yes 非交互安装）。")
		}
	} else if interactive {
		// Interactive TTY may prompt for a sudo password even with --yes.
		allowPassword = true
	}

	result := installSystemTrust(trustEnv, caFile, allowPassword)
	if result.Installed {
		return emitCATrustResult(o, jsonOutput, buildResult(true, "installed", result.Store, "", result.Message), installEnvPath, 0)
	}
	manualOut := result.Manual
	if manualOut == "" {
		manualOut = manual
	}
	storeOut := result.Store
	if storeOut == "" {
		storeOut = store
	}
	return emitCATrustResult(o, jsonOutput, buildResult(false, "failed", storeOut, manualOut, result.Message), installEnvPath, 1)
}
