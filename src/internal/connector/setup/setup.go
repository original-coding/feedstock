package setup

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/original-coding/feedstock/src/internal/connector/config"
)

// setupError carries the process exit code (1 = center/auth/TLS failure,
// 2 = usage/input/local validation).
type setupError struct {
	code    int
	message string
}

func (e *setupError) Error() string { return e.message }

func setupErrorf(code int, format string, args ...any) error {
	return &setupError{code: code, message: fmt.Sprintf(format, args...)}
}

// Run executes `feedstock-connector setup` with the options that follow the
// `setup` subcommand. The exit code is 0 (success), 1 (center/auth/ownership/
// CA/TLS failure), 2 (usage/input/local validation) or 130 (interrupted).
func Run(args []string, opts ...Option) int {
	o := &runOptions{}
	o.resolveOptions(opts)
	return runSetup(args, o)
}

func runSetup(args []string, o *runOptions) int {
	parsed, err := parseSetupArgs(args)
	if err != nil {
		o.stderrf("error: %s\n\n使用 feedstock-connector setup --help 查看用法。\n", err.Error())
		return 2
	}
	if parsed.help {
		o.stdoutf("%s", setupUsage)
		return 0
	}

	parentCtx := o.ctx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(parentCtx)
	defer cancel()
	o.ctx = ctx

	var gotSignal atomic.Value
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)
	go func() {
		select {
		case sig := <-sigCh:
			gotSignal.Store(sig)
			cancel()
		case <-ctx.Done():
		}
	}()

	term := o.terminal
	if term == nil {
		term = newFileTerminal(o.stdin, o.stdout, ctx, o.platform)
	}
	p := &prompter{o: o, term: term, canPrompt: !parsed.nonInteractive && o.terminalIsTTY()}

	err = executeSetup(o, p, parsed)
	if sig, ok := gotSignal.Load().(os.Signal); ok && sig != nil {
		o.stderrf("\n已取消 setup。\n")
		if sig == syscall.SIGTERM {
			return 143
		}
		return 130
	}
	if err == nil {
		return 0
	}
	if errors.Is(err, ErrInterrupted) {
		o.stderrf("\n已取消 setup。\n")
		return 130
	}
	return reportSetupError(o, err)
}

func reportSetupError(o *runOptions, err error) int {
	var se *setupError
	if errors.As(err, &se) {
		o.stderrf("error: %s\n", se.message)
		return se.code
	}
	var he *setupHTTPError
	if errors.As(err, &he) {
		o.stderrf("error: 中心请求失败（%s）\n", formatHTTPError(he))
		return 1
	}
	var ne *setupNetworkError
	if errors.As(err, &ne) {
		o.stderrf("error: %s\n", describeNetworkFailure(ne))
		return 1
	}
	var pe *setupProtocolError
	if errors.As(err, &pe) {
		o.stderrf("error: 中心响应无效：%s\n", pe.Message)
		return 1
	}
	var te *TlsValidationError
	if errors.As(err, &te) {
		o.stderrf("error: %s\n", te.Message)
		return 1
	}
	var ce *config.Error
	if errors.As(err, &ce) {
		o.stderrf("error: %s\n", ce.Error())
		return 2
	}
	message := err.Error()
	if message == "" {
		message = "setup 失败"
	}
	o.stderrf("error: %s\n", message)
	return 1
}

// ---------------------------------------------------------------------------
// Interactive prompts
// ---------------------------------------------------------------------------

type prompter struct {
	o         *runOptions
	term      Terminal
	canPrompt bool
}

type choiceOption struct {
	value string
	label string
}

func promptError(err error) error {
	if errors.Is(err, ErrInterrupted) {
		return ErrInterrupted
	}
	if errors.Is(err, ErrCanceled) {
		return setupErrorf(2, "%s", ErrCanceled.Error())
	}
	return setupErrorf(2, "已取消（读取输入失败，未写入任何配置）")
}

func (p *prompter) withDefault(question, defaultValue string) (string, error) {
	if !p.canPrompt {
		return defaultValue, nil
	}
	answer, err := p.term.Prompt(fmt.Sprintf("%s [%s]: ", question, defaultValue))
	if err != nil {
		return "", promptError(err)
	}
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return defaultValue, nil
	}
	return answer, nil
}

func (p *prompter) required(question, missing string) (string, error) {
	if !p.canPrompt {
		return "", setupErrorf(2, "%s", missing)
	}
	for attempt := 0; attempt < 5; attempt++ {
		answer, err := p.term.Prompt(question)
		if err != nil {
			return "", promptError(err)
		}
		answer = strings.TrimSpace(answer)
		if answer != "" {
			return answer, nil
		}
		p.o.stdoutf("输入不能为空，请重试。\n")
	}
	return "", setupErrorf(2, "%s", missing)
}

func (p *prompter) secretRequired(question, missing string) (string, error) {
	if !p.canPrompt {
		return "", setupErrorf(2, "%s", missing)
	}
	for attempt := 0; attempt < 5; attempt++ {
		answer, err := p.term.PromptSecret(question)
		if err != nil {
			return "", promptError(err)
		}
		answer = strings.TrimSpace(answer)
		if answer != "" {
			return answer, nil
		}
		p.o.stdoutf("输入不能为空，请重试。\n")
	}
	return "", setupErrorf(2, "%s", missing)
}

func (p *prompter) secretRaw(question, missing string) (string, error) {
	if !p.canPrompt {
		return "", setupErrorf(2, "%s", missing)
	}
	for attempt := 0; attempt < 5; attempt++ {
		answer, err := p.term.PromptSecret(question)
		if err != nil {
			return "", promptError(err)
		}
		if answer != "" {
			return answer, nil
		}
		p.o.stdoutf("输入不能为空，请重试。\n")
	}
	return "", setupErrorf(2, "%s", missing)
}

func (p *prompter) choice(question string, options []choiceOption, defaultIndex int) (string, error) {
	if !p.canPrompt {
		return options[defaultIndex].value, nil
	}
	labels := make([]string, 0, len(options))
	for i, option := range options {
		labels = append(labels, fmt.Sprintf("[%d] %s", i+1, option.label))
	}
	rendered := fmt.Sprintf("%s %s（默认 %d）: ", question, strings.Join(labels, "；"), defaultIndex+1)
	for attempt := 0; attempt < 5; attempt++ {
		answer, err := p.term.Prompt(rendered)
		if err != nil {
			return "", promptError(err)
		}
		answer = strings.TrimSpace(answer)
		if answer == "" {
			return options[defaultIndex].value, nil
		}
		if index, err := strconv.Atoi(answer); err == nil && index >= 1 && index <= len(options) {
			return options[index-1].value, nil
		}
		for _, option := range options {
			if option.value == answer {
				return option.value, nil
			}
		}
		p.o.stdoutf("输入无效，请输入选项编号。\n")
	}
	return "", setupErrorf(2, "未选择有效选项")
}

func (p *prompter) centerURL(defaultURL string) (string, error) {
	if !p.canPrompt {
		return defaultURL, nil
	}
	question := fmt.Sprintf("中心 URL（1=localhost，2=%s，3=自定义 URL）[%s]: ", CenterPublicURL, defaultURL)
	answer, err := p.term.Prompt(question)
	if err != nil {
		return "", promptError(err)
	}
	answer = strings.TrimSpace(answer)
	switch answer {
	case "":
		return defaultURL, nil
	case "1":
		return DefaultCenterURL, nil
	case "2":
		return CenterPublicURL, nil
	case "3":
		return p.required("自定义中心 URL: ", "自定义中心 URL 不能为空")
	default:
		return answer, nil
	}
}

// ---------------------------------------------------------------------------
// File / secret readers
// ---------------------------------------------------------------------------

func readUTF8File(o *runOptions, pathValue, label string) (string, error) {
	path := resolveFrom(o.cwd, pathValue)
	data, err := os.ReadFile(path)
	if err != nil {
		return "", setupErrorf(2, "无法读取%s：%s", label, path)
	}
	return string(data), nil
}

func readSecretFromFile(o *runOptions, pathValue, label string) (string, error) {
	raw, err := readUTF8File(o, pathValue, label)
	if err != nil {
		return "", err
	}
	return validateSecretLine(raw, label)
}

func readPATFile(o *runOptions, pathValue string) (string, error) {
	raw, err := readUTF8File(o, pathValue, "PAT 文件")
	if err != nil {
		return "", err
	}
	return validatePATValue(raw, "PAT 文件内容")
}

func readCredentialFile(o *runOptions, pathValue string) (string, error) {
	raw, err := readUTF8File(o, pathValue, "连接器凭据文件")
	if err != nil {
		return "", err
	}
	return validateCredentialValue(raw)
}

// ---------------------------------------------------------------------------
// CA trust bootstrap
// ---------------------------------------------------------------------------

type trustedCA struct {
	source      string // download | file | system
	caPEM       string
	fingerprint string
	tlsCA       []byte
	writeFile   bool
	centerCert  *x509.Certificate
}

func validateCAResponse(pemText, headerFingerprint string) (string, string, error) {
	header := strings.ToLower(strings.TrimSpace(headerFingerprint))
	if !isLowerHex64(header) {
		return "", "", setupErrorf(1, "中心 /api/v1/ca 响应缺少或包含无效的 X-Feedstock-CA-SHA256 指纹响应头；拒绝信任下载到的 CA")
	}
	chain, err := parseCABundle(pemText)
	if err != nil {
		return "", "", setupErrorf(1, "中心返回的部署 CA 无效：%s；拒绝信任", err.Error())
	}
	if chain.fingerprint != header {
		return "", "", setupErrorf(1, "中心 CA 响应头中的指纹与响应体证书独立计算的 SHA-256 不一致；拒绝信任（可能响应被篡改或配置不一致）")
	}
	return normalizePEM(chain.blocks), chain.fingerprint, nil
}

