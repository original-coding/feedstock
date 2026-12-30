// Package instance implements the connector global CLI and instance control entry:
// instance selection (--home / FEEDSTOCK_CONNECTOR_HOME / current pointer / default),
// status/info/start/stop/restart/logs/use/uninstall, offline `mcp config`, the
// foreground `serve` command, and dispatch to the setup/CA package and agent tools.
//
// The same binary serves both the global CLI and the per-installation control
// entry (`<install-dir>/connector.sh` or `<install-dir>\connector.cmd`). Control
// entry wrappers set FEEDSTOCK_CONNECTOR_CONTROL_ENTRY=1 and
// FEEDSTOCK_CONNECTOR_INSTALL_DIR=<install-dir> before invoking the binary; the
// control entry differs from the global CLI only in that start/restart accept
// --timeout and --home is not accepted.
package instance

import (
	"context"
	"io"
	"strings"
	"time"
)

// IO bundles the standard streams used by a run.
type IO struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// SetupRequest is passed to the setup dispatcher hook. Instance is the selected
// installation for normal `setup`; it is nil for bootstrap invocations
// (FEEDSTOCK_CONNECTOR_BOOTSTRAP=1 / hidden __setup, used by installers and
// container one-shot setup before an installation exists) and for control-entry
// `setup --help`. Args are the arguments after the `setup` command (a single
// leading `--` separator has already been removed). HostTrustMode is "auto",
// "yes" or "no" and is only meaningful for container installs, where
// --install-system-ca / --no-install-system-ca are mapped to host-side trust
// handling and stripped from Args. NonInteractive reports whether
// --non-interactive was supplied.
type SetupRequest struct {
	Instance       *Instance
	Args           []string
	IO             IO
	Env            []string
	HostTrustMode  string
	NonInteractive bool
	StdinIsTTY     bool
	StdoutIsTTY    bool
}

// SetupFunc runs the setup flow. It is wired by the command entry point to the
// setup package; when nil, `setup` fails with an actionable error (except for
// --help, which falls back to the built-in concise help).
type SetupFunc func(ctx context.Context, req SetupRequest) int

// ContainerSetupFunc optionally overrides the one-shot container execution used
// by container `setup` (primarily for tests). When nil, the instance package
// runs `docker run ... <image> setup --install-dir /data ...`.
type ContainerSetupFunc func(ctx context.Context, req SetupRequest) int

// CARequest is passed to the CA dispatcher hook. Args are the arguments after
// `ca` (for example ["download", "--out", "ca.crt", "--json"]).
type CARequest struct {
	Instance   *Instance
	Args       []string
	IO         IO
	Env        []string
	StdinIsTTY bool
}

// CAFunc runs `ca download` / `ca trust`. It is wired by the command entry point
// to the setup package; when nil, `ca` fails with an actionable error.
type CAFunc func(ctx context.Context, req CARequest) int

// ServeFunc optionally overrides the foreground `serve` implementation.
type ServeFunc func(ctx context.Context, args []string, io IO) int

// AgentFunc optionally overrides delegation of `download` / `ingest`. Args are
// the arguments that would follow `--home <instance>` (download already has
// --json appended when requested).
type AgentFunc func(ctx context.Context, inst *Instance, args []string, io IO, env []string) int

// HostTrustRequest is passed to the optional HostTrust hook used after a
// container setup. Mode is "auto", "yes" or "no".
type HostTrustRequest struct {
	Instance       *Instance
	Mode           string
	NonInteractive bool
	IO             IO
	Env            []string
}

// HostTrustFunc handles host-side system trust after a container setup. When
// nil, the instance package reuses the CA hook with a synthesized `ca trust`
// invocation.
type HostTrustFunc func(ctx context.Context, req HostTrustRequest) int

// Options configures Run / RunControl. Zero values are usable: streams default
// to the process standard streams, the environment defaults to os.Environ(),
// and the version falls back to the selected instance's SOURCE_VERSION.
type Options struct {
	IO
	// Env overrides the process environment (nil means os.Environ()).
	Env []string
	// Version is the release version printed by --version (from main).
	Version string
	// AppVersion is the application version used for MCP serverInfo.version
	// (from main). When empty it is derived from Version.
	AppVersion string
	// StdinIsTTY / StdoutIsTTY override terminal detection for interactive flows.
	StdinIsTTY  *bool
	StdoutIsTTY *bool
	// Now overrides the clock (tests).
	Now func() time.Time
	// ConnectorBinary overrides the serve binary started by standalone `start`.
	ConnectorBinary string
	// AgentToolDir overrides the directory searched for agent tools (tests).
	AgentToolDir string
	// DockerBinary overrides the docker executable name (default "docker").
	DockerBinary string
	// OnlineTimeout bounds the center online query (default 5s).
	OnlineTimeout time.Duration

	// Dispatch hooks. Hooks are optional; see each type's documentation.
	Setup          SetupFunc
	ContainerSetup ContainerSetupFunc
	CA             CAFunc
	Serve          ServeFunc
	Download       AgentFunc
	Ingest         AgentFunc
	HostTrust      HostTrustFunc
}

