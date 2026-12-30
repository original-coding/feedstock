// Package setup implements the connector terminal setup command and the host-side
// CA download/trust commands. It keeps the external contract of the original
// implementation (options, environment variables, exit codes, secret file layout,
// permissions and system trust behaviour) while using a pure Go implementation.
package setup

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const (
	// DefaultCenterURL is the interactive / non-interactive default center address.
	DefaultCenterURL = "https://localhost:9043"
	// CenterPublicURL is the second interactive center URL choice.
	CenterPublicURL = "https://center.feedstock.internal:9043"
	// DefaultListenHost is the default connector HTTPS listen host.
	DefaultListenHost = "0.0.0.0"
	// DefaultListenPortLinux is the default listener port on Linux.
	DefaultListenPortLinux = 9044
	// DefaultListenPortWindows is the default listener port on Windows.
	DefaultListenPortWindows = 9045
	// DefaultHeartbeatIntervalMS is the default heartbeat interval.
	DefaultHeartbeatIntervalMS = 15000
	// MaxHeartbeatIntervalMS is the largest allowed heartbeat interval.
	MaxHeartbeatIntervalMS = 3600000
	// DefaultExternalIP is the default external IP recorded in the certificate SAN.
	DefaultExternalIP = "127.0.0.1"
	// ConnectorDomainSuffix is the deterministic connector domain suffix.
	ConnectorDomainSuffix = "feedstock-connector.internal"
	// MCPLoopbackHost is the fixed loopback host for the local MCP listener.
	MCPLoopbackHost = "127.0.0.1"
	// MCPEndpointPath is the fixed local MCP endpoint path.
	MCPEndpointPath = "/mcp"
	// FetchContentPath is the fixed file-content path.
	FetchContentPath = "/v1/files/content"
)

var (
	// ErrCanceled is returned by interactive prompts on EOF / read failure.
	ErrCanceled = errors.New("已取消（未读取到输入，未写入任何配置）")
	// ErrInterrupted is returned when setup is interrupted (Ctrl+C / SIGTERM).
	ErrInterrupted = errors.New("已取消（未写入任何配置）")
)

// defaultReleaseVersion is used for software_version when the caller does not
// inject the release version through WithReleaseVersion. The command entry point
// injects <app version>-<short commit>.
var defaultReleaseVersion = "0.2.0"

// CommandResult is the outcome of an external command invocation.
type CommandResult struct {
	Status int
	Err    error
}

// RunCommandFunc executes an external command. interactive means the child may
// inherit the terminal (used for interactive sudo password prompts).
type RunCommandFunc func(name string, args []string, interactive bool) CommandResult

// Terminal abstracts interactive line and no-echo secret input.
type Terminal interface {
	IsTTY() bool
	Prompt(question string) (string, error)
	PromptSecret(question string) (string, error)
}

// Option customises Run/RunCA; all options are optional.
type Option func(*runOptions)

type runOptions struct {
	stdin          io.Reader
	stdout         io.Writer
	stderr         io.Writer
	env            []string
	envSet         bool
	stdinTTY       *bool
	platform       string
	elevated       *bool
	hostname       string
	now            time.Time
	runCommand     RunCommandFunc
	dataDir        string
	installEnvPath string
	installEnvSet  bool
	cwd            string
	trustRoot      string
	trustRootSet   bool
	terminal       Terminal
	releaseVersion string
	ctx            context.Context
}

// WithIO overrides the standard streams.
func WithIO(stdin io.Reader, stdout, stderr io.Writer) Option {
	return func(o *runOptions) {
		if stdin != nil {
			o.stdin = stdin
		}
		if stdout != nil {
			o.stdout = stdout
		}
		if stderr != nil {
			o.stderr = stderr
		}
	}
}

// WithStdinTTY forces the interactive/TTY decision.
func WithStdinTTY(v bool) Option {
	return func(o *runOptions) { o.stdinTTY = &v }
}

// WithEnv overrides the process environment (KEY=VALUE entries).
func WithEnv(env []string) Option {
	return func(o *runOptions) {
		o.env = append([]string(nil), env...)
		o.envSet = true
	}
}

// WithPlatform overrides the platform ("linux", "windows", ...).
func WithPlatform(p string) Option {
	return func(o *runOptions) { o.platform = p }
}

// WithElevated overrides the privilege check used for system trust installation.
func WithElevated(v bool) Option {
	return func(o *runOptions) { o.elevated = &v }
}

// WithHostname overrides the host name used for the default PAT name.
func WithHostname(h string) Option {
	return func(o *runOptions) { o.hostname = h }
}

// WithNow overrides the clock (certificate validity checks).
func WithNow(t time.Time) Option {
	return func(o *runOptions) { o.now = t }
}

// WithRunCommand overrides external command execution (system trust installation).
func WithRunCommand(fn RunCommandFunc) Option {
	return func(o *runOptions) { o.runCommand = fn }
}

// WithDataDir sets the instance data directory (the directory holding
// connector.json). For setup it is used as the default install directory when
// no --install-dir/--config option is given; for CA commands it always selects
// the instance.
func WithDataDir(dir string) Option {
	return func(o *runOptions) { o.dataDir = dir }
}

// WithInstallEnvPath sets the install.env path that setup and ca trust update
// with CA_TRUST_STATE / CA_TRUST_STORE.
func WithInstallEnvPath(path string) Option {
	return func(o *runOptions) {
		o.installEnvPath = path
		o.installEnvSet = true
	}
}

// WithCwd overrides the working directory used to resolve relative paths.
func WithCwd(dir string) Option {
	return func(o *runOptions) { o.cwd = dir }
}