func caUnavailableHint() string {
	return "中心未提供部署 CA（GET /api/v1/ca 返回 503 connector.certificate_unavailable）。请使用 --ca-file 提供中心安装器输出的 CA 文件，或联系部署管理员配置 CONNECTOR_CA_CERT_FILE。"
}

func verifyCenterHealth(o *runOptions, client *setupCenterClient, tlsCA []byte, systemTrust bool) (*x509.Certificate, error) {
	cert, err := client.health(o.ctx, tlsCA)
	if err != nil {
		var ne *setupNetworkError
		if errors.As(err, &ne) {
			prefix := "无法与中心建立可信的 HTTPS 连接"
			if systemTrust {
				prefix = "无法用系统信任库验证中心 TLS"
			}
			return nil, setupErrorf(1, "%s：%s。setup 不会默认跳过 TLS 校验。", prefix, describeNetworkFailure(ne))
		}
		var he *setupHTTPError
		if errors.As(err, &he) {
			return nil, setupErrorf(1, "中心健康检查失败（%s）", formatHTTPError(he))
		}
		return nil, err
	}
	return cert, nil
}

func confirmDownloadedFingerprint(o *runOptions, p *prompter, actual, expected string) error {
	o.stdoutf("部署 CA SHA-256 指纹：%s\n", actual)
	if expected != "" {
		if expected != actual {
			return setupErrorf(1, "CA 指纹不匹配：期望 %s，下载到的部署 CA 为 %s；已中止，未写入任何信任或配置", expected, actual)
		}
		return nil
	}
	if !p.canPrompt {
		return setupErrorf(2, "非交互模式不会仅凭下载成功就信任 CA：请通过 --ca-fingerprint（或环境变量 FEEDSTOCK_CA_FINGERPRINT）提供期望指纹，或使用 --ca-file <path> / --ca-source system")
	}
	answer, err := p.term.Prompt("请与中心安装器输出的 CA SHA-256 指纹核对：输入该指纹或 yes 确认一致（其他输入取消）: ")
	if err != nil {
		return promptError(err)
	}
	lower := strings.ToLower(strings.TrimSpace(answer))
	normalized, _ := normalizeFingerprint(lower)
	if lower == "yes" || lower == "y" || normalized == actual {
		return nil
	}
	return setupErrorf(2, "未确认部署 CA 指纹，已取消（未写入任何信任或配置）")
}

func acquireTrustedCA(o *runOptions, p *prompter, args *setupArgs, centerURL, existingCAFile string) (*trustedCA, error) {
	client, err := newSetupCenterClient(centerURL, nil)
	if err != nil {
		return nil, setupErrorf(2, "%s", err.Error())
	}
	envCAFile := args.caFile
	if envCAFile == "" {
		if value, ok := o.envLookup("FEEDSTOCK_CA_FILE"); ok {
			envCAFile = value
		}
	}
	expectedRaw := args.caFingerprint
	if expectedRaw == "" {
		if value, ok := o.envLookup("FEEDSTOCK_CA_FINGERPRINT"); ok {
			expectedRaw = value
		}
	}
	expected := ""
	if expectedRaw != "" {
		normalized, ok := normalizeFingerprint(expectedRaw)
		if !ok {
			return nil, setupErrorf(2, "CA 期望指纹格式无效：需为 64 位十六进制 SHA-256（可带冒号或大写）")
		}
		expected = normalized
	}

	mode := ""
	switch {
	case args.caSource != "":
		mode = args.caSource
	case envCAFile != "":
		mode = "file"
	case p.canPrompt && expected == "":
		options := []choiceOption{
			{value: "download", label: "从中心下载部署 CA 并核对指纹"},
			{value: "file", label: "使用已有 CA 文件"},
			{value: "system", label: "使用系统信任库（部署 CA 已安装到系统信任）"},
		}
		if existingCAFile != "" {
			options = []choiceOption{
				{value: "file", label: "复用安装目录中的已有 CA 文件（默认）"},
				{value: "download", label: "从中心下载部署 CA 并核对指纹"},
				{value: "system", label: "使用系统信任库（部署 CA 已安装到系统信任）"},
			}
		}
		chosen, err := p.choice("CA 信任来源", options, 0)
		if err != nil {
			return nil, err
		}
		mode = chosen
	case existingCAFile != "" && expected == "":
		mode = "file"
	default:
		mode = "download"
	}

	if mode == "file" {
		caFile := envCAFile
		if caFile == "" {
			caFile = existingCAFile
		}
		if caFile == "" {
			if !p.canPrompt {
				return nil, setupErrorf(2, "使用 --ca-source file 时需要 --ca-file <path> 或环境变量 FEEDSTOCK_CA_FILE")
			}
			value, err := p.required("CA 文件路径: ", "使用 --ca-source file 时需要 --ca-file <path> 或环境变量 FEEDSTOCK_CA_FILE")
			if err != nil {
				return nil, err
			}
			caFile = value
		}
		rawPEM, err := readUTF8File(o, caFile, "CA 文件")
		if err != nil {
			return nil, err
		}
		chain, err := parseCABundle(rawPEM)
		if err != nil {
			return nil, setupErrorf(2, "CA 文件无效：%s", err.Error())
		}
		o.stdoutf("部署 CA SHA-256 指纹：%s\n", chain.fingerprint)
		if expected != "" {
			if expected != chain.fingerprint {
				return nil, setupErrorf(2, "CA 指纹不匹配：期望 %s，CA 文件 %s；已中止，未写入任何配置", expected, chain.fingerprint)
			}
		} else if p.canPrompt {
			answer, err := p.term.Prompt("请与中心安装器输出的 CA SHA-256 指纹核对：输入该指纹或 yes 确认一致（其他输入取消）: ")
			if err != nil {
				return nil, promptError(err)
			}
			lower := strings.ToLower(strings.TrimSpace(answer))
			normalized, _ := normalizeFingerprint(lower)
			if !(lower == "yes" || lower == "y" || normalized == chain.fingerprint) {
				return nil, setupErrorf(2, "未确认部署 CA 指纹，已取消（未写入任何信任或配置）")
			}
		}
		caPEM := normalizePEM(chain.blocks)
		tlsCA := []byte(caPEM)
		cert, err := verifyCenterHealth(o, client, tlsCA, false)
		if err != nil {
			return nil, err
		}
		return &trustedCA{source: "file", caPEM: caPEM, fingerprint: chain.fingerprint, tlsCA: tlsCA, writeFile: true, centerCert: cert}, nil
	}

	if mode == "system" {
		o.stdoutf("使用系统信任库：部署 CA 必须已安装到当前操作系统的受信任根证书存储，setup 不会写入 ca_cert_file。\n")
		cert, err := verifyCenterHealth(o, client, nil, true)
		if err != nil {
			return nil, err
		}
		downloadedPEM, headerFingerprint, _, dlErr := client.downloadCAVerified(o.ctx, nil)
		if dlErr != nil {
			var he *setupHTTPError
			if errors.As(dlErr, &he) {
				if he.Code == "connector.certificate_unavailable" || he.Status == 503 {
					return nil, setupErrorf(1, "系统信任模式下需要 GET /api/v1/ca 返回部署 CA 以校验证书链；当前不可用（503 connector.certificate_unavailable）。请改用 --ca-file 或 --ca-fingerprint 提供部署 CA。")
				}
				if he.Status == 404 || he.Code == "resource.not_found" {
					return nil, setupErrorf(1, "中心未提供 GET /api/v1/ca（HTTP 404 resource.not_found）：请确认中心 URL 只包含协议/主机/端口，且中心版本包含部署 CA 接口；如中心仍在旧版本，请先升级中心。")
				}
				return nil, setupErrorf(1, "获取部署 CA 失败（%s）；无法校验证书链", formatHTTPError(he))
			}
			var ne *setupNetworkError
			if errors.As(dlErr, &ne) {
				return nil, setupErrorf(1, "获取部署 CA 失败：%s", describeNetworkFailure(ne))
			}
			return nil, dlErr
		}
		caPEM, fingerprint, err := validateCAResponse(downloadedPEM, headerFingerprint)
		if err != nil {
			return nil, err
		}
		o.stdoutf("部署 CA SHA-256 指纹：%s\n", fingerprint)
		if expected != "" && expected != fingerprint {
			return nil, setupErrorf(1, "CA 指纹不匹配：期望 %s，中心提供的部署 CA 为 %s；已中止，未写入任何配置", expected, fingerprint)
		}
		return &trustedCA{source: "system", caPEM: caPEM, fingerprint: fingerprint, writeFile: false, centerCert: cert}, nil
	}

	// Download bootstrap: the single unverified GET is trusted only after the
	// out-of-band fingerprint confirmation below.
	var downloadedPEM, headerFingerprint string
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		pemText, header, _, callErr := client.downloadCAUnverified(o.ctx)
		if callErr == nil {
			downloadedPEM, headerFingerprint = pemText, header
			lastErr = nil
			break
		}
		lastErr = callErr
		var he *setupHTTPError
		if errors.As(callErr, &he) {
			break
		}
	}
	if lastErr != nil {
		var he *setupHTTPError
		if errors.As(lastErr, &he) {
			if he.Code == "connector.certificate_unavailable" || he.Status == 503 {
				return nil, setupErrorf(1, "%s", caUnavailableHint())
			}
			if he.Status == 404 || he.Code == "resource.not_found" {
				return nil, setupErrorf(1, "中心未提供 GET /api/v1/ca（HTTP 404 resource.not_found）：请确认中心 URL 只包含协议/主机/端口，且中心版本包含部署 CA 接口；如中心仍在旧版本，请先升级中心。")
			}
			return nil, setupErrorf(1, "获取部署 CA 失败（%s）", formatHTTPError(he))
		}
		var ne *setupNetworkError
		if errors.As(lastErr, &ne) {
			return nil, setupErrorf(1, "无法访问中心 CA 下载地址：%s", describeNetworkFailure(ne))
		}
		return nil, setupErrorf(1, "获取部署 CA 失败")
	}
	caPEM, fingerprint, err := validateCAResponse(downloadedPEM, headerFingerprint)
	if err != nil {
		return nil, err
	}
	if err := confirmDownloadedFingerprint(o, p, fingerprint, expected); err != nil {
		return nil, err
	}
	tlsCA := []byte(caPEM)
	cert, err := verifyCenterHealth(o, client, tlsCA, false)
	if err != nil {
		return nil, err
	}
	return &trustedCA{source: "download", caPEM: caPEM, fingerprint: fingerprint, tlsCA: tlsCA, writeFile: true, centerCert: cert}, nil
}

