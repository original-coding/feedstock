package instance

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type runContext struct {
	ctx         context.Context
	opts        Options
	env         *environment
	cwd         string
	controlMode bool
	fixedDir    string
}

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func newRunContext(ctx context.Context, opts Options, controlMode bool) *runContext {
	if ctx == nil {
		ctx = context.Background()
	}
	cwd, _ := os.Getwd()
	return &runContext{
		ctx:         ctx,
		opts:        opts,
		env:         newEnvironment(opts.Env),
		cwd:         cwd,
		controlMode: controlMode,
	}
}

func (c *runContext) fail(err *CLIError) int {
	return printCLIError(c.opts.Stderr, err)
}

func (c *runContext) bootstrapMode() bool {
	return envTruthy(c.env.Get(bootstrapEnv))
}

func (c *runContext) isKnownCommand(cmd string) bool {
	switch cmd {
	case "status", "info", "setup", "start", "stop", "restart", "ingest", "download", "mcp", "ca", "logs", "uninstall", "help":
		return true
	case "use", "serve":
		return !c.controlMode
	case "version":
		return true
	}
	return false
}

func jsonAllowed(cmd string) bool {
	switch cmd {
	case "status", "info", "download", "mcp", "ca":
		return true
	}
	return false
}

func (c *runContext) jsonNotAllowedError() *CLIError {
	return usageErr("--json 仅适用于 status、info、download、mcp config 与 ca 命令", "请去掉 --json，或运行 feedstock-connector --help 查看用法")
}

// versionFor returns the version printed by --version. The embedded release
// version from the command entry point takes precedence; otherwise the selected
// instance's SOURCE_VERSION is used (falling back to unknown).
func (c *runContext) versionFor(inst *Instance) string {
	return c.versionForSelected(inst, "", false)
}

func (c *runContext) versionForSelected(inst *Instance, home string, homeSet bool) string {
	if v := strings.TrimSpace(c.opts.Version); v != "" {
		return v
	}
	if inst != nil && inst.SourceVersion != "" {
		return inst.SourceVersion
	}
	if c.fixedDir != "" {
		if loaded, err := loadInstanceAt(c.fixedDir, false, c.env); err == nil && loaded.SourceVersion != "" {
			return loaded.SourceVersion
		}
		return "unknown"
	}
	if resolved, err := resolveInstance(c.env, c.cwd, home, homeSet); err == nil && resolved.SourceVersion != "" {
		return resolved.SourceVersion
	}
	return "unknown"
}