// WithTrustRoot overrides the filesystem root for system trust detection
// (the same role as CONNECTOR_CA_TRUST_ROOT).
func WithTrustRoot(root string) Option {
	return func(o *runOptions) {
		o.trustRoot = root
		o.trustRootSet = true
	}
}

// WithTerminal injects a terminal implementation (used by tests and pseudo-TTY drivers).
func WithTerminal(t Terminal) Option {
	return func(o *runOptions) { o.terminal = t }
}

// WithReleaseVersion injects the release version used as the default
// software_version (<app version>-<short commit>).
func WithReleaseVersion(v string) Option {
	return func(o *runOptions) {
		if strings.TrimSpace(v) != "" {
			o.releaseVersion = strings.TrimSpace(v)
		}
	}
}

// WithContext sets the parent context; cancellation aborts setup with exit 130.
func WithContext(ctx context.Context) Option {
	return func(o *runOptions) {
		if ctx != nil {
			o.ctx = ctx
		}
	}
}

func defaultRunCommand(name string, args []string, interactive bool) CommandResult {
	cmd := exec.Command(name, args...)
	if interactive {
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
	}
	err := cmd.Run()
	if err == nil {
		return CommandResult{Status: 0}
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return CommandResult{Status: exitErr.ExitCode(), Err: nil}
	}
	code := "ERROR"
	if errors.Is(err, exec.ErrNotFound) {
		code = "ENOENT"
	}
	return CommandResult{Status: -1, Err: errors.New(code)}
}

func (o *runOptions) envLookup(key string) (string, bool) {
	for _, entry := range o.env {
		eq := strings.IndexByte(entry, '=')
		if eq < 0 {
			continue
		}
		if entry[:eq] == key {
			value := strings.TrimSpace(entry[eq+1:])
			if value == "" {
				return "", false
			}
			return value, true
		}
	}
	return "", false
}

func (o *runOptions) resolveOptions(opts []Option) {
	o.stdin = os.Stdin
	o.stdout = os.Stdout
	o.stderr = os.Stderr
	o.env = os.Environ()
	o.platform = runtime.GOOS
	o.now = time.Now()
	o.runCommand = defaultRunCommand
	o.ctx = context.Background()
	o.releaseVersion = defaultReleaseVersion
	if cwd, err := os.Getwd(); err == nil {
		o.cwd = cwd
	}
	if host, err := os.Hostname(); err == nil {
		o.hostname = host
	}
	for _, opt := range opts {
		if opt != nil {
			opt(o)
		}
	}
	if o.hostname == "" {
		o.hostname = "host"
	}
	if o.cwd == "" {
		o.cwd = "."
	}
	if o.platform == "" {
		o.platform = runtime.GOOS
	}
}

func (o *runOptions) terminalIsTTY() bool {
	if o.stdinTTY != nil {
		return *o.stdinTTY
	}
	if o.terminal != nil {
		return o.terminal.IsTTY()
	}
	return o.platform != "windows" && isTTYFile(o.stdin)
}

func (o *runOptions) isElevated() bool {
	if o.elevated != nil {
		return *o.elevated
	}
	if o.platform == "windows" {
		res := o.runCommand("net", []string{"session"}, false)
		return res.Err == nil && res.Status == 0
	}
	if override, ok := o.envLookup("CONNECTOR_CA_TRUST_EUID"); ok {
		return override == "0"
	}
	return os.Geteuid() == 0
}

func (o *runOptions) trustRootPrefix() string {
	if o.trustRootSet {
		return strings.TrimRight(o.trustRoot, "/")
	}
	if root, ok := o.envLookup("CONNECTOR_CA_TRUST_ROOT"); ok {
		return strings.TrimRight(root, "/")
	}
	return ""
}

func (o *runOptions) stdoutf(format string, args ...any) {
	fmt.Fprintf(o.stdout, format, args...)
}

func (o *runOptions) stderrf(format string, args ...any) {
	fmt.Fprintf(o.stderr, format, args...)
}

// fileTerminal reads interactive input from a stream. On Linux it disables
// terminal echo for secret prompts; other platforms read a line without echoing
// it itself (the terminal driver may echo on platforms without termios support).
type fileTerminal struct {
	in     *os.File
	reader *bufio.Reader
	out    io.Writer
	ctx    context.Context
	tty    bool
}

func newFileTerminal(stdin io.Reader, stdout io.Writer, ctx context.Context, platform string) Terminal {
	file, _ := stdin.(*os.File)
	term := &fileTerminal{
		in:     file,
		reader: bufio.NewReader(stdin),
		out:    stdout,
		ctx:    ctx,
		tty:    file != nil && platform != "windows" && isTTYFile(file),
	}
	return term
}

func (t *fileTerminal) IsTTY() bool { return t.tty }

func (t *fileTerminal) Prompt(question string) (string, error) {
	fmt.Fprint(t.out, question)
	return t.readLine()
}

func (t *fileTerminal) PromptSecret(question string) (string, error) {
	fmt.Fprint(t.out, question)
	restore := func() {}
	if t.tty && t.in != nil {
		restore = disableEcho(t.in.Fd())
	}
	line, err := t.readLine()
	restore()
	if t.tty {
		fmt.Fprintln(t.out)
	}
	return line, err
}

func (t *fileTerminal) readLine() (string, error) {
	type result struct {
		line string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		line, err := t.reader.ReadString('\n')
		ch <- result{line: line, err: err}
	}()
	select {
	case <-t.ctx.Done():
		return "", ErrInterrupted
	case res := <-ch:
		line := strings.TrimSuffix(res.line, "\n")
		line = strings.TrimSuffix(line, "\r")
		if res.err != nil {
			if errors.Is(res.err, io.EOF) {
				if line == "" {
					return "", ErrCanceled
				}
				return line, nil
			}
			return "", ErrCanceled
		}
		return line, nil
	}
}