// ---------------------------------------------------------------------------
// Login, ownership, PAT and connector creation
// ---------------------------------------------------------------------------

func requirePasswordPolicy(password, label string) error {
	if len(password) < 8 {
		return setupErrorf(2, "%s不符合策略：至少 8 位 ASCII 字符，且同时包含字母和数字", label)
	}
	hasLetter := false
	hasDigit := false
	for i := 0; i < len(password); i++ {
		c := password[i]
		if c < 0x20 || c > 0x7e {
			return setupErrorf(2, "%s不符合策略：至少 8 位 ASCII 字符，且同时包含字母和数字", label)
		}
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			hasLetter = true
		}
		if c >= '0' && c <= '9' {
			hasDigit = true
		}
	}
	if !hasLetter || !hasDigit {
		return setupErrorf(2, "%s不符合策略：至少 8 位 ASCII 字符，且同时包含字母和数字", label)
	}
	return nil
}

type loginContext struct {
	user          centerUser
	sessionCookie string
}

func mapLoginError(err error) error {
	var he *setupHTTPError
	if errors.As(err, &he) {
		if he.Code == "auth.invalid_credentials" || he.Status == 401 {
			return setupErrorf(1, "登录失败：用户名或密码错误（setup 不会保存密码，也不会回显密码）")
		}
		if he.Code == "auth.account_disabled" {
			return setupErrorf(1, "登录失败：账户已停用")
		}
		return setupErrorf(1, "登录失败（%s）", formatHTTPError(he))
	}
	var ne *setupNetworkError
	if errors.As(err, &ne) {
		return setupErrorf(1, "登录请求失败：%s", describeNetworkFailure(ne))
	}
	return err
}

func loginWithPassword(o *runOptions, p *prompter, client *setupCenterClient, username, password, newPasswordFile string) (*loginContext, error) {
	currentPassword := password
	result, err := client.login(o.ctx, username, currentPassword)
	if err != nil {
		return nil, mapLoginError(err)
	}
	if result.PasswordChangeRequired {
		o.stdoutf("该账户首次登录或管理员重置后必须先修改密码；修改完成后需要重新登录，setup 不会保存密码。\n")
		newPassword := ""
		if newPasswordFile != "" {
			value, err := readSecretFromFile(o, newPasswordFile, "新密码文件")
			if err != nil {
				return nil, err
			}
			if err := requirePasswordPolicy(value, "新密码"); err != nil {
				return nil, err
			}
			newPassword = value
		} else if p.canPrompt {
			for attempt := 0; attempt < 3; attempt++ {
				first, err := p.term.PromptSecret("新密码（至少 8 位，含字母和数字，不回显）: ")
				if err != nil {
					return nil, promptError(err)
				}
				second, err := p.term.PromptSecret("再次输入新密码: ")
				if err != nil {
					return nil, promptError(err)
				}
				if first != second {
					o.stdoutf("两次输入不一致，请重试。\n")
					continue
				}
				if err := requirePasswordPolicy(first, "新密码"); err != nil {
					o.stdoutf("%s\n", err.Error())
					continue
				}
				newPassword = first
				break
			}
			if newPassword == "" {
				return nil, setupErrorf(2, "未提供符合策略的新密码，无法继续")
			}
		} else {
			return nil, setupErrorf(2, "该账户必须先修改密码；非交互模式请通过 --new-password-file <path> 提供新密码")
		}
		if err := client.changePassword(o.ctx, result.SessionCookie, currentPassword, newPassword); err != nil {
			var he *setupHTTPError
			if errors.As(err, &he) {
				if he.Code == "auth.invalid_credentials" || he.Status == 401 {
					return nil, setupErrorf(1, "修改密码失败：当前密码不正确")
				}
				return nil, setupErrorf(1, "修改密码失败（%s）", formatHTTPError(he))
			}
			var ne *setupNetworkError
			if errors.As(err, &ne) {
				return nil, setupErrorf(1, "修改密码请求失败：%s", describeNetworkFailure(ne))
			}
			return nil, err
		}
		currentPassword = newPassword
		result, err = client.login(o.ctx, username, currentPassword)
		if err != nil {
			var he *setupHTTPError
			if errors.As(err, &he) {
				return nil, setupErrorf(1, "改密后重新登录失败（%s）", formatHTTPError(he))
			}
			var ne *setupNetworkError
			if errors.As(err, &ne) {
				return nil, setupErrorf(1, "改密后重新登录失败：%s", describeNetworkFailure(ne))
			}
			return nil, err
		}
		if result.PasswordChangeRequired {
			return nil, setupErrorf(1, "改密后重新登录仍要求修改密码；请检查中心账户状态")
		}
	}
	if !result.User.Enabled {
		return nil, setupErrorf(1, "登录失败：账户已停用")
	}
	return &loginContext{user: result.User, sessionCookie: result.SessionCookie}, nil
}

func mapPATValidationError(err error) error {
	var he *setupHTTPError
	if errors.As(err, &he) {
		if he.Status == 401 || he.Code == "auth.token_invalid" || he.Code == "auth.token_expired" {
			return setupErrorf(1, "已有 PAT 无效或已过期（401）；请提供有效 PAT 或改用用户名/密码登录创建新 PAT")
		}
		if he.Code == "auth.account_disabled" {
			return setupErrorf(1, "PAT 所属账户已停用")
		}
		if he.Code == "auth.password_change_required" {
			return setupErrorf(1, "PAT 所属账户必须先修改密码；请先登录中心修改密码，或不带 --pat 交互运行 setup 完成改密")
		}
		return setupErrorf(1, "校验 PAT 失败（%s）", formatHTTPError(he))
	}
	var ne *setupNetworkError
	if errors.As(err, &ne) {
		return setupErrorf(1, "校验 PAT 失败：%s", describeNetworkFailure(ne))
	}
	var pe *setupProtocolError
	if errors.As(err, &pe) {
		return setupErrorf(1, "校验 PAT 失败：%s", pe.Message)
	}
	return err
}

func safeDisplayName(value string) string {
	cleaned := sanitizeText(value, 100)
	if cleaned == "" {
		return "未知账户"
	}
	return cleaned
}

func verifyConnectorOwner(o *runOptions, client *setupCenterClient, auth setupAuth, connectorID string, user centerUser) (centerConnector, error) {
	connector, err := client.connectorDetail(o.ctx, auth, connectorID)
	if err != nil {
		var he *setupHTTPError
		if errors.As(err, &he) {
			switch {
			case he.Status == 404 || he.Code == "resource.not_found":
				return centerConnector{}, setupErrorf(1, "无法复用连接器 %s：连接器不存在，或当前账户不是其所有者（非所有者不可见）。请使用连接器所属数据源账户运行 setup；管理员也不能借此接管他人连接器或获取其凭据。", connectorID)
			case he.Code == "auth.password_change_required":
				return centerConnector{}, setupErrorf(1, "当前账户必须先修改密码，无法校验连接器所有权；请先改密（或不带 --pat 交互运行 setup 完成改密）后重试。")
			case he.Code == "auth.account_disabled":
				return centerConnector{}, setupErrorf(1, "当前账户已停用，无法复用连接器")
			case he.Status == 401:
				return centerConnector{}, setupErrorf(1, "认证失败（%s）；请检查 PAT / 登录状态", formatHTTPError(he))
			default:
				return centerConnector{}, setupErrorf(1, "查询连接器所有权失败（%s）", formatHTTPError(he))
			}
		}
		var ne *setupNetworkError
		if errors.As(err, &ne) {
			return centerConnector{}, setupErrorf(1, "查询连接器所有权失败：%s", describeNetworkFailure(ne))
		}
		var pe *setupProtocolError
		if errors.As(err, &pe) {
			return centerConnector{}, setupErrorf(1, "查询连接器所有权失败：%s", pe.Message)
		}
		return centerConnector{}, err
	}
	if connector.Owner.UserID != user.UserID {
		ownerName := safeDisplayName(connector.Owner.DisplayName)
		if user.IsAdmin {
			return centerConnector{}, setupErrorf(1, "连接器 %s 属于账户「%s」，不属于当前管理员账户。管理员不能通过 setup 复用或接管他人连接器，也不能获取其凭据明文；请改用连接器所有者的数据源账户运行 setup。", connectorID, ownerName)
		}
		return centerConnector{}, setupErrorf(1, "连接器 %s 的所有者不是当前登录账户（所有者：「%s」）。请改用连接器所有者的数据源账户运行 setup；管理员也不能绕过所有权绑定。", connectorID, ownerName)
	}
	return connector, nil
}