func (c *runContext) runGlobal(ctx context.Context, args []string) int {
	c.ctx = ctx
	var home string
	homeSet := false
	jsonFlag := false
	wantVersion := false
	cmd := ""
	var rest []string
	i := 0
	for i < len(args) {
		arg := args[i]
		switch {
		case arg == "--home":
			if i+1 >= len(args) || args[i+1] == "" {
				return c.fail(usageErr("--home 需要安装目录参数", "例如: feedstock-connector --home /opt/feedstock-connector status"))
			}
			home = args[i+1]
			homeSet = true
			i += 2
		case strings.HasPrefix(arg, "--home="):
			value := strings.TrimPrefix(arg, "--home=")
			if value == "" {
				return c.fail(usageErr("--home 不能为空", "例如: feedstock-connector --home=/opt/feedstock-connector status"))
			}
			home = value
			homeSet = true
			i++
		case arg == "--json":
			jsonFlag = true
			i++
		case arg == "--help" || arg == "-h":
			fmt.Fprint(c.opts.Stdout, totalHelp(false))
			return 0
		case arg == "--version" || arg == "-V":
			wantVersion = true
			i++
		case arg == "--":
			if wantVersion {
				return c.fail(usageErr("--version 不接受多余参数: --", "运行 feedstock-connector --help 查看用法"))
			}
			return c.fail(usageErr("未知参数: --", "运行 feedstock-connector --help 查看用法"))
		case strings.HasPrefix(arg, "-"):
			if wantVersion {
				return c.fail(usageErr("--version 不接受多余参数: "+arg, "运行 feedstock-connector --help 查看用法"))
			}
			return c.fail(usageErr("未知参数: "+arg, "运行 feedstock-connector --help 查看用法"))
		default:
			cmd = arg
			rest = args[i+1:]
			i = len(args)
		}
	}
	if wantVersion {
		if cmd != "" {
			return c.fail(usageErr("--version 不接受多余参数: "+cmd, "运行 feedstock-connector --help 查看用法"))
		}
		fmt.Fprintf(c.opts.Stdout, "feedstock-connector %s\n", c.versionForSelected(nil, home, homeSet))
		return 0
	}
	if cmd == "" {
		fmt.Fprint(c.opts.Stdout, totalHelp(false))
		return 0
	}
	if cmd == "help" {
		return c.handleHelp(rest)
	}
	if cmd == "version" {
		if len(rest) > 0 {
			return c.fail(usageErr("version 不接受多余参数: "+rest[0], "运行 feedstock-connector --help 查看用法"))
		}
		fmt.Fprintf(c.opts.Stdout, "feedstock-connector %s\n", c.versionFor(nil))
		return 0
	}
	if !c.isKnownCommand(cmd) {
		return c.fail(unknownCommandError(cmd))
	}
	scanned, scanErr := c.scanCommandArgs(cmd, rest, true)
	if scanErr != nil {
		return c.fail(scanErr)
	}
	bootstrap := c.bootstrapMode()
	if scanned.help {
		if cmd == "setup" && bootstrap {
			if runner := c.setupRunner(); runner != nil {
				return runner(c.ctx, SetupRequest{
					Args:        []string{"--help"},
					IO:          c.io(),
					Env:         c.baseEnv(),
					StdinIsTTY:  c.stdinIsTTY(),
					StdoutIsTTY: c.stdoutIsTTY(),
				})
			}
		}
		fmt.Fprint(c.opts.Stdout, commandHelp(cmd))
		return 0
	}
	if scanned.homeSet {
		home = scanned.home
		homeSet = true
	}
	jsonFlag = jsonFlag || scanned.json
	if cmd == "serve" {
		if jsonFlag {
			return c.fail(c.jsonNotAllowedError())
		}
		return c.runServeCommand(scanned.args)
	}
	if jsonFlag && !jsonAllowed(cmd) {
		return c.fail(c.jsonNotAllowedError())
	}
	if cmd == "use" {
		return c.handleUse(scanned.args)
	}
	// Bootstrap mode: installers and container one-shot setup invoke the binary
	// directly before an installation exists (no install.env). In this mode
	// setup accepts layout flags (--install-dir/--listen-port/--mcp-port/...)
	// and bypasses instance resolution; all other commands keep normal rules.
	if cmd == "setup" && bootstrap {
		return c.runBootstrapSetup(scanned.args)
	}
	// Validate command arguments before resolving the instance.
	prepared, prepErr := c.prepareCommand(cmd, scanned.args, jsonFlag, false)
	if prepErr != nil {
		return c.fail(prepErr)
	}
	inst, resolveErr := resolveInstance(c.env, c.cwd, home, homeSet)
	if resolveErr != nil {
		return c.fail(resolveErr)
	}
	return c.executeCommand(cmd, inst, prepared, jsonFlag, false)
}

