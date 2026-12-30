package setup

import (
	"crypto/sha1"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const linuxAnchorName = "feedstock-connector-ca.crt"

// SystemTrustTarget describes the platform trust store target and manual command.
type SystemTrustTarget struct {
	Platform      string // "linux" | "windows" | "other"
	Distro        string
	Label         string
	Supported     bool
	Bundle        string
	AnchorDir     string
	Anchor        string
	UpdateCommand []string
	Store         string
	Manual        string
}

type linuxDistroSpec struct {
	label     string
	anchorDir string
	update    []string
	bundles   []string
}

var linuxDistroTable = map[string]linuxDistroSpec{
	"debian": {label: "Debian/Ubuntu", anchorDir: "/usr/local/share/ca-certificates", update: []string{"update-ca-certificates"}, bundles: []string{"/etc/ssl/certs/ca-certificates.crt"}},
	"alpine": {label: "Alpine", anchorDir: "/usr/local/share/ca-certificates", update: []string{"update-ca-certificates"}, bundles: []string{"/etc/ssl/cert.pem", "/etc/ssl/certs/ca-certificates.crt"}},
	"rhel":   {label: "RHEL/Fedora", anchorDir: "/etc/pki/ca-trust/source/anchors", update: []string{"update-ca-trust", "extract"}, bundles: []string{"/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem", "/etc/pki/tls/certs/ca-bundle.crt"}},
	"suse":   {label: "SUSE", anchorDir: "/etc/pki/trust/anchors", update: []string{"update-ca-certificates"}, bundles: []string{"/etc/ssl/ca-bundle.pem", "/var/lib/ca-certificates/ca-bundle.pem"}},
	"arch":   {label: "Arch", anchorDir: "/etc/ca-certificates/trust-source/anchors", update: []string{"trust", "extract-compat"}, bundles: []string{"/etc/ca-certificates/extracted/tls-ca-bundle.pem", "/etc/ssl/certs/ca-certificates.crt"}},
}

type trustEnv struct {
	platform   string
	elevated   bool
	rootPrefix string
	pathExists func(string) bool
	readFile   func(string) ([]byte, error)
	run        func(name string, args []string, interactive bool) CommandResult
}

func (o *runOptions) trustEnv(elevated bool) *trustEnv {
	return &trustEnv{
		platform:   o.platform,
		elevated:   elevated,
		rootPrefix: o.trustRootPrefix(),
		pathExists: func(path string) bool {
			_, err := os.Stat(path)
			return err == nil
		},
		readFile: os.ReadFile,
		run:      o.runCommand,
	}
}

func (e *trustEnv) readTextIfExists(path string) string {
	if !e.pathExists(path) {
		return ""
	}
	data, err := e.readFile(path)
	if err != nil {
		return ""
	}
	return string(data)
}

var (
	distroDebian = regexp.MustCompile(`debian|ubuntu|linuxmint|raspbian|kali|pop_os|pop!_os`)
	distroAlpine = regexp.MustCompile(`alpine`)
	distroRHEL   = regexp.MustCompile(`rhel|fedora|centos|rocky|almalinux|amzn|\bol\b`)
	distroSUSE   = regexp.MustCompile(`suse|sles|opensuse`)
	distroArch   = regexp.MustCompile(`arch|manjaro|endeavouros`)
)

func detectLinuxDistro(root string, env *trustEnv) string {
	osRelease := env.readTextIfExists(filepath.Join(root, "etc", "os-release"))
	field := func(name string) string {
		pattern := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(name) + `=(.+)$`)
		match := pattern.FindStringSubmatch(osRelease)
		if match == nil {
			return ""
		}
		return strings.Trim(strings.TrimSpace(match[1]), `"'`)
	}
	idLike := strings.ToLower(field("ID") + " " + field("ID_LIKE"))
	switch {
	case distroDebian.MatchString(idLike):
		return "debian"
	case distroAlpine.MatchString(idLike):
		return "alpine"
	case distroRHEL.MatchString(idLike):
		return "rhel"
	case distroSUSE.MatchString(idLike):
		return "suse"
	case distroArch.MatchString(idLike):
		return "arch"
	}
	switch {
	case env.pathExists(filepath.Join(root, "etc", "alpine-release")):
		return "alpine"
	case env.pathExists(filepath.Join(root, "etc", "debian_version")):
		return "debian"
	case env.pathExists(filepath.Join(root, "etc", "redhat-release")):
		return "rhel"
	case env.pathExists(filepath.Join(root, "etc", "arch-release")):
		return "arch"
	case env.pathExists(filepath.Join(root, "etc", "SuSE-release")):
		return "suse"
	}
	switch {
	case env.pathExists(filepath.Join(root, "etc", "ca-certificates", "trust-source", "anchors")):
		return "arch"
	case env.pathExists(filepath.Join(root, "etc", "pki", "trust", "anchors")):
		return "suse"
	case env.pathExists(filepath.Join(root, "etc", "pki", "ca-trust", "source", "anchors")):
		return "rhel"
	case env.pathExists(filepath.Join(root, "usr", "local", "share", "ca-certificates")):
		return "debian"
	}
	return "unknown"
}

