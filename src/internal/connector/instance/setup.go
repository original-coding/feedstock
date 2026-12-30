package instance

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const setupHintLine = "示例：feedstock-connector setup --non-interactive --username <用户> --password-file <文件> --ca-fingerprint <指纹>"

// setupManagedFlags are managed by the instance layout/installer and rejected
// before any setup work happens. Bootstrap mode (installers and container
// one-shot setup, FEEDSTOCK_CONNECTOR_BOOTSTRAP=1 or the hidden __setup
// subcommand) may pass them to the setup package.
var setupManagedFlags = []string{"--install-dir", "--config", "--secrets-dir", "--storage-dir", "--listen-port"}

// runBootstrapSetup runs setup for an installation that does not exist yet (or
// inside a container where /data has no install.env). It forwards all setup
// arguments (including layout flags) to the setup package and, when an
// install.env can be located next to the target data directory, syncs MCP_PORT
// after a successful setup. No service is started or stopped here: installers
// own service lifecycle.
func (c *runContext) runBootstrapSetup(args []string) int {
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	for _, arg := range args {
		if arg == "--help" || arg == "-h" {
			if runner := c.setupRunner(); runner != nil {
				return runner(c.ctx, SetupRequest{
					Args:        []string{"--help"},
					IO:          c.io(),
					Env:         c.baseEnv(),
					StdinIsTTY:  c.stdinIsTTY(),
					StdoutIsTTY: c.stdoutIsTTY(),
				})
			}
			fmt.Fprint(c.opts.Stdout, setupConciseHelp())
			return 0
		}
	}
	runner := c.setupRunner()
	if runner == nil {
		return printCLIError(c.opts.Stderr, runtimeErr("setup 命令不可用（未接入 setup 实现）", "请重新安装连接器，或联系运维检查主命令集成。"))
	}
	rc := runner(c.ctx, SetupRequest{
		Args:        args,
		IO:          c.io(),
		Env:         c.baseEnv(),
		StdinIsTTY:  c.stdinIsTTY(),
		StdoutIsTTY: c.stdoutIsTTY(),
	})
	if rc == 0 {
		c.syncMCPPortAfterBootstrap(args)
	}
	return rc
}

// parseBootstrapPaths extracts the data directory and config path from setup
// arguments used by installers.
func parseBootstrapPaths(args []string) (dataDir, configPath string) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		take := func(flag string) (string, bool) {
			if arg == flag {
				if i+1 < len(args) && args[i+1] != "" && !strings.HasPrefix(args[i+1], "--") {
					return args[i+1], true
				}
				return "", false
			}
			if strings.HasPrefix(arg, flag+"=") {
				value := strings.TrimPrefix(arg, flag+"=")
				return value, value != ""
			}
			return "", false
		}
		if value, ok := take("--config"); ok {
			configPath = value
			continue
		}
		if value, ok := take("--install-dir"); ok {
			dataDir = value
		}
	}
	if configPath != "" && dataDir == "" {
		dataDir = filepath.Dir(configPath)
	}
	if dataDir != "" && configPath == "" {
		configPath = filepath.Join(dataDir, "connector.json")
	}
	return dataDir, configPath
}

func (c *runContext) syncMCPPortAfterBootstrap(args []string) {
	dataDir, configPath := parseBootstrapPaths(args)
	if dataDir == "" || configPath == "" {
		return
	}
	// Host installers place install.env next to data/; inside a container the
	// /data mount has no install.env and the sync is skipped.
	installEnv := filepath.Join(filepath.Dir(dataDir), "install.env")
	if !fileExistsRegular(installEnv) {
		return
	}
	values, err := readEnvFile(installEnv)
	if err != nil {
		return
	}
	inst := &Instance{
		DataDir:       dataDir,
		ConfigPath:    configPath,
		EnvPath:       installEnv,
		Env:           values,
		ConnectorPort: strings.TrimSpace(values["CONNECTOR_PORT"]),
	}
	c.syncMCPPort(inst)
}

