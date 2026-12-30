package instance

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type commandResult struct {
	Stdout string
	Stderr string
	Exit   int
	Err    error
}

func (c *runContext) baseEnv() []string {
	if c.env == nil {
		return os.Environ()
	}
	return c.env.Slice()
}

// childEnv returns the environment for spawned services and delegated tools.
// Control-entry markers are stripped so a spawned `serve` process or agent tool
// is never mistaken for a control-entry invocation.
func (c *runContext) childEnv() []string {
	return filterEnv(c.baseEnv(), controlEntryEnv, controlInstallDirEnv)
}

func filterEnv(env []string, drop ...string) []string {
	dropSet := make(map[string]struct{}, len(drop))
	for _, key := range drop {
		dropSet[key] = struct{}{}
	}
	out := make([]string, 0, len(env))
	for _, entry := range env {
		idx := strings.Index(entry, "=")
		key := entry
		if idx > 0 {
			key = entry[:idx]
		}
		if _, skip := dropSet[key]; skip {
			continue
		}
		out = append(out, entry)
	}
	return out
}

func (c *runContext) lookPath(name string) (string, bool) {
	if name == "" {
		return "", false
	}
	if strings.ContainsRune(name, filepath.Separator) || (isWindows() && strings.ContainsRune(name, '/')) {
		info, err := os.Stat(name)
		return name, err == nil && !info.IsDir()
	}
	pathValue := c.env.Get("PATH")
	if pathValue == "" {
		pathValue = os.Getenv("PATH")
	}
	exts := []string{""}
	if isWindows() {
		exts = []string{"", ".exe", ".cmd", ".bat", ".com"}
	}
	for _, dir := range filepath.SplitList(pathValue) {
		if dir == "" {
			continue
		}
		for _, ext := range exts {
			candidate := filepath.Join(dir, name+ext)
			info, err := os.Stat(candidate)
			if err == nil && !info.IsDir() {
				return candidate, true
			}
		}
	}
	return "", false
}