func detectSystemTrustTarget(env *trustEnv, caFile string) SystemTrustTarget {
	switch env.platform {
	case "windows":
		elevated := env.elevated
		manual := `certutil -user -addstore Root "` + caFile + `"`
		store := `CurrentUser\Root`
		if elevated {
			manual = `certutil -addstore Root "` + caFile + `"`
			store = `LocalMachine\Root`
		}
		return SystemTrustTarget{Platform: "windows", Label: "Windows 证书存储", Supported: true, Store: store, Manual: manual}
	case "linux":
		root := env.rootPrefix
		distro := detectLinuxDistro(root, env)
		if distro == "unknown" {
			return SystemTrustTarget{
				Platform: "linux", Distro: "unknown", Label: "未知 Linux 发行版",
				Supported: false, Manual: "请手动将部署 CA 导入当前 Linux 发行版的系统受信任根证书存储（未识别发行版）",
			}
		}
		spec := linuxDistroTable[distro]
		bundle := ""
		for _, candidate := range spec.bundles {
			if env.pathExists(root + candidate) {
				bundle = root + candidate
				break
			}
		}
		anchorDir := root + spec.anchorDir
		anchor := anchorDir + "/" + linuxAnchorName
		manual := fmt.Sprintf(`sudo install -m 0644 "%s" "%s" && sudo %s`, caFile, anchor, strings.Join(spec.update, " "))
		return SystemTrustTarget{
			Platform: "linux", Distro: distro, Label: spec.label, Supported: true,
			Bundle: bundle, AnchorDir: anchorDir, Anchor: anchor,
			UpdateCommand: append([]string(nil), spec.update...), Store: anchor, Manual: manual,
		}
	case "darwin":
		return SystemTrustTarget{
			Platform: "other", Label: "macOS", Supported: false,
			Manual: fmt.Sprintf(`sudo security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain "%s"`, caFile),
		}
	default:
		return SystemTrustTarget{
			Platform: "other", Label: "当前系统", Supported: false,
			Manual: fmt.Sprintf(`请手动将 "%s" 导入当前系统的受信任根证书存储`, caFile),
		}
	}
}

// SystemTrustInspection is the result of checking the OS trust store.
type SystemTrustInspection struct {
	Status  string // trusted | untrusted | ca_missing | unsupported
	Trusted bool
	Target  SystemTrustTarget
	Detail  string
	Store   string
	Manual  string
}

func firstCertificateFromPEM(pemText string) *x509.Certificate {
	blocks, err := parseCertificatePEMBlocks(pemText)
	if err != nil || len(blocks) == 0 {
		return nil
	}
	der, err := pemDecodeCertificate(blocks[0])
	if err != nil {
		return nil
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil
	}
	return cert
}

func certificateStillValid(cert *x509.Certificate, now time.Time) bool {
	return cert.NotAfter.After(now) && !cert.NotBefore.After(now.Add(clockSkew))
}