// runSetup implements `setup [args...]` through the instance control entry:
// reject managed layout flags, stop the service when needed, delegate the
// actual configuration to the setup package (or a one-shot container for
// container installs), sync MCP_PORT, restart according to the install kind and
// handle host-side system trust for containers.
func (c *runContext) runSetup(ctx context.Context, inst *Instance, args []string, controlMode bool) int {
	// A literal separator forwarded by the global CLI is consumed here.
	if len(args) > 0 && args[0] == "--" {
		args = args[1:]
	}
	for _, arg := range args {
		if arg == "--help" || arg == "-h" {
			if controlMode {
				runner := c.setupRunner()
				if runner != nil {
					return runner(ctx, SetupRequest{
						Instance:    inst,
						Args:        []string{"--help"},
						IO:          c.io(),
						Env:         c.baseEnv(),
						StdinIsTTY:  c.stdinIsTTY(),
						StdoutIsTTY: c.stdoutIsTTY(),
					})
				}
			}
			fmt.Fprint(c.opts.Stdout, setupConciseHelp())
			return 0
		}
	}
	for _, arg := range args {
		flag := arg
		if idx := strings.Index(flag, "="); idx > 0 {
			flag = flag[:idx]
		}
		for _, managed := range setupManagedFlags {
			if flag == managed {
				return printCLIError(c.opts.Stderr, usageErr(
					"setup 参数 "+arg+" 由实例控制入口管理（数据目录固定为 "+inst.DataDir+"，监听端口由安装器配置）",
					"请去掉该参数后重试：feedstock-connector setup"))
			}
		}
	}
	nonInteractive := false
	for _, arg := range args {
		if arg == "--non-interactive" {
			nonInteractive = true
		}
	}
	if inst.Kind == KindContainer {
		return c.runContainerSetup(ctx, inst, args, nonInteractive)
	}
	return c.runHostSetup(ctx, inst, args, nonInteractive)
}

func (c *runContext) runContainerSetup(ctx context.Context, inst *Instance, args []string, nonInteractive bool) int {
	hostTrustMode := "auto"
	forwarded := make([]string, 0, len(args)+1)
	for _, arg := range args {
		switch {
		case arg == "--install-system-ca":
			if hostTrustMode == "no" {
				return printCLIError(c.opts.Stderr, usageErr("--install-system-ca 与 --no-install-system-ca 不能同时使用", "请只保留其中一个。"))
			}
			hostTrustMode = "yes"
			continue
		case arg == "--no-install-system-ca":
			if hostTrustMode == "yes" {
				return printCLIError(c.opts.Stderr, usageErr("--install-system-ca 与 --no-install-system-ca 不能同时使用", "请只保留其中一个。"))
			}
			hostTrustMode = "no"
			continue
		}
		forwarded = append(forwarded, arg)
	}
	interactive := !nonInteractive
	if interactive {
		if !c.stdinIsTTY() || !c.stdoutIsTTY() {
			return printCLIError(c.opts.Stderr, usageErr(
				"交互式 setup 需要 TTY；自动化请传入 --non-interactive 与所需参数（例如 --ca-fingerprint/--username/--password-file）",
				setupHintLine))
		}
	}

	cleanupStaleTaskDirs(inst, c.now(), defaultStaleTaskAge)
	if err := c.requireContainerRuntime(ctx, inst, "setup"); err != nil {
		return printCLIError(c.opts.Stderr, err)
	}
	docker := c.dockerBinary()
	// Stop any running service before reconfiguring.
	_ = c.runCommand(ctx, docker, c.composeArgs(inst, "down", "--remove-orphans"), c.dockerEnv(), 60*time.Second)

	// The container always receives --no-install-system-ca; host trust is
	// handled after setup by the host-side CA command.
	forwarded = append(forwarded, "--no-install-system-ca")
	req := SetupRequest{
		Instance:       inst,
		Args:           forwarded,
		IO:             c.io(),
		Env:            c.baseEnv(),
		HostTrustMode:  hostTrustMode,
		NonInteractive: nonInteractive,
		StdinIsTTY:     c.stdinIsTTY(),
		StdoutIsTTY:    c.stdoutIsTTY(),
	}
	var rc int
	if c.opts.ContainerSetup != nil {
		rc = c.opts.ContainerSetup(ctx, req)
	} else {
		dockerArgs := []string{"run", "--rm", "--pull=never", "--network", "host"}
		if interactive {
			dockerArgs = append(dockerArgs, "-it")
		}
		dockerArgs = append(dockerArgs,
			"-e", bootstrapEnv+"=1",
			"--user", inst.ConnectorUID+":"+inst.HostGID,
			"-v", inst.DataDir+":/data",
			inst.ConnectorImage,
			"setup", "--install-dir", "/data", "--listen-port", inst.ConnectorPort,
		)
		if !hasArgFlag(forwarded, "--mcp-port") {
			if mcpPort, ok := parsePortString(inst.MCPPort); ok {
				dockerArgs = append(dockerArgs, "--mcp-port", itoa(mcpPort))
			}
		}
		dockerArgs = append(dockerArgs, forwarded...)
		rc = c.runStreamingCommand(ctx, docker, dockerArgs, c.dockerEnv(), interactive)
	}
	if rc != 0 {
		fmt.Fprintf(c.opts.Stderr, "错误：setup 失败（退出码 %d）。\n下一步：检查上面的错误信息并重新运行：feedstock-connector setup\n", rc)
		return rc
	}
	c.syncMCPPort(inst)
	if _, err := c.startContainer(ctx, inst, defaultContainerTimeout); err != nil {
		return printCLIError(c.opts.Stderr, err)
	}
	c.handleHostTrust(ctx, inst, hostTrustMode, nonInteractive)
	fmt.Fprint(c.opts.Stdout, "连接器已重新配置并重启。\n")
	return 0
}