func runControl(ctx context.Context, installDir string, args []string, opts Options) int {
	c := newRunContext(ctx, opts, true)
	if installDir != "" {
		if abs, err := filepath.Abs(installDir); err == nil {
			installDir = abs
		}
	}
	c.fixedDir = installDir

	jsonFlag := false
	helpRequested := false
	wantVersion := false
	var rest []string
	i := 0
	for i < len(args) {
		arg := args[i]
		switch {
		case arg == "--json":
			jsonFlag = true
			i++
		case arg == "--help" || arg == "-h":
			helpRequested = true
			i++
		case arg == "--version" || arg == "-V":
			wantVersion = true
			i++
		case arg == "--":
			rest = args[i:]
			i = len(args)
		case arg == "--home" || strings.HasPrefix(arg, "--home="):
			return c.fail(usageErr("实例控制入口不接受 --home", "请通过全局 CLI 使用 --home 选择实例，或直接调用所需实例的控制入口。"))
		default:
			rest = args[i:]
			i = len(args)
		}
	}
	if helpRequested {
		if len(rest) == 0 {
			fmt.Fprint(c.opts.Stdout, totalHelp(true))
			return 0
		}
		topic := rest[0]
		if topic == "help" || topic == "--help" || topic == "-h" {
			fmt.Fprint(c.opts.Stdout, totalHelp(true))
			return 0
		}
		if c.isKnownCommand(topic) {
			fmt.Fprint(c.opts.Stdout, commandHelp(topic))
			return 0
		}
		return c.fail(unknownCommandError(topic))
	}
	if wantVersion {
		if len(rest) > 0 {
			return c.fail(usageErr("无法同时使用 --version 与命令参数：", "运行 feedstock-connector --help 查看用法"))
		}
		fmt.Fprintf(c.opts.Stdout, "feedstock-connector %s\n", c.versionFor(nil))
		return 0
	}
	if len(rest) == 0 {
		fmt.Fprint(c.opts.Stdout, totalHelp(true))
		return 0
	}
	cmd := rest[0]
	rest = rest[1:]
	if cmd == "help" {
		return c.handleHelp(rest)
	}
	if cmd == "version" {
		if len(rest) > 0 {
			return c.fail(usageErr("version 不接受多余参数: "+rest[0], "运行 feedstock-connector --help 查看用法"))
		}
		fmt.Fprintf(c.opts.Stdout, "feedstock-connector %s\n", c.versionFor(nil))
		return 0
	}
	if !c.isKnownCommand(cmd) {
		return c.fail(unknownCommandError(cmd))
	}
	scanned, scanErr := c.scanCommandArgs(cmd, rest, false)
	if scanErr != nil {
		return c.fail(scanErr)
	}
	if scanned.help {
		if cmd == "setup" {
			if runner := c.setupRunner(); runner != nil {
				return runner(c.ctx, SetupRequest{
					Args:        []string{"--help"},
					IO:          c.io(),
					Env:         c.baseEnv(),
					StdinIsTTY:  c.stdinIsTTY(),
					StdoutIsTTY: c.stdoutIsTTY(),
				})
			}
		}
		fmt.Fprint(c.opts.Stdout, commandHelp(cmd))
		return 0
	}
	jsonFlag = jsonFlag || scanned.json
	if jsonFlag && !jsonAllowed(cmd) {
		return c.fail(c.jsonNotAllowedError())
	}
	prepared, prepErr := c.prepareCommand(cmd, scanned.args, jsonFlag, true)
	if prepErr != nil {
		return c.fail(prepErr)
	}
	if c.fixedDir == "" {
		return c.fail(usageErr("无法确定实例安装目录", "请通过实例控制入口调用，或使用全局 CLI 的 --home <安装目录> 选择实例。"))
	}
	inst, loadErr := loadInstanceAt(c.fixedDir, false, c.env)
	if loadErr != nil {
		return c.fail(loadErr)
	}
	return c.executeCommand(cmd, inst, prepared, jsonFlag, true)
}

// scannedArgs is the result of removing global flags from a command's arguments.
type scannedArgs struct {
	args    []string
	home    string
	homeSet bool
	json    bool
	help    bool
}

func (c *runContext) scanCommandArgs(cmd string, args []string, allowHome bool) (scannedArgs, *CLIError) {
	result := scannedArgs{}
	literal := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if literal {
			result.args = append(result.args, arg)
			continue
		}
		switch {
		case arg == "--":
			literal = true
			result.args = append(result.args, arg)
		case arg == "--help" || arg == "-h":
			result.help = true
			return result, nil
		case arg == "--home" || strings.HasPrefix(arg, "--home="):
			if !allowHome {
				return result, usageErr("实例控制入口不接受 --home", "请通过全局 CLI 使用 --home 选择实例。")
			}
			if arg == "--home" {
				if i+1 >= len(args) || args[i+1] == "" {
					return result, usageErr("--home 需要安装目录参数", "例如: feedstock-connector --home /opt/feedstock-connector "+cmd)
				}
				result.home = args[i+1]
				result.homeSet = true
				i++
			} else {
				value := strings.TrimPrefix(arg, "--home=")
				if value == "" {
					return result, usageErr("--home 不能为空", "例如: feedstock-connector --home=/opt/feedstock-connector "+cmd)
				}
				result.home = value
				result.homeSet = true
			}
		case arg == "--json":
			result.json = true
		default:
			result.args = append(result.args, arg)
		}
	}
	return result, nil
}

func (c *runContext) handleHelp(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(c.opts.Stdout, totalHelp(c.controlMode))
		return 0
	}
	if len(args) > 1 {
		return c.fail(usageErr("help 参数过多", "运行 feedstock-connector help <命令> 查看指定命令帮助"))
	}
	topic := args[0]
	if topic == "--help" || topic == "-h" {
		fmt.Fprint(c.opts.Stdout, commandHelp("help"))
		return 0
	}
	if topic == "version" {
		fmt.Fprint(c.opts.Stdout, "用法: feedstock-connector --version\n\n显示发布版本；可配合 --home <安装目录> 选择实例。\n\n示例:\n  feedstock-connector --version\n  feedstock-connector --home /opt/feedstock-connector --version\n")
		return 0
	}
	if c.isKnownCommand(topic) {
		fmt.Fprint(c.opts.Stdout, commandHelp(topic))
		return 0
	}
	return c.fail(unknownCommandError(topic))
}