// bundleTrustsCA mirrors `openssl verify -CAfile bundle <first-cert>` with a pure
// Go implementation: the CA itself or a trust anchor that signed it counts.
func bundleTrustsCA(caCert *x509.Certificate, bundlePEM string, now time.Time) (bool, bool) {
	matches := regexp.MustCompile(`(?s)-----BEGIN CERTIFICATE-----.*?-----END CERTIFICATE-----`).FindAllString(bundlePEM, -1)
	if len(matches) == 0 {
		return false, false
	}
	sawValidCert := false
	for _, block := range matches {
		der, err := pemDecodeCertificate(block + "\n")
		if err != nil {
			continue
		}
		candidate, err := x509.ParseCertificate(der)
		if err != nil {
			continue
		}
		sawValidCert = true
		if !certificateStillValid(candidate, now) || !certificateStillValid(caCert, now) {
			continue
		}
		if strings.EqualFold(hex.EncodeToString(candidate.Raw), hex.EncodeToString(caCert.Raw)) {
			return true, true
		}
		if candidate.IsCA && strings.EqualFold(hex.EncodeToString(caCert.RawIssuer), hex.EncodeToString(candidate.RawSubject)) && caCert.CheckSignatureFrom(candidate) == nil {
			return true, true
		}
	}
	return false, sawValidCert
}

func anchorMatchesCA(caCert *x509.Certificate, anchorPath string, env *trustEnv) bool {
	if !env.pathExists(anchorPath) {
		return false
	}
	data, err := env.readFile(anchorPath)
	if err != nil {
		return false
	}
	anchorCert := firstCertificateFromPEM(string(data))
	return anchorCert != nil && strings.EqualFold(hex.EncodeToString(anchorCert.Raw), hex.EncodeToString(caCert.Raw))
}