func mapCreatePATError(err error) error {
	var he *setupHTTPError
	if errors.As(err, &he) {
		if he.Code == "auth.password_change_required" {
			return setupErrorf(1, "当前账户必须先修改密码才能创建 PAT；请重新运行 setup 完成改密")
		}
		if he.Status == 401 {
			return setupErrorf(1, "创建 PAT 失败：认证已失效（%s）；请重试", formatHTTPError(he))
		}
		return setupErrorf(1, "创建 PAT 失败（%s）；未创建连接器，未写入配置", formatHTTPError(he))
	}
	var ne *setupNetworkError
	if errors.As(err, &ne) {
		return setupErrorf(1, "创建 PAT 失败：%s", describeNetworkFailure(ne))
	}
	var pe *setupProtocolError
	if errors.As(err, &pe) {
		return setupErrorf(1, "创建 PAT 失败：%s；未创建连接器，未写入配置", pe.Message)
	}
	return err
}

func mapCreateConnectorError(err error, patCreatedName string) error {
	patNote := ""
	if patCreatedName != "" {
		patNote = fmt.Sprintf("（已创建的 PAT「%s」可能未保存；可在中心撤销后重试）", patCreatedName)
	}
	var he *setupHTTPError
	if errors.As(err, &he) {
		if he.Code == "auth.password_change_required" {
			return setupErrorf(1, "创建连接器失败：当前账户必须先修改密码%s", patNote)
		}
		return setupErrorf(1, "创建连接器失败（%s）%s", formatHTTPError(he), patNote)
	}
	var ne *setupNetworkError
	if errors.As(err, &ne) {
		return setupErrorf(1, "创建连接器失败：%s%s", describeNetworkFailure(ne), patNote)
	}
	var pe *setupProtocolError
	if errors.As(err, &pe) {
		return setupErrorf(1, "创建连接器失败：%s%s", pe.Message, patNote)
	}
	return err
}

func certificateIssueErrorMessage(err *setupHTTPError, connectorID string, requestedSANs []string) string {
	switch {
	case err.Code == "connector.certificate_unavailable":
		return "中心未启用连接器证书自动签发（503 connector.certificate_unavailable）。可改用已有/组织 CA 预签证书（--tls-cert-file 与 --tls-key-file），或由部署管理员在中心配置 CONNECTOR_CA_CERT_FILE 与 CONNECTOR_CA_KEY_FILE 后重试。setup 不会跳过校验或静默降级。"
	case err.Code == "connector.certificate_san_not_allowed":
		reasons := make([]string, 0, len(err.Errors))
		for _, entry := range err.Errors {
			sanLabel := entry.Field
			if strings.HasPrefix(entry.Field, "subject_alt_names[") && strings.HasSuffix(entry.Field, "]") {
				indexText := strings.TrimSuffix(strings.TrimPrefix(entry.Field, "subject_alt_names["), "]")
				if index, convErr := strconv.Atoi(indexText); convErr == nil && index >= 0 && index < len(requestedSANs) {
					sanLabel = requestedSANs[index]
				}
			}
			why := entry.Message
			switch entry.Code {
			case "center_identity":
				why = "属于中心自身访问主机名/IP"
			case "reserved_name":
				why = "是保留名/保留 IP"
			case "not_allowed":
				why = "不在部署允许范围"
			default:
				if why == "" {
					why = "不被允许"
				}
			}
			part := sanLabel + "：" + why
			if entry.Code != "" {
				part += "（" + entry.Code + "）"
			}
			reasons = append(reasons, part)
		}
		detail := ""
		if len(reasons) > 0 {
			detail = "：" + strings.Join(reasons, "；")
		}
		return "中心拒绝了请求的 SAN" + detail + "。可采取：同机部署请把 public_fetch_origin 改为 loopback（https://localhost:<port>/v1/files/content）；跨设备请使用部署域名下独立的连接器主机名（如 connector.<domain>）或部署允许 CIDR 内的主机 IP，并请管理员配置 CONNECTOR_CERT_ALLOWED_DOMAINS / CONNECTOR_CERT_ALLOWED_CIDRS；也可以改用已有/组织 CA 预签证书（--tls-cert-file/--tls-key-file）。setup 不会静默降级。"
	case err.Status == 404 || err.Code == "resource.not_found":
		return fmt.Sprintf("连接器 %s 不存在或当前账户无权为其签发证书（非所有者）。复用与签发必须使用连接器所有者的数据源账户。", connectorID)
	case err.Code == "auth.password_change_required":
		return "当前账户必须先修改密码才能签发证书；请先登录中心修改密码，或不带 --pat 交互运行 setup 完成改密后重新登录。"
	case err.Code == "auth.account_disabled":
		return "当前账户已停用，无法签发证书。"
	case err.Status == 401:
		return fmt.Sprintf("认证失败（%s）；请检查 PAT / 登录状态后重试。", formatHTTPError(err))
	case err.Code == "validation.failed" || err.Code == "version.unsupported":
		return fmt.Sprintf("证书签发请求被中心拒绝（%s）；请检查请求字段与契约版本。", formatHTTPError(err))
	default:
		return fmt.Sprintf("证书签发失败（%s）；未写入证书或配置。", formatHTTPError(err))
	}
}

func mapIssueError(err error, connectorID string, requestedSANs []string) error {
	var he *setupHTTPError
	if errors.As(err, &he) {
		return setupErrorf(1, "%s", certificateIssueErrorMessage(he, connectorID, requestedSANs))
	}
	var ne *setupNetworkError
	if errors.As(err, &ne) {
		return setupErrorf(1, "证书签发请求失败：%s；未写入证书或配置", describeNetworkFailure(ne))
	}
	var pe *setupProtocolError
	if errors.As(err, &pe) {
		return setupErrorf(1, "证书签发响应无法解析：%s；未写入证书或配置", pe.Message)
	}
	return err
}

// ---------------------------------------------------------------------------
// Artifact commit and summary
// ---------------------------------------------------------------------------

type artifact struct {
	path    string
	content string
	label   string
}

func removeLegacySkills(layout setupLayout) {
	_ = os.RemoveAll(filepath.Join(layout.installDir, "skills"))
}

func commitArtifacts(artifacts []artifact, storageDir string) error {
	if err := os.MkdirAll(storageDir, 0o700); err != nil {
		return setupErrorf(2, "无法创建存储目录 %s；未写入配置", storageDir)
	}
	type pending struct {
		artifact artifact
		temp     string
	}
	pendings := make([]pending, 0, len(artifacts))
	cleanup := func() {
		for _, item := range pendings {
			if item.temp != "" {
				_ = os.Remove(item.temp)
			}
		}
	}
	writeFailure := func() error {
		cleanup()
		return setupErrorf(2, "写入配置/秘密文件失败；若中心侧已创建 PAT 或连接器，请撤销 PAT 或重置连接器凭据后重试")
	}
	for _, item := range artifacts {
		if err := os.MkdirAll(filepath.Dir(item.path), 0o700); err != nil {
			return writeFailure()
		}
		temp := fmt.Sprintf("%s.tmp-%d-%s", item.path, os.Getpid(), randomHex(4))
		file, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return writeFailure()
		}
		if _, err := file.WriteString(item.content); err != nil {
			_ = file.Close()
			_ = os.Remove(temp)
			return writeFailure()
		}
		if err := file.Sync(); err != nil {
			_ = file.Close()
			_ = os.Remove(temp)
			return writeFailure()
		}
		if err := file.Close(); err != nil {
			_ = os.Remove(temp)
			return writeFailure()
		}
		if err := os.Chmod(temp, 0o600); err != nil {
			_ = os.Remove(temp)
			return writeFailure()
		}
		pendings = append(pendings, pending{artifact: item, temp: temp})
	}
	for i := range pendings {
		if err := os.Rename(pendings[i].temp, pendings[i].artifact.path); err != nil {
			return writeFailure()
		}
		pendings[i].temp = ""
	}
	seenDirs := map[string]bool{}
	for _, item := range artifacts {
		dir := filepath.Dir(item.path)
		if seenDirs[dir] {
			continue
		}
		seenDirs[dir] = true
		if handle, err := os.Open(dir); err == nil {
			_ = handle.Sync()
			_ = handle.Close()
		}
	}
	return nil
}

type systemTrustSummary struct {
	state   string // already_trusted | installed | skipped | declined | not_installed
	store   string
	message string
	manual  string
}

func (s *systemTrustSummary) label() string {
	switch s.state {
	case "already_trusted":
		return "已信任"
	case "installed":
		return "已安装"
	case "skipped":
		return "已跳过"
	default:
		return "未安装"
	}
}

func (s *systemTrustSummary) installEnvState() string {
	switch s.state {
	case "already_trusted":
		return "trusted"
	case "installed":
		return "installed"
	case "skipped":
		return "skipped"
	case "declined":
		return "declined"
	default:
		return "not_installed"
	}
}

func (s *systemTrustSummary) showManual() bool {
	return s.manual != "" && (s.state == "not_installed" || s.state == "declined" || s.state == "skipped")
}

type summaryInput struct {
	centerURL         string
	layout            setupLayout
	storageDir        string
	trusted           *trustedCA
	connectorID       string
	connectorCreated  bool
	username          string
	publicFetchOrigin string
	externalIP        string
	connectorDomain   string
	hostsHint         string
	tlsInfo           *validatedCertificate
	tlsMode           string
	mcpPort           int
	systemTrust       *systemTrustSummary
}