func (c *runContext) runCommand(ctx context.Context, name string, args []string, env []string, timeout time.Duration) commandResult {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	resolved := name
	if !strings.ContainsAny(name, `/\`) {
		if found, ok := c.lookPath(name); ok {
			resolved = found
		}
	}
	cmd := exec.CommandContext(ctx, resolved, args...)
	if env != nil {
		cmd.Env = env
	} else {
		cmd.Env = c.childEnv()
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	result := commandResult{Stdout: stdout.String(), Stderr: stderr.String(), Err: err}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			result.Exit = exitErr.ExitCode()
		} else {
			result.Exit = -1
		}
	}
	return result
}

// dockerEnv returns the environment for docker invocations with ambient
// Compose/connector variables removed so they cannot override the installed
// instance's compose configuration.
func (c *runContext) dockerEnv() []string {
	strip := map[string]struct{}{
		"COMPOSE_PROJECT_NAME": {}, "COMPOSE_FILE": {}, "COMPOSE_PROFILES": {}, "COMPOSE_ENV_FILES": {},
		"CONNECTOR_IMAGE": {}, "CONNECTOR_PORT": {}, "CONNECTOR_DATA_DIR": {}, "CONNECTOR_UID": {}, "HOST_GID": {},
	}
	env := c.baseEnv()
	out := make([]string, 0, len(env)+1)
	hasDockerConfig := false
	for _, entry := range env {
		idx := strings.Index(entry, "=")
		if idx <= 0 {
			out = append(out, entry)
			continue
		}
		key := entry[:idx]
		if _, drop := strip[key]; drop {
			continue
		}
		if key == "DOCKER_CONFIG" {
			hasDockerConfig = true
		}
		out = append(out, entry)
	}
	if !hasDockerConfig {
		if home := c.env.Get("HOME"); home != "" {
			dockerDir := filepath.Join(home, ".docker")
			if info, err := os.Stat(dockerDir); err == nil && info.IsDir() && isWritableDir(dockerDir) {
				// default is usable; nothing to add
			}
		}
	}
	return out
}

func isWritableDir(dir string) bool {
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	test, err := os.CreateTemp(dir, ".write-test-*")
	if err != nil {
		return false
	}
	name := test.Name()
	_ = test.Close()
	_ = os.Remove(name)
	return true
}

func (c *runContext) dockerBinary() string {
	if c.opts.DockerBinary != "" {
		return c.opts.DockerBinary
	}
	return "docker"
}

func (c *runContext) dockerAvailable(ctx context.Context) bool {
	bin := c.dockerBinary()
	if _, ok := c.lookPath(bin); !ok {
		return false
	}
	result := c.runCommand(ctx, bin, []string{"info"}, c.dockerEnv(), 10*time.Second)
	return result.Err == nil
}

func (c *runContext) containerImageAvailable(ctx context.Context, inst *Instance) bool {
	if strings.TrimSpace(inst.ConnectorImage) == "" {
		return false
	}
	bin := c.dockerBinary()
	if _, ok := c.lookPath(bin); !ok {
		return false
	}
	result := c.runCommand(ctx, bin, []string{"image", "inspect", inst.ConnectorImage}, c.dockerEnv(), 10*time.Second)
	return result.Err == nil
}

// containerStatusQueryAvailable mirrors the historical container status path:
// only when Docker, the daemon and the installed image are usable do we report
// center online state; otherwise status degrades to online:"unknown".
func containerStatusQueryAvailable(inst *Instance, opts Options) bool {
	c := &runContext{opts: normalizeOptions(opts), env: newEnvironment(opts.Env)}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if !fileExistsRegular(inst.ComposeFile) || !fileExistsRegular(inst.ConnectorEnvFile) {
		return false
	}
	if !c.dockerAvailable(ctx) {
		return false
	}
	return c.containerImageAvailable(ctx, inst)
}

func (c *runContext) composeArgs(inst *Instance, args ...string) []string {
	base := []string{
		"compose",
		"-p", inst.ProjectName,
		"--env-file", inst.ConnectorEnvFile,
		"-f", inst.ComposeFile,
	}
	return append(base, args...)
}

func (c *runContext) requireContainerRuntime(ctx context.Context, inst *Instance, retry string) *CLIError {
	bin := c.dockerBinary()
	if _, ok := c.lookPath(bin); !ok {
		return runtimeErr("未找到 Docker；无法管理容器化连接器。", "请先安装并启动 Docker，然后重试：feedstock-connector "+retry)
	}
	if strings.TrimSpace(inst.ConnectorImage) == "" {
		return runtimeErr("install.env 缺少 CONNECTOR_IMAGE；无法管理连接器容器。", "请重新运行连接器安装器恢复安装。")
	}
	if !fileExistsRegular(inst.ConnectorEnvFile) {
		return runtimeErr("缺少运行期 env 文件："+inst.ConnectorEnvFile, "请重新运行连接器安装器恢复安装。")
	}
	if !fileExistsRegular(inst.ComposeFile) {
		return runtimeErr("缺少 Compose 文件："+inst.ComposeFile, "请重新运行连接器安装器恢复安装。")
	}
	if !c.dockerAvailable(ctx) {
		return runtimeErr("Docker 服务不可用；无法管理容器化连接器。", "请启动 Docker 服务后重试：feedstock-connector "+retry+"（或先运行 feedstock-connector status 检查）")
	}
	return nil
}

// containerProcessState determines the container process state from docker
// compose. docker missing → unknown; compose query failure → unknown; no
// container → stopped; running/restarting → running; exited/dead/... → stopped.
func (c *runContext) containerProcessState(ctx context.Context, inst *Instance) (string, bool) {
	bin := c.dockerBinary()
	if _, ok := c.lookPath(bin); !ok {
		return processUnknown, true
	}
	if !fileExistsRegular(inst.ComposeFile) || !fileExistsRegular(inst.ConnectorEnvFile) {
		return processUnknown, true
	}
	ps := c.runCommand(ctx, bin, c.composeArgs(inst, "ps", "-q", "connector"), c.dockerEnv(), 10*time.Second)
	if ps.Err != nil {
		return processUnknown, true
	}
	cid := ""
	for _, line := range strings.Split(ps.Stdout, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			cid = trimmed
			break
		}
	}
	if cid == "" {
		return processStopped, false
	}
	inspect := c.runCommand(ctx, bin, []string{"inspect", "-f", "{{.State.Status}}", cid}, c.dockerEnv(), 10*time.Second)
	if inspect.Err != nil {
		return processUnknown, false
	}
	switch strings.TrimSpace(inspect.Stdout) {
	case "running", "restarting":
		return processRunning, false
	case "exited", "dead", "created", "paused", "removing":
		return processStopped, false
	default:
		return processUnknown, false
	}
}

func (c *runContext) waitContainerReady(ctx context.Context, inst *Instance, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	bin := c.dockerBinary()
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return false
		}
		ps := c.runCommand(ctx, bin, c.composeArgs(inst, "ps", "-q", "connector"), c.dockerEnv(), 5*time.Second)
		if ps.Err == nil {
			cid := ""
			for _, line := range strings.Split(ps.Stdout, "\n") {
				if trimmed := strings.TrimSpace(line); trimmed != "" {
					cid = trimmed
					break
				}
			}
			if cid != "" {
				inspect := c.runCommand(ctx, bin, []string{"inspect", "-f", "{{if .State.Health}}{{.State.Health.Status}}{{else}}{{.State.Status}}{{end}}", cid}, c.dockerEnv(), 5*time.Second)
				if inspect.Err == nil {
					switch strings.TrimSpace(inspect.Stdout) {
					case "healthy", "running":
						return true
					}
				}
			}
		}
		if !sleepCtx(ctx, 500*time.Millisecond) {
			return false
		}
	}
	return false
}

func (c *runContext) composeLogs(ctx context.Context, inst *Instance, lines int, follow bool) commandResult {
	args := c.composeArgs(inst, "logs", "--no-color", "--tail", itoa(lines))
	if follow {
		args = append(args, "-f")
	}
	args = append(args, "connector")
	dockerPath := c.dockerBinary()
	if !strings.ContainsAny(dockerPath, `/\`) {
		if found, ok := c.lookPath(dockerPath); ok {
			dockerPath = found
		}
	}
	cmd := exec.CommandContext(ctx, dockerPath, args...)
	cmd.Env = c.dockerEnv()
	cmd.Stdout = c.opts.Stdout
	cmd.Stderr = c.opts.Stderr
	err := cmd.Run()
	result := commandResult{Err: err}
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			result.Exit = exitErr.ExitCode()
		} else {
			result.Exit = 1
		}
	}
	return result
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