// preparedCommand holds parsed arguments for the selected command.
type preparedCommand struct {
	logsLines      int
	logsFollow     bool
	uninstallPurge bool
	uninstallYes   bool
	mcpClient      bool
	timeout        time.Duration
	setupArgs      []string
	downloadArgs   []string
	ingestArgs     []string
	caArgs         []string
}

func (c *runContext) prepareCommand(cmd string, args []string, jsonFlag, controlMode bool) (*preparedCommand, *CLIError) {
	prepared := &preparedCommand{}
	switch cmd {
	case "status", "info":
		if len(args) > 0 {
			return nil, usageErr(cmd+" 不接受参数: "+args[0], "运行 feedstock-connector "+cmd+" --help 查看用法")
		}
	case "start", "restart":
		if controlMode {
			timeout, err := parseStartTimeout(cmd, args)
			if err != nil {
				return nil, err
			}
			prepared.timeout = timeout
		} else {
			if len(args) > 0 {
				return nil, usageErr(cmd+" 不接受参数: "+args[0], "运行 feedstock-connector "+cmd+" --help 查看用法")
			}
		}
	case "stop":
		if len(args) > 0 {
			return nil, usageErr("stop 不接受参数: "+args[0], "运行 feedstock-connector stop --help 查看用法")
		}
	case "logs":
		lines, follow, err := parseLogsArgs(args)
		if err != nil {
			return nil, err
		}
		prepared.logsLines = lines
		prepared.logsFollow = follow
	case "uninstall":
		purge, yes, err := validateUninstallArgs(args)
		if err != nil {
			return nil, err
		}
		prepared.uninstallPurge = purge
		prepared.uninstallYes = yes
	case "download":
		if err := validateDownloadArgs(args); err != nil {
			return nil, err
		}
		prepared.downloadArgs = args
	case "mcp":
		client, err := validateMCPArgs(args, jsonFlag)
		if err != nil {
			return nil, err
		}
		prepared.mcpClient = client
	case "ca":
		if err := validateCAArgs(args); err != nil {
			return nil, err
		}
		prepared.caArgs = args
	case "setup":
		prepared.setupArgs = args
	case "ingest":
		trimmed := args
		if len(trimmed) > 0 && trimmed[0] == "--" {
			trimmed = trimmed[1:]
		}
		if len(trimmed) == 0 {
			return nil, usageErr("ingest 需要参数（--request <文件>）", "例如: feedstock-connector ingest --request ./ingest-request.json")
		}
		prepared.ingestArgs = trimmed
	default:
		return nil, unknownCommandError(cmd)
	}
	return prepared, nil
}

func (c *runContext) executeCommand(cmd string, inst *Instance, prepared *preparedCommand, jsonFlag, controlMode bool) int {
	switch cmd {
	case "status":
		return c.runStatus(inst, jsonFlag)
	case "info":
		return c.runInfo(inst, jsonFlag)
	case "start":
		timeout := prepared.timeout
		if timeout == 0 {
			timeout = defaultTimeoutForKind(inst.Kind)
		}
		out, err := c.startService(c.ctx, inst, timeout)
		if err != nil {
			return c.fail(err)
		}
		fmt.Fprint(c.opts.Stdout, out)
		return 0
	case "stop":
		out, err := c.stopService(c.ctx, inst)
		if err != nil {
			return c.fail(err)
		}
		fmt.Fprint(c.opts.Stdout, out)
		return 0
	case "restart":
		timeout := prepared.timeout
		if timeout == 0 {
			timeout = defaultTimeoutForKind(inst.Kind)
		}
		out, err := c.restartService(c.ctx, inst, timeout)
		if err != nil {
			return c.fail(err)
		}
		fmt.Fprint(c.opts.Stdout, out)
		return 0
	case "logs":
		return c.runLogs(c.ctx, inst, prepared.logsLines, prepared.logsFollow)
	case "uninstall":
		return c.runUninstall(c.ctx, inst, prepared.uninstallPurge, prepared.uninstallYes)
	case "setup":
		return c.runSetup(c.ctx, inst, prepared.setupArgs, controlMode)
	case "mcp":
		mode := "human"
		if prepared.mcpClient {
			mode = "client"
		} else if jsonFlag {
			mode = "json"
		}
		out, err := RunMCPConfig(inst, mode)
		if err != nil {
			return c.fail(err)
		}
		fmt.Fprint(c.opts.Stdout, out)
		return 0
	case "ca":
		args := append([]string{}, prepared.caArgs...)
		if jsonFlag {
			args = append(args, "--json")
		}
		return c.runCA(c.ctx, inst, args)
	case "download":
		return c.delegateAgent("download", inst, prepared.downloadArgs, jsonFlag)
	case "ingest":
		return c.delegateAgent("ingest", inst, prepared.ingestArgs, false)
	}
	return c.fail(unknownCommandError(cmd))
}