func (c *runContext) runHostSetup(ctx context.Context, inst *Instance, args []string, nonInteractive bool) int {
	runner := c.setupRunner()
	if runner == nil {
		return printCLIError(c.opts.Stderr, runtimeErr(
			"setup 命令不可用（未接入 setup 实现）",
			"请重新安装连接器，或联系运维检查主命令集成。"))
	}
	wasRunning := false
	if inst.Kind == KindWindows {
		if pid, alive, owned := c.inspectTrayPID(inst); pid > 0 && alive && owned == ownershipOwned {
			wasRunning = true
		}
	}
	if _, state, _ := c.inspectConnectorPID(inst); state == processRunning {
		wasRunning = true
	}
	cleanupStaleTaskDirs(inst, c.now(), defaultStaleTaskAge)
	if wasRunning {
		if _, err := c.stopService(ctx, inst); err != nil {
			return printCLIError(c.opts.Stderr, err)
		}
	}
	rc := runner(ctx, SetupRequest{
		Instance:       inst,
		Args:           args,
		IO:             c.io(),
		Env:            c.baseEnv(),
		NonInteractive: nonInteractive,
		StdinIsTTY:     c.stdinIsTTY(),
		StdoutIsTTY:    c.stdoutIsTTY(),
	})
	if rc != 0 {
		fmt.Fprintf(c.opts.Stderr, "错误：setup 失败（退出码 %d）。\n下一步：检查上面的错误信息并重新运行：feedstock-connector setup\n", rc)
		return rc
	}
	c.syncMCPPort(inst)
	if wasRunning {
		if _, err := c.startService(ctx, inst, defaultStandaloneTimeout); err != nil {
			return printCLIError(c.opts.Stderr, err)
		}
		fmt.Fprint(c.opts.Stdout, "连接器已重新配置并重启。\n")
		return 0
	}
	if inst.Kind == KindWindows {
		fmt.Fprint(c.opts.Stdout, "连接器已完成配置。\n下一步：feedstock-connector start\n")
		return 0
	}
	fmt.Fprint(c.opts.Stdout, "连接器已完成配置。\n下一步：feedstock-connector start\n")
	return 0
}

// handleHostTrust performs container host-side system trust handling after a
// successful setup. Failures never change the setup exit code.
func (c *runContext) handleHostTrust(ctx context.Context, inst *Instance, mode string, nonInteractive bool) {
	if mode == "" {
		mode = "auto"
	}
	if mode == "no" {
		fmt.Fprint(c.opts.Stdout, "系统信任: 已跳过（未检查/未安装）\n")
		_ = setEnvFileValue(inst.EnvPath, "CA_TRUST_STATE", "skipped")
		return
	}
	args := []string{"trust"}
	if mode == "yes" || nonInteractive {
		args = append(args, "--yes")
	}
	req := HostTrustRequest{Instance: inst, Mode: mode, NonInteractive: nonInteractive, IO: c.io(), Env: c.baseEnv()}
	var rc int
	switch {
	case c.opts.HostTrust != nil:
		rc = c.opts.HostTrust(ctx, req)
	case c.caRunner() != nil:
		rc = c.caRunner()(ctx, CARequest{Instance: inst, Args: args, IO: c.io(), Env: c.baseEnv(), StdinIsTTY: c.stdinIsTTY()})
	default:
		fmt.Fprint(c.opts.Stderr, "提示：宿主系统信任处理未接入；请稍后运行：feedstock-connector ca trust\n")
		return
	}
	if rc != 0 {
		fmt.Fprint(c.opts.Stderr, "提示：宿主系统信任未完成；可按上面的手工命令处理，或稍后运行：feedstock-connector ca trust\n")
	}
}

