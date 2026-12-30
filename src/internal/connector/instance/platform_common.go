package instance

import (
	"io"
	"os"
	"path/filepath"
	"strings"
)

// windowsProcess is a (pid, command line) pair returned by the Windows CIM
// process enumeration helper.
type windowsProcess struct {
	PID         int
	CommandLine string
}

const (
	controlEntryEnv      = "FEEDSTOCK_CONNECTOR_CONTROL_ENTRY"
	controlInstallDirEnv = "FEEDSTOCK_CONNECTOR_INSTALL_DIR"
	bootstrapEnv         = "FEEDSTOCK_CONNECTOR_BOOTSTRAP"
)

// ttyReader reports whether r is an interactive terminal. Character devices
// such as /dev/null and NUL are not terminals, so platform code must probe
// terminal-specific APIs (TCGETS on Linux, GetConsoleMode on Windows) instead
// of relying on os.ModeCharDevice alone.
func ttyReader(r io.Reader) bool {
	file, ok := r.(*os.File)
	if !ok || file == nil {
		return false
	}
	return isTTY(file)
}

func ttyWriter(w io.Writer) bool {
	file, ok := w.(*os.File)
	if !ok || file == nil {
		return false
	}
	return isTTY(file)
}

func (c *runContext) stdinIsTTY() bool {
	if c.opts.StdinIsTTY != nil {
		return *c.opts.StdinIsTTY
	}
	return ttyReader(c.opts.Stdin)
}

func (c *runContext) stdoutIsTTY() bool {
	if c.opts.StdoutIsTTY != nil {
		return *c.opts.StdoutIsTTY
	}
	return ttyWriter(c.opts.Stdout)
}

// userHome returns the platform home directory used for default install paths.
func userHome(env *environment) (string, bool) {
	if isWindows() {
		local := env.Get("LOCALAPPDATA")
		if local == "" {
			return "", false
		}
		return local, true
	}
	home := env.Get("HOME")
	if home == "" {
		return "", false
	}
	return home, true
}

// defaultInstallDir returns the platform default installation directory.
func defaultInstallDir(env *environment) (string, error) {
	home, ok := userHome(env)
	if !ok {
		if isWindows() {
			return "", usageErr("无法确定默认安装目录（LOCALAPPDATA 未设置）", "请设置 LOCALAPPDATA，或使用 --home <安装目录> 临时指定实例。")
		}
		return "", usageErr("无法确定默认安装目录（HOME 未设置）", "请设置 HOME，或使用 --home <安装目录> 临时指定实例。")
	}
	if isWindows() {
		return filepath.Join(home, "feedstock-connector"), nil
	}
	return filepath.Join(home, ".local", "share", "feedstock-connector"), nil
}

// pointerPathForEnv returns the current-instance pointer file location.
func pointerPathForEnv(env *environment) (string, error) {
	if isWindows() {
		local := env.Get("LOCALAPPDATA")
		if local == "" {
			return "", usageErr("无法确定当前实例指针位置（LOCALAPPDATA 未设置）", "设置 LOCALAPPDATA，或使用 --home <安装目录> 临时指定实例。")
		}
		return filepath.Join(local, "feedstock-connector", "current"), nil
	}
	if xdg := env.Get("XDG_CONFIG_HOME"); xdg != "" {
		if !filepath.IsAbs(xdg) {
			return "", usageErr("XDG_CONFIG_HOME 必须是绝对路径："+xdg, "请修正 XDG_CONFIG_HOME，或使用 --home <安装目录> 临时指定实例。")
		}
		return filepath.Join(xdg, "feedstock-connector", "current"), nil
	}
	home := env.Get("HOME")
	if home == "" {
		return "", usageErr("无法确定当前实例指针位置（请检查 HOME 与 XDG_CONFIG_HOME）", "设置 HOME，或使用 --home <安装目录> 临时指定实例。")
	}
	return filepath.Join(home, ".config", "feedstock-connector", "current"), nil
}

func stripTrailingSlashes(path string) string {
	for len(path) > 1 && (strings.HasSuffix(path, "/") || strings.HasSuffix(path, "\\")) {
		if isWindows() && len(path) == 3 && path[1] == ':' {
			break
		}
		path = path[:len(path)-1]
	}
	return path
}

func isRootPath(path string) bool {
	clean := filepath.Clean(path)
	return clean == string(filepath.Separator) || filepath.Dir(clean) == clean
}