func defaultTimeoutForKind(kind string) time.Duration {
	if kind == KindContainer {
		return defaultContainerTimeout
	}
	return defaultStandaloneTimeout
}

func (c *runContext) runStatus(inst *Instance, jsonFlag bool) int {
	result, err := CollectStatus(c.ctx, inst, c.opts)
	if err != nil {
		return c.fail(err)
	}
	if jsonFlag {
		out, marshalErr := marshalIndented(result.Status)
		if marshalErr != nil {
			return c.fail(runtimeErr("无法生成状态 JSON", "请查看日志：feedstock-connector logs --lines 100"))
		}
		fmt.Fprint(c.opts.Stdout, out)
		return 0
	}
	fmt.Fprint(c.opts.Stdout, formatStatusHuman(result))
	return 0
}

func (c *runContext) runInfo(inst *Instance, jsonFlag bool) int {
	info, err := CollectInfo(inst)
	if err != nil {
		return c.fail(err)
	}
	if jsonFlag {
		out, marshalErr := marshalIndented(info)
		if marshalErr != nil {
			return c.fail(runtimeErr("无法生成安装信息 JSON", "请重新运行：feedstock-connector info"))
		}
		fmt.Fprint(c.opts.Stdout, out)
		return 0
	}
	fmt.Fprint(c.opts.Stdout, formatInfoHuman(info))
	return 0
}

// handleUse implements `use <安装目录>`.
func (c *runContext) handleUse(args []string) int {
	var positional []string
	literal := false
	for _, arg := range args {
		if literal {
			positional = append(positional, arg)
			continue
		}
		switch {
		case arg == "--":
			literal = true
		case strings.HasPrefix(arg, "-"):
			return c.fail(usageErr("use 未知参数: "+arg, "运行 feedstock-connector use --help 查看用法"))
		default:
			positional = append(positional, arg)
		}
	}
	if len(positional) != 1 {
		return c.fail(usageErr("use 需要一个安装目录参数", "例如: feedstock-connector use $HOME/.local/share/feedstock-connector"))
	}
	raw := positional[0]
	inst, err := useTargetDir(raw, c.env)
	if err != nil {
		return c.fail(err)
	}
	ptr, writeErr := writePointer(inst.Dir, c.env)
	if writeErr != nil {
		return c.fail(wrapCLIError(writeErr))
	}
	fmt.Fprintf(c.opts.Stdout, "当前实例已设置为: %s\n当前实例指针: %s\n下一步: feedstock-connector status\n", inst.Dir, ptr)
	return 0
}

// runServeCommand handles `serve [--config <path>]`.
func (c *runContext) runServeCommand(args []string) int {
	configPath := ""
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--help" || arg == "-h":
			fmt.Fprint(c.opts.Stdout, serveUsage)
			return 0
		case arg == "--version" || arg == "-V":
			fmt.Fprintf(c.opts.Stdout, "feedstock-connector %s\n", c.versionFor(nil))
			return 0
		case arg == "--config":
			if i+1 >= len(args) || args[i+1] == "" || strings.HasPrefix(args[i+1], "--") {
				return c.fail(usageErr("serve 的 --config 需要一个路径", "示例: feedstock-connector serve --config <path>"))
			}
			configPath = args[i+1]
			i++
		case strings.HasPrefix(arg, "--config="):
			configPath = strings.TrimPrefix(arg, "--config=")
			if configPath == "" {
				return c.fail(usageErr("serve 的 --config 需要一个路径", "示例: feedstock-connector serve --config <path>"))
			}
		case strings.HasPrefix(arg, "-"):
			return c.fail(usageErr("serve 未知参数: "+arg, "运行 feedstock-connector serve --help 查看用法"))
		default:
			return c.fail(usageErr("serve 不接受位置参数: "+arg, "运行 feedstock-connector serve --help 查看用法"))
		}
	}
	if configPath == "" {
		return c.fail(usageErr("serve 需要 --config <path>", "示例: feedstock-connector serve --config /opt/feedstock-connector/data/connector.json"))
	}
	if c.opts.Serve != nil {
		return c.opts.Serve(c.ctx, args, c.io())
	}
	return c.runServeDefault(c.ctx, configPath)
}