// runCA dispatches `ca download` / `ca trust` to the CA runner hook.
func (c *runContext) runCA(ctx context.Context, inst *Instance, args []string) int {
	runner := c.caRunner()
	if runner == nil {
		return printCLIError(c.opts.Stderr, runtimeErr(
			"ca 命令不可用（未接入 CA 实现）",
			"请重新安装连接器，或联系运维检查主命令集成。"))
	}
	return runner(ctx, CARequest{Instance: inst, Args: args, IO: c.io(), Env: c.baseEnv(), StdinIsTTY: c.stdinIsTTY()})
}

// syncMCPPort writes the resolved MCP port into install.env MCP_PORT.
func (c *runContext) syncMCPPort(inst *Instance) {
	raw, err := readRawConfig(inst)
	if err != nil {
		return
	}
	port, portErr := resolveMCPPort(inst, raw)
	if portErr != nil {
		return
	}
	if err := setEnvFileValue(inst.EnvPath, "MCP_PORT", strconv.Itoa(port)); err == nil {
		inst.MCPPort = strconv.Itoa(port)
	}
}

func (c *runContext) io() IO {
	return IO{Stdin: c.opts.Stdin, Stdout: c.opts.Stdout, Stderr: c.opts.Stderr}
}

// runStreamingCommand runs a command attached to the current streams so
// interactive prompts and progress output are visible live.
func (c *runContext) runStreamingCommand(ctx context.Context, name string, args []string, env []string, interactive bool) int {
	resolved := name
	if !strings.ContainsAny(name, `/\`) {
		if found, ok := c.lookPath(name); ok {
			resolved = found
		}
	}
	cmd := exec.CommandContext(ctx, resolved, args...)
	cmd.Env = env
	cmd.Stdout = c.opts.Stdout
	cmd.Stderr = c.opts.Stderr
	if interactive {
		cmd.Stdin = c.opts.Stdin
	}
	err := cmd.Run()
	if err == nil {
		return 0
	}
	if ctx.Err() != nil {
		return 130
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		return exitErr.ExitCode()
	}
	fmt.Fprintf(c.opts.Stderr, "错误：无法执行命令：%s\n", err.Error())
	return 1
}

// hasArgFlag reports whether args contain flag (exact or flag=value form).
func hasArgFlag(args []string, flag string) bool {
	for _, arg := range args {
		if arg == flag || strings.HasPrefix(arg, flag+"=") {
			return true
		}
	}
	return false
}

func setupConciseHelp() string {
	return `用法: feedstock-connector setup [setup 参数...] [--home <安装目录>]

运行或重新配置当前实例（中心地址、PAT、CA/TLS、监听与 MCP 端口等）。
setup 参数原样透传给 setup 实现；如需传递以 -- 开头的参数并避免被全局 CLI 识别，可放在 ` + "`--`" + ` 之后。

常用选项:
  --non-interactive            非交互模式（自动化必填）
  --center-url <url>           中心地址（https）
  --ca-source <download|file|system>
  --ca-file <路径>             使用已有部署 CA 文件
  --ca-fingerprint <sha256>    核对部署 CA 指纹（下载/系统信任模式）
  --username <用户>            数据源账户用户名
  --password-file <文件>       密码文件（或 --password-stdin）
  --new-password-file <文件>   被要求改密时的新密码文件
  --pat <PAT> / --pat-file <文件>  复用已有 PAT
  --connector-id <uuid> / --connector-credential-file <文件>  复用已有连接器
  --tls-cert-file/--tls-key-file  使用已有 TLS 证书
  --external-ip/--extra-san/--public-fetch-origin/--local-api-url
  --mcp-port <端口>            本地 MCP 回环端口（默认 listen_port + 1）
  --install-system-ca / --no-install-system-ca  系统信任强制安装 / 真正跳过
  --install-dir/--config/--secrets-dir/--storage-dir/--listen-port  由实例控制入口管理并拒绝

选项:
  --home <安装目录>   仅本次调用临时选择实例，不修改当前实例指针
  --                 其后参数原样透传给 setup
  --json             仅 status、info、download、mcp config 与 ca 支持（setup 不支持）

示例:
  feedstock-connector setup
  feedstock-connector setup --non-interactive --center-url https://center.example:8443 --ca-fingerprint <指纹> --username alice --password-file /run/secrets/pw
  feedstock-connector setup -- --non-interactive --center-url https://center.example:8443
  feedstock-connector --home /opt/feedstock-connector setup

退出码:
  0 成功；1 中心/认证/所有权/CA/TLS/签发等失败；2 用法或输入错误；130 交互中断
`
}

var _ = filepath.Join
var _ = os.Getenv