func buildSummary(input summaryInput) string {
	lines := []string{}
	lines = append(lines, "Setup 完成。")
	lines = append(lines, fmt.Sprintf("  中心:        %s", input.centerURL))
	lines = append(lines, fmt.Sprintf("  配置:        %s (0600)", input.layout.configPath))
	lines = append(lines, fmt.Sprintf("  PAT 文件:    %s (0600) — 由 agent CLI 从工作根读取，无需传入命令行", input.layout.patOutputFile))
	if input.trusted.writeFile {
		lines = append(lines, fmt.Sprintf("  CA 文件:     %s (0600) — SHA-256 %s", input.layout.caOutputFile, input.trusted.fingerprint))
	} else {
		lines = append(lines, fmt.Sprintf("  CA 信任:     系统信任库（未写入 ca_cert_file）— SHA-256 %s", input.trusted.fingerprint))
	}
	modeLabel := "自动签发"
	if input.tlsMode == "existing" {
		modeLabel = "已有证书"
	}
	lines = append(lines, fmt.Sprintf("  TLS 证书:    %s (0600) — %s；SAN: %s；有效期至 %s", input.layout.tlsCertOutputFile, modeLabel, strings.Join(input.tlsInfo.sans, ", "), input.tlsInfo.notAfter.UTC().Format(time.RFC3339)))
	lines = append(lines, fmt.Sprintf("  TLS 私钥:    %s (0600)", input.layout.tlsKeyOutputFile))
	lines = append(lines, fmt.Sprintf("  存储目录:    %s", input.storageDir))
	lines = append(lines, fmt.Sprintf("  MCP 地址:    %s（仅本机 HTTP 回环；无需 CA）", mcpEndpointURL(input.mcpPort)))
	lines = append(lines, fmt.Sprintf("  对外取数:    %s", fetchURLFromOrigin(input.publicFetchOrigin)))
	lines = append(lines, fmt.Sprintf("  对外 IP:     %s", input.externalIP))
	lines = append(lines, fmt.Sprintf("  自动域名:    %s（可选；需要在客户端添加 hosts 解析）", input.connectorDomain))
	lines = append(lines, fmt.Sprintf("  hosts 提示:  %s", input.hostsHint))
	connectorAction := "新建"
	if !input.connectorCreated {
		connectorAction = "复用"
	}
	lines = append(lines, fmt.Sprintf("  连接器:      %s（%s）；账户 <%s>", input.connectorID, connectorAction, input.username))
	if input.trusted.source == "system" {
		lines = append(lines, "  系统信任:    使用系统信任库作为 CA 来源（无需再安装）")
	} else if input.systemTrust != nil {
		lines = append(lines, fmt.Sprintf("  系统信任:    %s — %s", input.systemTrust.label(), input.systemTrust.message))
		if input.systemTrust.showManual() {
			lines = append(lines, fmt.Sprintf("              手工命令: %s", input.systemTrust.manual))
		}
	} else {
		lines = append(lines, "  系统信任:    未安装（未执行系统信任检查或安装）")
	}
	lines = append(lines, "")
	workRoot := filepath.Dir(input.layout.configPath)
	lines = append(lines, "下一步：")
	lines = append(lines, "  启动连接器服务（setup 不会自动启动）：")
	lines = append(lines, fmt.Sprintf("    feedstock-connector serve --config \"%s\"", input.layout.configPath))
	lines = append(lines, "  数据接入（宿主机 agent CLI；--work-root 为数据目录，凭据由 CLI 从工作根自行读取）：")
	lines = append(lines, fmt.Sprintf("    feedstock-connector-agent --work-root \"%s\" guide", workRoot))
	lines = append(lines, fmt.Sprintf("    feedstock-connector-agent --work-root \"%s\" validate --request <request.json>", workRoot))
	lines = append(lines, fmt.Sprintf("    feedstock-connector-agent --work-root \"%s\" ingest --request <request.json>", workRoot))
	lines = append(lines, "  下载已授权文件（宿主机 agent CLI，使用同一工作根）：")
	lines = append(lines, fmt.Sprintf("    feedstock-connector-agent --work-root \"%s\" download --project-id <uuid> --file-id <uuid> --out <path>", workRoot))
	lines = append(lines, "  本地 MCP 客户端配置（HTTP 回环，无需 CA）：")
	lines = append(lines, "    feedstock-connector mcp config --client")
	lines = append(lines, "  如需浏览器/HTTPS 客户端信任部署 CA（MCP 不需要）：")
	lines = append(lines, "    feedstock-connector ca trust")
	return strings.Join(lines, "\n") + "\n"
}

// configFile is the exact connector.json document written by setup.
type configFile struct {
	ConnectorID         string   `json:"connector_id"`
	Credential          string   `json:"credential"`
	CenterURL           string   `json:"center_url"`
	CACertFile          string   `json:"ca_cert_file,omitempty"`
	ListenHost          string   `json:"listen_host"`
	ListenPort          int      `json:"listen_port"`
	MCPListenPort       int      `json:"mcp_listen_port"`
	TLSCertFile         string   `json:"tls_cert_file"`
	TLSKeyFile          string   `json:"tls_key_file"`
	PublicFetchOrigin   string   `json:"public_fetch_origin"`
	ExternalIP          string   `json:"external_ip"`
	ExtraSANs           []string `json:"extra_sans"`
	LocalAPIURL         string   `json:"local_api_url"`
	StorageDir          string   `json:"storage_dir"`
	AllowedOrigins      []string `json:"allowed_origins"`
	SoftwareVersion     string   `json:"software_version"`
	HeartbeatIntervalMS int      `json:"heartbeat_interval_ms"`
}

// ---------------------------------------------------------------------------
// Main setup flow
// ---------------------------------------------------------------------------