func windowsThumbprint(cert *x509.Certificate) string {
	sum := sha1.Sum(cert.Raw)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

func windowsStoreState(thumbprint, store string, env *trustEnv) string {
	if len(thumbprint) != 40 {
		return "error"
	}
	script := fmt.Sprintf(`if (Get-ChildItem 'Cert:\%s\Root' | Where-Object { $_.Thumbprint -eq '%s' }) { exit 0 } else { exit 1 }`, store, thumbprint)
	result := env.run("powershell.exe", []string{"-NoProfile", "-NonInteractive", "-Command", script}, false)
	if result.Err != nil {
		return "error"
	}
	switch result.Status {
	case 0:
		return "found"
	case 1:
		return "missing"
	default:
		return "error"
	}
}

// inspectSystemTrust checks whether the deployment CA is trusted by the OS store.
func inspectSystemTrust(env *trustEnv, caFile, caPEM string) SystemTrustInspection {
	target := detectSystemTrustTarget(env, caFile)
	missing := func(detail string) SystemTrustInspection {
		return SystemTrustInspection{Status: "ca_missing", Target: target, Detail: detail, Store: target.Store, Manual: target.Manual}
	}
	pemText := caPEM
	if pemText == "" {
		if caFile == "" || !env.pathExists(caFile) {
			return missing("CA 文件缺失或不可读")
		}
		data, err := env.readFile(caFile)
		if err != nil || strings.TrimSpace(string(data)) == "" {
			return missing("CA 文件缺失或不可读")
		}
		pemText = string(data)
	}
	caCert := firstCertificateFromPEM(pemText)
	if caCert == nil {
		return missing("CA 文件无效（未找到 CERTIFICATE 证书块）")
	}
	manualTarget := target.Manual

	if target.Platform == "windows" {
		thumbprint := windowsThumbprint(caCert)
		current := windowsStoreState(thumbprint, "CurrentUser", env)
		if current == "found" {
			return SystemTrustInspection{Status: "trusted", Trusted: true, Target: target, Detail: "部署 CA 已在当前用户受信任根证书存储中", Store: `CurrentUser\Root`, Manual: manualTarget}
		}
		machine := windowsStoreState(thumbprint, "LocalMachine", env)
		if machine == "found" {
			return SystemTrustInspection{Status: "trusted", Trusted: true, Target: target, Detail: "部署 CA 已在本机受信任根证书存储中", Store: `LocalMachine\Root`, Manual: manualTarget}
		}
		if current == "error" || machine == "error" {
			return SystemTrustInspection{Status: "untrusted", Target: target, Detail: "无法检查 Windows 受信任根证书存储（PowerShell 不可用或执行失败）", Store: target.Store, Manual: manualTarget}
		}
		return SystemTrustInspection{Status: "untrusted", Target: target, Detail: "部署 CA 不在 CurrentUser\\Root 或 LocalMachine\\Root 中", Store: target.Store, Manual: manualTarget}
	}
	if target.Platform != "linux" || !target.Supported {
		return SystemTrustInspection{Status: "unsupported", Target: target, Detail: fmt.Sprintf("当前平台/发行版不支持自动检查系统信任（%s）", target.Label), Store: target.Store, Manual: manualTarget}
	}

	now := time.Now()
	bundlePEM := ""
	if target.Bundle != "" && env.pathExists(target.Bundle) {
		if data, err := env.readFile(target.Bundle); err == nil {
			bundlePEM = string(data)
		}
	}
	if bundlePEM != "" {
		trusted, parsed := bundleTrustsCA(caCert, bundlePEM, now)
		if trusted {
			return SystemTrustInspection{Status: "trusted", Trusted: true, Target: target, Detail: "CA 首张证书已在系统 CA bundle 中", Store: target.Store, Manual: manualTarget}
		}
		if parsed {
			return SystemTrustInspection{Status: "untrusted", Target: target, Detail: "CA 首张证书不在系统 CA bundle 中", Store: target.Store, Manual: manualTarget}
		}
	}
	if target.Anchor != "" && anchorMatchesCA(caCert, target.Anchor, env) {
		return SystemTrustInspection{Status: "trusted", Trusted: true, Target: target, Detail: "系统 CA bundle 不可用；已安装锚文件内容与 CA 首张证书一致", Store: target.Store, Manual: manualTarget}
	}
	return SystemTrustInspection{Status: "untrusted", Target: target, Detail: "无法确认系统信任（缺少可读的系统 CA bundle，且未找到匹配的锚文件）", Store: target.Store, Manual: manualTarget}
}

// SystemTrustResult reports the outcome of attempting to install the CA.
type SystemTrustResult struct {
	Installed bool
	Already   bool
	Message   string
	Manual    string
	Store     string
}

func describeCommandFailure(result CommandResult) string {
	if result.Err != nil && result.Err.Error() != "" {
		return fmt.Sprintf("命令无法执行（%s）", result.Err.Error())
	}
	return fmt.Sprintf("命令退出码 %d", result.Status)
}

func runPrivileged(env *trustEnv, prefix, commandArgs []string, interactive bool) CommandResult {
	if len(commandArgs) == 0 {
		return CommandResult{Status: -1, Err: errors.New("empty command")}
	}
	if len(prefix) == 0 {
		return env.run(commandArgs[0], commandArgs[1:], interactive)
	}
	args := append([]string{}, prefix[1:]...)
	args = append(args, commandArgs...)
	return env.run(prefix[0], args, interactive)
}

// installSystemTrust attempts to add the deployment CA to the OS trust store and
// re-checks the result; failures are reported honestly with a manual command.
func installSystemTrust(env *trustEnv, caFile string, allowPassword bool) SystemTrustResult {
	before := inspectSystemTrust(env, caFile, "")
	target := before.Target
	manual := before.Manual
	if before.Status == "trusted" {
		return SystemTrustResult{Installed: true, Already: true, Message: fmt.Sprintf("部署 CA 已受系统信任（%s），无需安装", before.Store), Store: before.Store}
	}
	if before.Status == "ca_missing" {
		return SystemTrustResult{Installed: false, Message: fmt.Sprintf("CA 文件不可用：%s；未安装", before.Detail), Manual: manual}
	}
	if before.Status == "unsupported" || !target.Supported {
		return SystemTrustResult{Installed: false, Message: fmt.Sprintf("当前平台/发行版不支持自动安装系统信任（%s），未安装；请按提示手工导入 CA 证书", target.Label), Manual: manual}
	}

	if target.Platform == "windows" {
		args := []string{"-user", "-addstore", "Root", caFile}
		if env.elevated {
			args = []string{"-addstore", "Root", caFile}
		}
		result := env.run("certutil", args, false)
		if result.Err != nil || result.Status != 0 {
			return SystemTrustResult{Installed: false, Message: fmt.Sprintf("安装到 Windows 受信任根证书存储失败（%s）；未安装", describeCommandFailure(result)), Manual: manual, Store: target.Store}
		}
		after := inspectSystemTrust(env, caFile, "")
		if after.Status == "trusted" {
			return SystemTrustResult{Installed: true, Message: fmt.Sprintf("部署 CA 已安装到 Windows 受信任根证书存储（%s）", after.Store), Store: after.Store}
		}
		return SystemTrustResult{Installed: false, Message: "安装后复检未在 Windows 受信任根证书存储中找到该 CA；未安装", Manual: manual, Store: target.Store}
	}

	// Linux
	anchorDir := target.AnchorDir
	anchor := target.Anchor
	updateWords := target.UpdateCommand
	if anchorDir == "" || anchor == "" || len(updateWords) == 0 {
		return SystemTrustResult{Installed: false, Message: "系统信任目标不完整，未安装", Manual: manual}
	}
	if !env.pathExists(anchorDir) {
		return SystemTrustResult{Installed: false, Message: fmt.Sprintf("系统信任锚目录不存在：%s；未安装", anchorDir), Manual: manual}
	}
	interactive := !env.elevated && allowPassword
	var sudoPrefix []string
	switch {
	case env.elevated:
		sudoPrefix = nil
	case allowPassword:
		sudoPrefix = []string{"sudo"}
	default:
		sudoPrefix = []string{"sudo", "-n"}
	}
	result := runPrivileged(env, sudoPrefix, []string{"install", "-m", "0644", "--", caFile, anchor}, interactive)
	if result.Err != nil || result.Status != 0 {
		detail := describeCommandFailure(result)
		message := fmt.Sprintf("复制 CA 到系统信任锚文件失败（%s）；未安装", detail)
		if !env.elevated && !allowPassword {
			message = fmt.Sprintf("需要 root 或免密 sudo 权限（%s）；未安装，请执行提示命令或使用 root/sudo 重试", detail)
		}
		return SystemTrustResult{Installed: false, Message: message, Manual: manual, Store: target.Store}
	}
	updateResult := runPrivileged(env, sudoPrefix, updateWords, interactive)
	if updateResult.Err != nil || updateResult.Status != 0 {
		return SystemTrustResult{
			Installed: false,
			Message:   fmt.Sprintf("更新系统信任库失败（%s: %s）；未安装，锚文件已写入 %s", strings.Join(updateWords, " "), describeCommandFailure(updateResult), anchor),
			Manual:    manual,
			Store:     target.Store,
		}
	}
	after := inspectSystemTrust(env, caFile, "")
	if after.Status == "trusted" {
		return SystemTrustResult{Installed: true, Message: fmt.Sprintf("部署 CA 已安装到系统受信任根证书存储（%s）", after.Store), Store: after.Store}
	}
	return SystemTrustResult{Installed: false, Message: "安装后复检仍未在系统信任中找到该 CA；未安装", Manual: manual, Store: target.Store}
}

func hostsFileHint(platform string) string {
	if platform == "windows" {
		return `Windows hosts 文件：C:\Windows\System32\drivers\etc\hosts（Administrator 编辑，添加 "<IP> <域名>"）`
	}
	return `hosts 文件：/etc/hosts（Linux/macOS，添加 "<IP> <域名>"）`
}