func parseLogsArgs(args []string) (int, bool, *CLIError) {
	lines := defaultLogsLines
	follow := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--lines":
			if i+1 >= len(args) || args[i+1] == "" {
				return 0, false, usageErr("--lines 需要行数", "示例：feedstock-connector logs --lines 100")
			}
			value := args[i+1]
			parsed, ok := parseNonNegativeInt(value)
			if !ok {
				return 0, false, usageErr("--lines 需要非负整数："+value, "示例：feedstock-connector logs --lines 100")
			}
			lines = parsed
			i++
		case strings.HasPrefix(arg, "--lines="):
			value := strings.TrimPrefix(arg, "--lines=")
			parsed, ok := parseNonNegativeInt(value)
			if !ok {
				return 0, false, usageErr("--lines 需要非负整数："+value, "示例：feedstock-connector logs --lines 100")
			}
			lines = parsed
		case arg == "-f" || arg == "--follow":
			follow = true
		default:
			return 0, false, usageErr("logs 未知参数："+arg, "运行 feedstock-connector logs --help 查看用法。")
		}
	}
	return lines, follow, nil
}

func parseNonNegativeInt(value string) (int, bool) {
	if value == "" {
		return 0, false
	}
	n := 0
	for _, r := range value {
		if r < '0' || r > '9' {
			return 0, false
		}
		n = n*10 + int(r-'0')
		if n > 1_000_000_000 {
			return 0, false
		}
	}
	return n, true
}

func parseStartTimeout(cmd string, args []string) (time.Duration, *CLIError) {
	var raw string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--timeout":
			if i+1 >= len(args) || args[i+1] == "" {
				return 0, usageErr("--timeout 需要秒数", "示例：feedstock-connector "+cmd+" --timeout 30")
			}
			raw = args[i+1]
			i++
		case strings.HasPrefix(arg, "--timeout="):
			raw = strings.TrimPrefix(arg, "--timeout=")
			if raw == "" {
				return 0, usageErr("--timeout 需要秒数", "示例：feedstock-connector "+cmd+" --timeout 30")
			}
		default:
			return 0, usageErr("未知参数："+arg, "运行 feedstock-connector "+cmd+" --help 查看用法。")
		}
	}
	if raw == "" {
		return 0, nil
	}
	value, ok := parseNonNegativeInt(raw)
	if !ok || value == 0 {
		return 0, usageErr("--timeout 需要正整数秒数："+raw, "示例：feedstock-connector "+cmd+" --timeout 30")
	}
	if value < 1 || value > 3600 {
		return 0, usageErr(fmt.Sprintf("--timeout 必须在 1..3600 秒之间：%d", value), "示例：feedstock-connector "+cmd+" --timeout 30")
	}
	return time.Duration(value) * time.Second, nil
}

func validateUninstallArgs(args []string) (bool, bool, *CLIError) {
	purge := false
	yes := false
	for _, arg := range args {
		switch arg {
		case "--purge-data":
			purge = true
		case "--yes":
			yes = true
		default:
			return false, false, usageErr("uninstall 未知参数："+arg, "运行 feedstock-connector uninstall --help 查看用法")
		}
	}
	return purge, yes, nil
}