func executeSetup(o *runOptions, p *prompter, args *setupArgs) error {
	canPrompt := p.canPrompt

	// --- install directory and layout
	installDirInput := args.installDir
	if installDirInput == "" && args.configPath == "" && o.dataDir == "" && canPrompt {
		answer, err := p.withDefault("安装目录（install-dir）", o.cwd)
		if err != nil {
			return err
		}
		installDirInput = answer
	}
	layoutArgs := *args
	if installDirInput != "" && args.installDir == "" {
		layoutArgs.installDir = installDirInput
	}
	layout := resolveSetupLayout(o, &layoutArgs)
	existing := readExistingSetupConfig(layout)

	// --- center URL
	centerInput := args.centerURL
	if centerInput == "" {
		if value, ok := o.envLookup("FEEDSTOCK_CENTER_URL"); ok {
			centerInput = value
		}
	}
	if centerInput == "" {
		defaultURL := existing.centerURL
		if defaultURL == "" {
			defaultURL = DefaultCenterURL
		}
		answer, err := p.centerURL(defaultURL)
		if err != nil {
			return err
		}
		centerInput = answer
	}
	centerURL, err := normalizeCenterURL(centerInput)
	if err != nil {
		return err
	}
	if parsedCenter, parseErr := url.Parse(centerURL); parseErr == nil {
		host := parsedCenter.Hostname()
		if host != "localhost" && host != "127.0.0.1" && host != "::1" && net.ParseIP(host) == nil {
			o.stdoutf("中心域名 %s 需要客户端能够解析；如使用 hosts 映射，请添加一条中心 IP 到该域名的解析。%s\n", host, hostsFileHint(o.platform))
		}
	}

	// --- listen and MCP ports
	listenHostInput := args.listenHost
	if listenHostInput == "" && canPrompt {
		defaultHost := existing.listenHost
		if defaultHost == "" {
			defaultHost = DefaultListenHost
		}
		answer, err := p.withDefault("监听地址（listen_host）", defaultHost)
		if err != nil {
			return err
		}
		listenHostInput = answer
	}
	if listenHostInput == "" {
		listenHostInput = existing.listenHost
	}
	if listenHostInput == "" {
		listenHostInput = DefaultListenHost
	}
	listenHost, err := normalizeListenHost(listenHostInput)
	if err != nil {
		return err
	}

	defaultListenPort := DefaultListenPortLinux
	if o.platform == "windows" {
		defaultListenPort = DefaultListenPortWindows
	}
	var listenPort int
	switch {
	case args.listenPort != nil:
		listenPort = *args.listenPort
	case canPrompt:
		defaultPort := defaultListenPort
		if existing.listenPort != nil {
			defaultPort = *existing.listenPort
		}
		answer, err := p.withDefault("监听端口（listen_port）", strconv.Itoa(defaultPort))
		if err != nil {
			return err
		}
		port, parseErr := parseIntOption(answer, "监听端口", 1, 65535)
		if parseErr != nil {
			return setupErrorf(2, "%s", parseErr.Error())
		}
		listenPort = port
	case existing.listenPort != nil:
		listenPort = *existing.listenPort
	default:
		listenPort = defaultListenPort
	}

	savedMCPPort := 0
	if existing.mcpListenPort != nil && *existing.mcpListenPort != listenPort {
		savedMCPPort = *existing.mcpListenPort
	}
	derivedMCP, derivedOK := config.DeriveMCPListenPort(listenPort)
	var mcpPort int
	switch {
	case args.mcpPort != nil:
		if *args.mcpPort == listenPort {
			return setupErrorf(2, "MCP 端口不能与连接器监听端口相同（%d）：请使用 --mcp-port 指定其他端口", listenPort)
		}
		mcpPort = *args.mcpPort
	case envMcpPortPresent(o):
		raw, _ := o.envLookup("CONNECTOR_MCP_PORT")
		parsed, parseErr := parseIntOption(raw, "CONNECTOR_MCP_PORT", 1, 65535)
		if parseErr != nil {
			return setupErrorf(2, "%s", parseErr.Error())
		}
		if parsed == listenPort {
			return setupErrorf(2, "CONNECTOR_MCP_PORT 不能与连接器监听端口相同（%d）：请指定其他端口", listenPort)
		}
		mcpPort = parsed
	case canPrompt:
		fallbackDefault := 0
		if savedMCPPort != 0 {
			fallbackDefault = savedMCPPort
		} else if derivedOK {
			fallbackDefault = derivedMCP
		}
		for attempt := 0; attempt < 5 && mcpPort == 0; attempt++ {
			var answer string
			var promptErr error
			if fallbackDefault != 0 {
				answer, promptErr = p.withDefault("MCP HTTP 回环端口（mcp_listen_port，仅绑定 127.0.0.1）", strconv.Itoa(fallbackDefault))
			} else {
				answer, promptErr = p.required("MCP HTTP 回环端口（mcp_listen_port，仅绑定 127.0.0.1；listen_port + 1 超出范围，请显式指定）: ", "需要 MCP 端口")
			}
			if promptErr != nil {
				return promptErr
			}
			candidate, parseErr := parseIntOption(answer, "MCP 端口", 1, 65535)
			if parseErr != nil {
				o.stdoutf("%s，请重试。\n", parseErr.Error())
				continue
			}
			if candidate == listenPort {
				o.stdoutf("MCP 端口不能与连接器监听端口相同（%d），请重试。\n", listenPort)
				continue
			}
			if portErr := assertPortAvailable(MCPLoopbackHost, candidate, "MCP HTTP 回环端口", "--mcp-port", "--mcp-port"); portErr != nil {
				o.stdoutf("%s\n", portErr.Error())
				continue
			}
			mcpPort = candidate
		}
		if mcpPort == 0 {
			return setupErrorf(2, "未提供可用的 MCP 端口：请使用 --mcp-port 或 CONNECTOR_MCP_PORT 指定 1..65535 的可用端口")
		}
	case savedMCPPort != 0:
		mcpPort = savedMCPPort
	case derivedOK:
		mcpPort = derivedMCP
	default:
		return setupErrorf(2, "无法推导 MCP 端口：listen_port=%d 时 listen_port + 1 超出 1..65535；请使用 --mcp-port 或 CONNECTOR_MCP_PORT 指定", listenPort)
	}

	// --- advanced fields: derived defaults, overridable by flags (or existing config)
	externalIPInput := args.externalIP
	if externalIPInput == "" {
		externalIPInput = existing.externalIP
	}
	if externalIPInput == "" {
		externalIPInput = DefaultExternalIP
	}
	externalIP, err := normalizeExternalIP(externalIPInput)
	if err != nil {
		return err
	}
	publicInput := args.publicFetchOrigin
	if publicInput == "" {
		publicInput = existing.publicFetchOrigin
	}
	if publicInput == "" {
		publicInput = defaultPublicFetchOrigin(externalIP, listenPort)
	}
	publicFetchOrigin, err := normalizePublicFetchOrigin(publicInput)
	if err != nil {
		return err
	}
	extraSANs := []string{}
	if args.extraSANs != nil {
		normalized, err := normalizeExtraSANs(args.extraSANs)
		if err != nil {
			return err
		}
		extraSANs = normalized
	} else if existing.extraSANs != nil {
		extraSANs = existing.extraSANs
	}
	localAPIInput := args.localAPIURL
	if localAPIInput == "" {
		localAPIInput = existing.localAPIURL
	}
	if localAPIInput == "" {
		localAPIInput = defaultLocalAPIURL(listenHost, listenPort)
	}
	localAPIURL, err := normalizeLocalAPIURL(localAPIInput)
	if err != nil {
		return err
	}
	if args.allowedOrigins != nil {
		if _, err := parseAllowedOrigins(args.allowedOrigins); err != nil {
			return err
		}
	}

	// Validate endpoint/SAN scope before contacting the center. The connector ID
	// (and its automatic domain) is only known after connector creation.
	earlyDomain := "00000000." + ConnectorDomainSuffix
	if parsedPublic, parseErr := url.Parse(publicFetchOrigin); parseErr == nil {
		if publicHost, ok := config.NormalizeHost(parsedPublic.Hostname()); ok && publicHost.Kind == "dns" && isConnectorDomainCandidate(publicHost.Value) {
			earlyDomain = publicHost.Value
		}
	}
	if _, err := deriveSubjectAltNames(sanInput{
		publicFetchOrigin: publicFetchOrigin, connectorDomain: earlyDomain, externalIP: externalIP,
		listenHost: listenHost, localAPIURL: localAPIURL, extraSANs: extraSANs,
	}); err != nil {
		return setupErrorf(2, "%s", err.Error())
	}

	storageDir := layout.storageDir
	if args.storageDir == "" && existing.storageDir != "" {
		storageDir = existing.storageDir
	}
	softwareVersionInput := args.softwareVersion
	if softwareVersionInput == "" {
		softwareVersionInput = existing.softwareVersion
	}
	if softwareVersionInput == "" {
		softwareVersionInput = o.releaseVersion
	}
	softwareVersion, err := validateSoftwareVersion(softwareVersionInput)
	if err != nil {
		return err
	}
	heartbeat := DefaultHeartbeatIntervalMS
	if args.heartbeatIntervalMS != nil {
		heartbeat = *args.heartbeatIntervalMS
	} else if existing.heartbeatInterval != nil {
		heartbeat = *existing.heartbeatInterval
	}

	// --- local preflight before contacting the center
	if err := preflightLocalTargets(layout, storageDir, false); err != nil {
		return err
	}
	if err := assertPortAvailable(listenHost, listenPort, "监听端口", "--listen-port", "--listen-host"); err != nil {
		return err
	}
	if err := assertPortAvailable(MCPLoopbackHost, mcpPort, "MCP HTTP 回环端口", "--mcp-port", "--mcp-port"); err != nil {
		return err
	}

	// --- CA trust bootstrap
	trusted, err := acquireTrustedCA(o, p, args, centerURL, existing.caCertFile)
	if err != nil {
		return err
	}
	if trusted.writeFile {
		if err := assertFileTargetUsable(layout.caOutputFile, "CA 文件"); err != nil {
			return err
		}
	}
	if err := assertDistinctArtifactPaths(layout, trusted.writeFile); err != nil {
		return err
	}

	// --- browser origins: defaults derive from the center certificate SANs
	certOrigins := centerOriginsFromCert(centerURL, trusted.centerCert)
	defaultOrigins := make([]string, 0, len(existing.allowedOrigins)+len(certOrigins))
	seenOrigins := map[string]bool{}
	for _, origin := range append(append([]string{}, existing.allowedOrigins...), certOrigins...) {
		if !seenOrigins[origin] {
			seenOrigins[origin] = true
			defaultOrigins = append(defaultOrigins, origin)
		}
	}
	var allowedOrigins []string
	if args.allowedOrigins != nil {
		allowedOrigins, err = parseAllowedOrigins(args.allowedOrigins)
		if err != nil {
			return err
		}
	} else {
		allowedOrigins = defaultOrigins
	}

	// --- system trust decision (inspect first; failure never aborts setup)
	decision := ""
	var inspection *SystemTrustInspection
	skipManual := ""
	skipStore := ""
	if trusted.writeFile {
		if args.installSystemCA == "no" {
			decision = "skip"
			target := detectSystemTrustTarget(o.trustEnv(o.isElevated()), layout.caOutputFile)
			skipManual = target.Manual
			skipStore = target.Store
		} else {
			trustEnv := o.trustEnv(o.isElevated())
			insp := inspectSystemTrust(trustEnv, layout.caOutputFile, trusted.caPEM)
			inspection = &insp
			if insp.Status == "trusted" {
				o.stdoutf("系统信任: 部署 CA 已受系统信任（%s），无需安装。\n", insp.Store)
				decision = "already"
			} else if args.installSystemCA == "yes" {
				decision = "install"
			} else if canPrompt {
				answer, err := p.term.Prompt("系统信任：未检测到部署 CA 已受信任。是否尝试把部署 CA 安装到系统信任库？（默认是；可能需要 root/管理员权限）[Y/n]: ")
				if err != nil {
					return promptError(err)
				}
				lower := strings.ToLower(strings.TrimSpace(answer))
				if lower == "" || lower == "y" || lower == "yes" || lower == "是" {
					decision = "install"
				} else {
					decision = "declined"
				}
			} else {
				decision = "install"
			}
		}
	}

	// --- TLS source decision and reading of caller-provided cert/key
	tlsMode := "issue"
	tlsCertPath := args.tlsCertFile
	tlsKeyPath := args.tlsKeyFile
	if args.tlsCertFile != "" || args.tlsKeyFile != "" {
		tlsMode = "existing"
	} else if canPrompt {
		existingTLSReady := existing.tlsCertFile != "" && existing.tlsKeyFile != ""
		if existingTLSReady {
			choice, err := p.choice("TLS 证书来源", []choiceOption{
				{value: "reuse", label: "复用安装目录中的已有证书（默认）"},
				{value: "issue", label: "自动向部署 CA 申请/续期证书"},
				{value: "existing", label: "使用其他已有证书和私钥"},
			}, 0)
			if err != nil {
				return err
			}
			switch choice {
			case "reuse":
				tlsMode = "existing"
				tlsCertPath = existing.tlsCertFile
				tlsKeyPath = existing.tlsKeyFile
			case "issue":
				tlsMode = "issue"
			default:
				tlsMode = "existing"
			}
		} else {
			choice, err := p.choice("TLS 证书来源", []choiceOption{
				{value: "issue", label: "自动向部署 CA 申请证书（默认）"},
				{value: "existing", label: "使用已有证书和私钥（组织 CA 预签或手动签发）"},
			}, 0)
			if err != nil {
				return err
			}
			if choice == "existing" {
				tlsMode = "existing"
			} else {
				tlsMode = "issue"
			}
		}
	}
	var existingCertPEM, existingKeyPEM string
	if tlsMode == "existing" {
		if tlsCertPath == "" || tlsKeyPath == "" {
			if !canPrompt {
				return setupErrorf(2, "使用已有 TLS 证书时必须同时提供 --tls-cert-file 与 --tls-key-file")
			}
			if tlsCertPath == "" {
				value, err := p.required("TLS 证书文件路径: ", "需要 TLS 证书文件路径")
				if err != nil {
					return err
				}
				tlsCertPath = value
			}
			if tlsKeyPath == "" {
				value, err := p.required("TLS 私钥文件路径: ", "需要 TLS 私钥文件路径")
				if err != nil {
					return err
				}
				tlsKeyPath = value
			}
		}
		existingCertPEM, err = readUTF8File(o, tlsCertPath, "TLS 证书文件")
		if err != nil {
			return err
		}
		existingKeyPEM, err = readUTF8File(o, tlsKeyPath, "TLS 私钥文件")
		if err != nil {
			return err
		}
	}

	// --- connector identity (create vs reuse)
	connectorID := strings.TrimSpace(args.connectorID)
	var connectorCredential string
	if args.connectorCredential != "" {
		connectorCredential, err = validateCredentialValue(args.connectorCredential)
		if err != nil {
			return err
		}
	} else if args.connectorCredentialFile != "" {
		connectorCredential, err = readCredentialFile(o, args.connectorCredentialFile)
		if err != nil {
			return err
		}
	}
	if connectorID != "" {
		connectorID, err = validateConnectorID(connectorID)
		if err != nil {
			return err
		}
		if connectorCredential == "" {
			if canPrompt {
				value, promptErr := p.secretRequired("连接器凭据（fsc_...，不回显）: ", "复用已有连接器需要连接器凭据")
				if promptErr != nil {
					return promptErr
				}
				connectorCredential, err = validateCredentialValue(value)
				if err != nil {
					return err
				}
			} else {
				return setupErrorf(2, "复用已有连接器需要同时提供 --connector-id 与 --connector-credential（或 --connector-credential-file）")
			}
		}
	} else if connectorCredential != "" {
		if canPrompt {
			value, promptErr := p.required("connector_id（UUID）: ", "需要 connector_id")
			if promptErr != nil {
				return promptErr
			}
			connectorID, err = validateConnectorID(value)
			if err != nil {
				return err
			}
		} else {
			return setupErrorf(2, "提供连接器凭据时必须同时提供 --connector-id")
		}
	} else if canPrompt {
		if existing.connectorID != "" && existing.connectorCredential != "" {
			choice, err := p.choice("连接器身份", []choiceOption{
				{value: "reuse", label: "复用安装目录中的已有连接器（connector_id + 凭据，默认）"},
				{value: "create", label: "新建连接器（生成新的连接器身份与凭据）"},
			}, 0)
			if err != nil {
				return err
			}
			if choice == "reuse" {
				connectorID = existing.connectorID
				connectorCredential = existing.connectorCredential
				o.stdoutf("复用安装目录中的连接器: %s\n", connectorID)
			}
		} else {
			choice, err := p.choice("连接器身份", []choiceOption{
				{value: "create", label: "新建连接器（默认）"},
				{value: "reuse", label: "复用已有连接器（connector_id + 凭据）"},
			}, 0)
			if err != nil {
				return err
			}
			if choice == "reuse" {
				value, promptErr := p.required("connector_id（UUID）: ", "需要 connector_id")
				if promptErr != nil {
					return promptErr
				}
				connectorID, err = validateConnectorID(value)
				if err != nil {
					return err
				}
				secret, promptErr := p.secretRequired("连接器凭据（fsc_...，不回显）: ", "需要连接器凭据")
				if promptErr != nil {
					return promptErr
				}
				connectorCredential, err = validateCredentialValue(secret)
				if err != nil {
					return err
				}
			}
		}
	} else if existing.connectorID != "" && existing.connectorCredential != "" {
		connectorID = existing.connectorID
		connectorCredential = existing.connectorCredential
	}
	reuseConnector := connectorID != ""

	// --- PAT source
	var patToken string
	loginRequested := args.username != ""
	if !loginRequested {
		_, loginRequested = o.envLookup("FEEDSTOCK_USERNAME")
	}
	switch {
	case args.pat != "":
		patToken, err = validatePATValue(args.pat, "PAT")
		if err != nil {
			return err
		}
	case args.patFile != "":
		patToken, err = readPATFile(o, args.patFile)
		if err != nil {
			return err
		}
	case envPresent(o, "FEEDSTOCK_PAT"):
		value, _ := o.envLookup("FEEDSTOCK_PAT")
		patToken, err = validatePATValue(value, "PAT")
		if err != nil {
			return err
		}
	case envPresent(o, "FEEDSTOCK_PAT_FILE"):
		value, _ := o.envLookup("FEEDSTOCK_PAT_FILE")
		patToken, err = readPATFile(o, value)
		if err != nil {
			return err
		}
	case canPrompt:
		options := []choiceOption{
			{value: "login", label: "登录后创建新 PAT（默认）"},
			{value: "file", label: "从文件读取已有 PAT"},
			{value: "paste", label: "直接粘贴已有 PAT"},
		}
		if existing.patFileExists {
			options = []choiceOption{
				{value: "file", label: "复用安装目录中的 PAT 文件（默认）"},
				{value: "login", label: "登录后创建新 PAT"},
				{value: "paste", label: "直接粘贴已有 PAT"},
			}
		}
		source, err := p.choice("PAT 来源", options, 0)
		if err != nil {
			return err
		}
		switch source {
		case "file":
			filePath := layout.patOutputFile
			if !existing.patFileExists {
				filePath, err = p.required("PAT 文件路径: ", "需要 PAT 文件路径")
				if err != nil {
					return err
				}
			}
			patToken, err = readPATFile(o, filePath)
			if err != nil {
				return err
			}
		case "paste":
			value, promptErr := p.secretRequired("粘贴 PAT（不回显）: ", "需要 PAT")
			if promptErr != nil {
				return promptErr
			}
			patToken, err = validatePATValue(value, "PAT")
			if err != nil {
				return err
			}
		}
	case existing.patFileExists && !loginRequested:
		patToken, err = readPATFile(o, layout.patOutputFile)
		if err != nil {
			return err
		}
	}

	// --- login credentials
	username := args.username
	if username == "" {
		if value, ok := o.envLookup("FEEDSTOCK_USERNAME"); ok {
			username = value
		}
	}
	needsLogin := patToken == ""
	var password string
	if needsLogin {
		if !canPrompt && username == "" {
			return setupErrorf(2, "缺少用户凭据：请提供 --pat / --pat-file（或 FEEDSTOCK_PAT / FEEDSTOCK_PAT_FILE），或提供 --username 与 --password-file/--password-stdin 以登录创建 PAT")
		}
		if strings.TrimSpace(username) == "" {
			value, err := p.required("中心用户名（连接器所属数据源账户）: ", "需要登录时请提供 --username")
			if err != nil {
				return err
			}
			username = value
		}
		username = strings.TrimSpace(username)
		switch {
		case args.passwordStdin:
			data, readErr := io.ReadAll(o.stdin)
			if readErr != nil {
				return setupErrorf(2, "无法读取 stdin 中的密码")
			}
			raw := stripTrailingNewlines(string(data))
			if raw == "" {
				return setupErrorf(2, "stdin 中的密码为空")
			}
			if strings.ContainsAny(raw, "\r\n\x00") {
				return setupErrorf(2, "stdin 中只能包含单行密码")
			}
			password = raw
		case args.passwordFile != "":
			password, err = readSecretFromFile(o, args.passwordFile, "密码文件")
			if err != nil {
				return err
			}
		case canPrompt:
			password, err = p.secretRaw("密码（不回显）: ", "非交互模式需要登录密码：请提供 --password-file 或 --password-stdin")
			if err != nil {
				return err
			}
		default:
			return setupErrorf(2, "非交互模式需要登录密码：请提供 --password-file <path> 或 --password-stdin")
		}
	}

	client, err := newSetupCenterClient(centerURL, trusted.tlsCA)
	if err != nil {
		return setupErrorf(2, "%s", err.Error())
	}
	var actingUser centerUser
	var actingAuth setupAuth
	patCreatedName := ""
	ownerVerified := false
	if patToken != "" {
		o.stdoutf("使用已有 PAT：请确认该 PAT 属于连接器所属数据源账户（setup 会校验连接器所有者与 PAT 账户一致）。\n")
		user, meErr := client.me(o.ctx, setupAuth{bearer: patToken})
		if meErr != nil {
			return mapPATValidationError(meErr)
		}
		actingUser = user
		actingAuth = setupAuth{bearer: patToken}
	} else {
		o.stdoutf("提示：请使用连接器所属数据源账户登录中心（连接器与 PAT 都归属该账户）；不要使用管理员账号或共享服务账号。setup 不会保存密码。\n")
		loginCtx, loginErr := loginWithPassword(o, p, client, username, password, args.newPasswordFile)
		if loginErr != nil {
			return loginErr
		}
		actingUser = loginCtx.user
		sessionAuth := setupAuth{cookie: loginCtx.sessionCookie}
		if reuseConnector {
			if _, ownerErr := verifyConnectorOwner(o, client, sessionAuth, connectorID, actingUser); ownerErr != nil {
				return ownerErr
			}
			ownerVerified = true
		}
		patName := args.patName
		if patName == "" {
			patName = defaultPATName(o.hostname)
		}
		patName, err = validatePATName(patName)
		if err != nil {
			return err
		}
		createdPAT, patErr := client.createPAT(o.ctx, sessionAuth, patName)
		if patErr != nil {
			return mapCreatePATError(patErr)
		}
		patToken = createdPAT.Token
		patCreatedName = createdPAT.Name
		actingAuth = setupAuth{bearer: patToken}
		o.stdoutf("已创建命名 PAT「%s」（有效期至 %s）；PAT 将写入 %s（不显示 token）。\n", createdPAT.Name, createdPAT.ExpiresAt, layout.patOutputFile)
	}

	if actingUser.IsAdmin {
		o.stdoutf("提示：当前账户是系统管理员。setup 不会转移连接器所有权或获取他人凭据；请确认你使用的是连接器所属数据源账户，而不是用管理员账号代替数据所有者。\n")
	}

	// --- connector identity: reuse requires owner == acting user, even for administrators
	connectorCreated := false
	if reuseConnector {
		if connectorCredential == "" {
			return setupErrorf(2, "缺少连接器凭据")
		}
		if !ownerVerified {
			if _, ownerErr := verifyConnectorOwner(o, client, actingAuth, connectorID, actingUser); ownerErr != nil {
				return ownerErr
			}
		}
		o.stdoutf("复用连接器 %s（所有者与当前账户一致）。\n", connectorID)
	} else {
		created, createErr := client.createConnector(o.ctx, actingAuth)
		if createErr != nil {
			return mapCreateConnectorError(createErr, patCreatedName)
		}
		connectorID = created.Connector.ConnectorID
		if !uuidPattern.MatchString(connectorID) {
			return setupErrorf(1, "中心返回的 connector_id 不是 UUID")
		}
		connectorID = strings.ToLower(connectorID)
		connectorCredential, err = validateCredentialValue(created.Credential)
		if err != nil {
			return setupErrorf(1, "中心返回的连接器凭据格式无效")
		}
		connectorCreated = true
		o.stdoutf("已创建连接器 %s；凭据已写入 connector.json（不显示凭据）。\n", connectorID)
	}
	if connectorCredential == "" {
		return setupErrorf(2, "缺少连接器凭据")
	}
	if patToken == "" {
		return setupErrorf(2, "缺少 PAT")
	}
	if connectorID == "" {
		return setupErrorf(2, "缺少连接器身份")
	}

	// --- certificate SANs (connector ID is now known)
	connectorDomain := connectorDomainFor(connectorID)
	sans, err := deriveSubjectAltNames(sanInput{
		publicFetchOrigin: publicFetchOrigin, connectorDomain: connectorDomain, externalIP: externalIP,
		listenHost: listenHost, localAPIURL: localAPIURL, extraSANs: extraSANs,
	})
	if err != nil {
		return setupErrorf(2, "%s", err.Error())
	}
	o.stdoutf("证书 SAN（自动派生，无需填写）：%s\n", strings.Join(sans, ", "))

	// --- TLS material
	var tlsCertPEM, tlsKeyPEM string
	var tlsInfo *validatedCertificate
	if tlsMode == "existing" {
		info, validateErr := validateExistingCertificate(validateExistingInput{
			certificatePEM: existingCertPEM, privateKeyPEM: existingKeyPEM,
			caPEM: trusted.caPEM, requiredSANs: sans, now: o.now,
		})
		if validateErr != nil {
			return setupErrorf(2, "已有 TLS 证书校验失败：%s；未写入任何配置", validateErr.Error())
		}
		tlsInfo = info
		tlsCertPEM = strings.TrimRight(existingCertPEM, " \t\r\n") + "\n"
		tlsKeyPEM = strings.TrimRight(existingKeyPEM, " \t\r\n") + "\n"
		o.stdoutf("已有 TLS 证书校验通过（SHA-256 %s）；SAN: %s\n", info.leafFingerprint, strings.Join(info.sans, ", "))
	} else {
		pair, keyErr := generateTLSKeyPair()
		if keyErr != nil {
			return setupErrorf(1, "生成 TLS 密钥对失败")
		}
		response, issueErr := client.issueCertificate(o.ctx, actingAuth, connectorID, map[string]any{
			"schema_version":    "1",
			"public_key_pem":    pair.publicKeyPEM,
			"subject_alt_names": sans,
		})
		if issueErr != nil {
			return mapIssueError(issueErr, connectorID, sans)
		}
		info, validateErr := validateIssuedCertificate(validateIssuedInput{
			response: response, trustedCAPEM: trusted.caPEM, expectedSANs: sans,
			privateKeyPEM: pair.privateKeyPEM, now: o.now,
		})
		if validateErr != nil {
			return setupErrorf(1, "签发的证书校验失败：%s；已中止，未写入证书或配置", validateErr.Error())
		}
		tlsInfo = info
		tlsCertPEM = info.certificatePEM
		tlsKeyPEM = pair.privateKeyPEM
		o.stdoutf("已向部署 CA 申请并校验证书（SHA-256 %s）；有效期至 %s。\n", info.leafFingerprint, info.notAfter.UTC().Format(time.RFC3339))
	}

	// --- build and locally validate connector.json before writing
	rawConfig := configFile{
		ConnectorID:         connectorID,
		Credential:          connectorCredential,
		CenterURL:           centerURL,
		ListenHost:          listenHost,
		ListenPort:          listenPort,
		MCPListenPort:       mcpPort,
		TLSCertFile:         layout.tlsCertOutputFile,
		TLSKeyFile:          layout.tlsKeyOutputFile,
		PublicFetchOrigin:   publicFetchOrigin,
		ExternalIP:          externalIP,
		ExtraSANs:           extraSANs,
		LocalAPIURL:         localAPIURL,
		StorageDir:          storageDir,
		AllowedOrigins:      allowedOrigins,
		SoftwareVersion:     softwareVersion,
		HeartbeatIntervalMS: heartbeat,
	}
	if trusted.writeFile {
		rawConfig.CACertFile = layout.caOutputFile
	}
	if rawConfig.ExtraSANs == nil {
		rawConfig.ExtraSANs = []string{}
	}
	if rawConfig.AllowedOrigins == nil {
		rawConfig.AllowedOrigins = []string{}
	}
	configBytes, marshalErr := json.MarshalIndent(rawConfig, "", "  ")
	if marshalErr != nil {
		return setupErrorf(2, "生成配置失败")
	}
	configBytes = append(configBytes, '\n')
	if _, cfgErr := config.Parse(configBytes, filepath.Dir(layout.configPath)); cfgErr != nil {
		return setupErrorf(2, "生成的配置未通过本地校验：%s", cfgErr.Error())
	}

	if o.ctx != nil && o.ctx.Err() != nil {
		return ErrInterrupted
	}
	artifacts := make([]artifact, 0, 5)
	if trusted.writeFile {
		artifacts = append(artifacts, artifact{path: layout.caOutputFile, content: trusted.caPEM, label: "CA 文件"})
	}
	artifacts = append(artifacts,
		artifact{path: layout.tlsCertOutputFile, content: tlsCertPEM, label: "TLS 证书"},
		artifact{path: layout.tlsKeyOutputFile, content: tlsKeyPEM, label: "TLS 私钥"},
		artifact{path: layout.patOutputFile, content: patToken + "\n", label: "PAT 文件"},
		artifact{path: layout.configPath, content: string(configBytes), label: "配置文件"},
	)
	if err := commitArtifacts(artifacts, storageDir); err != nil {
		return err
	}
	if _, cfgErr := config.Load(layout.configPath); cfgErr != nil {
		return setupErrorf(2, "写入后的配置校验失败：%s", cfgErr.Error())
	}
	removeLegacySkills(layout)

	// --- system trust installation (best effort, reported honestly)
	if o.ctx != nil && o.ctx.Err() != nil {
		return ErrInterrupted
	}
	var trustSummary *systemTrustSummary
	if trusted.writeFile && decision == "skip" {
		trustSummary = &systemTrustSummary{
			state:   "skipped",
			store:   skipStore,
			message: "已跳过系统信任检查与安装（--no-install-system-ca）；未检查是否已受信任；可手动导入 CA 或运行 feedstock-connector ca trust",
			manual:  skipManual,
		}
	} else if trusted.writeFile && inspection != nil {
		trustEnv := o.trustEnv(o.isElevated())
		switch decision {
		case "already":
			trustSummary = &systemTrustSummary{state: "already_trusted", store: inspection.Store, message: fmt.Sprintf("部署 CA 已受系统信任（%s），无需安装", inspection.Store)}
		case "install":
			result := installSystemTrust(trustEnv, layout.caOutputFile, canPrompt)
			if result.Installed {
				state := "installed"
				if result.Already {
					state = "already_trusted"
				}
				trustSummary = &systemTrustSummary{state: state, store: result.Store, message: result.Message}
			} else {
				trustSummary = &systemTrustSummary{state: "not_installed", store: result.Store, message: result.Message, manual: result.Manual}
			}
		default:
			trustSummary = &systemTrustSummary{
				state:   "declined",
				store:   inspection.Store,
				message: "未安装（已选择不安装；可手动导入 CA 或运行 feedstock-connector ca trust）",
				manual:  inspection.Manual,
			}
		}
		if trustSummary != nil {
			_ = updateInstallEnvTrust(o.resolveInstallEnvPath(layout.installDir), trustSummary.installEnvState(), trustSummary.store)
		}
	}

	o.stdoutf("%s", buildSummary(summaryInput{
		centerURL:         centerURL,
		layout:            layout,
		storageDir:        storageDir,
		trusted:           trusted,
		connectorID:       connectorID,
		connectorCreated:  connectorCreated,
		username:          actingUser.Username,
		publicFetchOrigin: publicFetchOrigin,
		externalIP:        externalIP,
		connectorDomain:   connectorDomain,
		hostsHint:         fmt.Sprintf("%s；示例：%s %s", hostsFileHint(o.platform), externalIP, connectorDomain),
		tlsInfo:           tlsInfo,
		tlsMode:           tlsMode,
		mcpPort:           mcpPort,
		systemTrust:       trustSummary,
	}))
	return nil
}

func envPresent(o *runOptions, key string) bool {
	_, ok := o.envLookup(key)
	return ok
}

func envMcpPortPresent(o *runOptions) bool {
	return envPresent(o, "CONNECTOR_MCP_PORT")
}