func normalizeOptions(opts Options) Options {
	if opts.Stdin == nil {
		opts.Stdin = defaultStdin()
	}
	if opts.Stdout == nil {
		opts.Stdout = defaultStdout()
	}
	if opts.Stderr == nil {
		opts.Stderr = defaultStderr()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.DockerBinary == "" {
		opts.DockerBinary = "docker"
	}
	if opts.OnlineTimeout <= 0 {
		opts.OnlineTimeout = 5 * time.Second
	}
	return opts
}

// Run runs the unified `feedstock-connector` command surface. When the process
// was launched as an instance control entry (FEEDSTOCK_CONNECTOR_CONTROL_ENTRY=1)
// or with the hidden `__control` subcommand, control-entry semantics apply.
func Run(ctx context.Context, args []string, opts Options) int {
	if ctx == nil {
		ctx = context.Background()
	}
	opts = normalizeOptions(opts)
	env := newEnvironment(opts.Env)
	// Hidden/bootstrap entry points take precedence over the control-entry env so
	// an installer can invoke setup even if it inherited a control-entry env.
	if len(args) > 0 && args[0] == "__setup" {
		c := newRunContext(ctx, opts, false)
		return c.runBootstrapSetup(args[1:])
	}
	if len(args) > 0 && args[0] == "__control" {
		installDir, rest, err := parseHiddenControlArgs(args[1:], env)
		if err != nil {
			return printCLIError(opts.Stderr, err)
		}
		return runControl(ctx, installDir, rest, opts)
	}
	leading := leadingCommand(args)
	// Bootstrap mode applies to direct installer setup calls regardless of
	// control entry environment.
	if envTruthy(env.Get(bootstrapEnv)) && leading == "setup" {
		return runGlobal(ctx, args, opts)
	}
	// A launched service (`serve`) must always run in global/serve mode even when
	// inherited environments carry the control-entry marker (for example a
	// connector process started by a control wrapper or the Windows tray).
	if leading == "serve" {
		return runGlobal(ctx, args, opts)
	}
	if envTruthy(env.Get(controlEntryEnv)) {
		installDir := env.Get(controlInstallDirEnv)
		return runControl(ctx, installDir, args, opts)
	}
	return runGlobal(ctx, args, opts)
}

// RunControl runs the instance control entry command surface for installDir.
// When installDir is empty, FEEDSTOCK_CONNECTOR_INSTALL_DIR and
// FEEDSTOCK_CONNECTOR_HOME are consulted in that order.
func RunControl(ctx context.Context, installDir string, args []string, opts Options) int {
	if ctx == nil {
		ctx = context.Background()
	}
	opts = normalizeOptions(opts)
	env := newEnvironment(opts.Env)
	if installDir == "" {
		installDir = env.Get(controlInstallDirEnv)
	}
	if installDir == "" {
		installDir = env.Get("FEEDSTOCK_CONNECTOR_HOME")
	}
	return runControl(ctx, installDir, args, opts)
}

// leadingCommand returns the first non-flag command token, skipping global
// options that may appear before the command.
func leadingCommand(args []string) string {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--home":
			i++
		case strings.HasPrefix(arg, "--home="), arg == "--json", arg == "--help", arg == "-h", arg == "--version", arg == "-V":
			continue
		case arg == "--":
			return ""
		case strings.HasPrefix(arg, "-"):
			continue
		default:
			return arg
		}
	}
	return ""
}

// runGlobal is the free-function entry for the global CLI mode.
func runGlobal(ctx context.Context, args []string, opts Options) int {
	c := newRunContext(ctx, opts, false)
	return c.runGlobal(ctx, args)
}

func parseHiddenControlArgs(args []string, env *environment) (string, []string, *CLIError) {
	installDir := env.Get(controlInstallDirEnv)
	i := 0
	for i < len(args) {
		arg := args[i]
		switch {
		case arg == "--install-dir":
			if i+1 >= len(args) || args[i+1] == "" {
				return "", nil, usageErr("__control --install-dir 需要一个目录", "请通过实例控制入口调用。")
			}
			installDir = args[i+1]
			i += 2
		case strings.HasPrefix(arg, "--install-dir="):
			value := strings.TrimPrefix(arg, "--install-dir=")
			if value == "" {
				return "", nil, usageErr("__control --install-dir 需要一个目录", "请通过实例控制入口调用。")
			}
			installDir = value
			i++
		default:
			// Everything from the first command token onward belongs to the
			// control command; user-supplied --install-dir there is validated (and
			// rejected) by the command itself instead of overriding the wrapper.
			return installDir, args[i:], nil
		}
	}
	return installDir, nil, nil
}