func validateDownloadArgs(args []string) *CLIError {
	sawPID, sawFID, sawOut := false, false, false
	pid, fid, out := "", "", ""
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--project-id":
			if i+1 >= len(args) || args[i+1] == "" || strings.HasPrefix(args[i+1], "--") {
				return usageErr("download --project-id 需要一个 UUID", "示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md")
			}
			pid = args[i+1]
			sawPID = true
			i++
		case strings.HasPrefix(arg, "--project-id="):
			pid = strings.TrimPrefix(arg, "--project-id=")
			if pid == "" {
				return usageErr("download --project-id 不能为空", "示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md")
			}
			sawPID = true
		case arg == "--file-id":
			if i+1 >= len(args) || args[i+1] == "" || strings.HasPrefix(args[i+1], "--") {
				return usageErr("download --file-id 需要一个 UUID", "示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md")
			}
			fid = args[i+1]
			sawFID = true
			i++
		case strings.HasPrefix(arg, "--file-id="):
			fid = strings.TrimPrefix(arg, "--file-id=")
			if fid == "" {
				return usageErr("download --file-id 不能为空", "示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md")
			}
			sawFID = true
		case arg == "--out":
			if i+1 >= len(args) || args[i+1] == "" || strings.HasPrefix(args[i+1], "--") {
				return usageErr("download --out 需要一个文件路径", "示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md")
			}
			out = args[i+1]
			sawOut = true
			i++
		case strings.HasPrefix(arg, "--out="):
			out = strings.TrimPrefix(arg, "--out=")
			if out == "" {
				return usageErr("download --out 必须是非空文件路径", "示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md")
			}
			sawOut = true
		case arg == "--force":
			// accepted
		case arg == "--":
			return usageErr("download 未知参数: --", "运行 feedstock-connector download --help 查看用法")
		case strings.HasPrefix(arg, "-"):
			return usageErr("download 未知参数: "+arg, "运行 feedstock-connector download --help 查看用法")
		default:
			return usageErr("download 不接受位置参数: "+arg, "运行 feedstock-connector download --help 查看用法")
		}
	}
	if !sawPID {
		return usageErr("download 需要 --project-id <uuid>", "示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md")
	}
	if !sawFID {
		return usageErr("download 需要 --file-id <uuid>", "示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md")
	}
	if !sawOut {
		return usageErr("download 需要 --out <目标文件路径>", "示例: feedstock-connector download --project-id <uuid> --file-id <uuid> --out ./report.md")
	}
	for _, value := range []string{pid, fid} {
		if !uuidPattern.MatchString(value) {
			return usageErr("download 的项目/文件 ID 必须是 UUID: "+value, "请传入合法的 UUID 后重试: feedstock-connector download --help")
		}
	}
	if err := validateOutputFilePath("download", out); err != nil {
		return err
	}
	return nil
}

func validateOutputFilePath(cmd, out string) *CLIError {
	for _, r := range out {
		if r < 0x20 || r == 0x7f {
			return usageErr(cmd+" --out 包含不允许的控制字符", "请改用不含控制字符的文件路径后重试")
		}
	}
	if strings.HasSuffix(out, "/") || strings.HasSuffix(out, "\\") {
		return usageErr(cmd+" --out 必须是文件路径（不能是目录或以分隔符结尾）: "+out, "请将 --out 改为具体文件路径后重试")
	}
	base := out
	if idx := strings.LastIndexAny(base, "/\\"); idx >= 0 {
		base = base[idx+1:]
	}
	if base == "" || base == "." || base == ".." {
		return usageErr(cmd+" --out 必须是文件路径（不能是目录）: "+out, "请将 --out 改为具体文件路径后重试")
	}
	return nil
}

func validateMCPArgs(args []string, jsonFlag bool) (bool, *CLIError) {
	if len(args) == 0 {
		return false, usageErr("mcp 需要子命令 config", "示例: feedstock-connector mcp config [--client | --json]")
	}
	if args[0] != "config" {
		return false, usageErr("mcp 未知子命令: "+args[0], "示例: feedstock-connector mcp config [--client | --json]")
	}
	client := false
	for _, arg := range args[1:] {
		switch arg {
		case "--client":
			if client {
				return false, usageErr("mcp config 重复参数: --client", "运行 feedstock-connector mcp --help 查看用法")
			}
			client = true
		default:
			return false, usageErr("mcp config 未知参数: "+arg, "运行 feedstock-connector mcp --help 查看用法")
		}
	}
	if client && jsonFlag {
		return false, usageErr("mcp config 不能同时使用 --client 与 --json", "请只选择一种输出方式：--client 可直接粘贴到本机客户端，--json 用于诊断/自动化")
	}
	return client, nil
}

func validateCAArgs(args []string) *CLIError {
	if len(args) == 0 {
		return usageErr("ca 需要子命令 download 或 trust", "示例: feedstock-connector ca download [--out <文件>] [--force] [--json] | feedstock-connector ca trust [--yes] [--json]")
	}
	switch args[0] {
	case "download":
		out := ""
		for i := 1; i < len(args); i++ {
			arg := args[i]
			switch {
			case arg == "--out":
				if i+1 >= len(args) || args[i+1] == "" || strings.HasPrefix(args[i+1], "--") {
					return usageErr("ca download --out 需要一个文件路径", "示例: feedstock-connector ca download --out ./feedstock-deployment-ca.crt")
				}
				out = args[i+1]
				i++
			case strings.HasPrefix(arg, "--out="):
				out = strings.TrimPrefix(arg, "--out=")
				if out == "" {
					return usageErr("ca download --out 必须是非空文件路径", "示例: feedstock-connector ca download --out ./feedstock-deployment-ca.crt")
				}
			case arg == "--force":
				// accepted
			case arg == "--":
				return usageErr("ca download 未知参数: --", "运行 feedstock-connector ca --help 查看用法")
			case strings.HasPrefix(arg, "-"):
				return usageErr("ca download 未知参数: "+arg, "运行 feedstock-connector ca --help 查看用法")
			default:
				return usageErr("ca download 不接受位置参数: "+arg, "运行 feedstock-connector ca --help 查看用法")
			}
		}
		if out != "" {
			return validateOutputFilePath("ca download", out)
		}
		return nil
	case "trust":
		for _, arg := range args[1:] {
			switch {
			case arg == "--yes":
				// accepted
			case arg == "--":
				return usageErr("ca trust 未知参数: --", "运行 feedstock-connector ca --help 查看用法")
			case strings.HasPrefix(arg, "-"):
				return usageErr("ca trust 未知参数: "+arg, "运行 feedstock-connector ca --help 查看用法")
			default:
				return usageErr("ca trust 不接受位置参数: "+arg, "运行 feedstock-connector ca --help 查看用法")
			}
		}
		return nil
	default:
		return usageErr("ca 未知子命令: "+args[0], "示例: feedstock-connector ca download [--out <文件>] [--force] [--json] | feedstock-connector ca trust [--yes] [--json]")
	}
}

// delegateAgent finds the sibling agent tool and runs it with --home <resolved
// instance>. A configured Download/Ingest hook overrides the subprocess.
func (c *runContext) delegateAgent(kind string, inst *Instance, args []string, jsonFlag bool) int {
	toolName := "feedstock-connector-" + kind
	fullArgs := append([]string{}, args...)
	if kind == "download" && jsonFlag {
		fullArgs = append(fullArgs, "--json")
	}
	if kind == "download" && c.opts.Download != nil {
		return c.opts.Download(c.ctx, inst, fullArgs, c.io(), c.baseEnv())
	}
	if kind == "ingest" && c.opts.Ingest != nil {
		return c.opts.Ingest(c.ctx, inst, fullArgs, c.io(), c.baseEnv())
	}
	toolPath := c.findAgentTool(toolName)
	if toolPath == "" {
		return c.fail(runtimeErr("缺少 agent "+agentKindLabel(kind)+"工具："+toolName, "请重新安装连接器以安装该工具。"))
	}
	argv := append([]string{"--home", inst.Dir}, fullArgs...)
	cmd := exec.CommandContext(c.ctx, toolPath, argv...)
	cmd.Env = c.childEnv()
	cmd.Stdin = c.opts.Stdin
	cmd.Stdout = c.opts.Stdout
	cmd.Stderr = c.opts.Stderr
	err := cmd.Run()
	if err == nil {
		return 0
	}
	if c.ctx.Err() != nil {
		return 130
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code := exitErr.ExitCode()
		if code == 0 {
			return 1
		}
		return code
	}
	return c.fail(runtimeErr("无法执行 agent "+agentKindLabel(kind)+"工具："+err.Error(), "请重新安装连接器以安装该工具。"))
}

func agentKindLabel(kind string) string {
	if kind == "download" {
		return "下载"
	}
	return "接入"
}

func (c *runContext) findAgentTool(name string) string {
	suffixes := []string{"", ".exe"}
	if isWindows() {
		suffixes = []string{".exe", ""}
	}
	var dirs []string
	if c.opts.AgentToolDir != "" {
		dirs = []string{c.opts.AgentToolDir}
	} else {
		if exe, err := os.Executable(); err == nil {
			dirs = append(dirs, filepath.Dir(exe))
		}
		if c.fixedDir != "" {
			dirs = append(dirs, c.fixedDir)
		}
	}
	// The recorded global CLI directory is a reliable location when the binary
	// is invoked from the install directory (for example via a control wrapper).
	if c.fixedDir != "" || c.opts.AgentToolDir == "" {
		if inst, err := resolveInstance(c.env, c.cwd, "", false); err == nil && inst.GlobalCLIPath != "" {
			if dir := filepath.Dir(inst.GlobalCLIPath); dir != "" {
				dirs = append(dirs, dir)
			}
		}
	}
	seen := map[string]struct{}{}
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		if _, dup := seen[dir]; dup {
			continue
		}
		seen[dir] = struct{}{}
		for _, suffix := range suffixes {
			candidate := filepath.Join(dir, name+suffix)
			if c.isExecutableFile(candidate) {
				return candidate
			}
		}
	}
	if c.opts.AgentToolDir == "" {
		for _, suffix := range suffixes {
			if path, ok := c.lookPath(name + suffix); ok && c.isExecutableFile(path) {
				return path
			}
		}
	}
	return ""
}

func (c *runContext) isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	if isWindows() {
		return true
	}
	return info.Mode().Perm()&0o111 != 0
}
