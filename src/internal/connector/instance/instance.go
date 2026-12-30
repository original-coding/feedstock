package instance

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Instance is a validated connector installation.
type Instance struct {
	// Dir is the canonical installation root (contains app/, data/, connector.sh|.cmd, install.env).
	Dir string
	// Kind is container, standalone or windows.
	Kind string
	// DataDir is the host data directory (contains connector.json, secrets/, storage/).
	// For container installs this is the host side of the container's /data mount.
	DataDir string
	// EnvPath is the install.env path.
	EnvPath string
	// ConfigPath is <DataDir>/connector.json.
	ConfigPath string
	// PATFile is <DataDir>/secrets/pat.txt.
	PATFile string
	// ControlEntry is <Dir>/connector.sh (or connector.cmd for windows installs).
	ControlEntry string
	// SourceVersion is SOURCE_VERSION from install.env (may be empty).
	SourceVersion string
	// Env is the parsed install.env content.
	Env map[string]string

	AppDir           string
	ComposeFile      string
	ConnectorEnvFile string
	ProjectName      string
	ConnectorPort    string
	MCPPort          string
	ConnectorImage   string
	ConnectorUID     string
	HostUID          string
	HostGID          string
	GlobalCLIPath    string
	LogDir           string
	OutLog           string
	ErrLog           string
	PidFile          string
	TrayPidFile      string
}

const (
	KindContainer  = "container"
	KindStandalone = "standalone"
	KindWindows    = "windows"
)

func validKind(kind string) bool {
	switch kind {
	case KindContainer, KindStandalone, KindWindows:
		return true
	}
	return false
}

// canonicalPath resolves symlinks when possible and falls back to an absolute
// cleaned path.
func canonicalPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	if abs, err := filepath.Abs(path); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(path)
}

func samePath(a, b string) bool {
	left := filepath.Clean(a)
	right := filepath.Clean(b)
	if isWindows() {
		return strings.EqualFold(left, right)
	}
	return left == right
}

func absAgainstCwd(path, cwd string) string {
	if filepath.IsAbs(path) {
		return path
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	return filepath.Join(cwd, path)
}

// ResolveInstance resolves --home > FEEDSTOCK_CONNECTOR_HOME > current pointer >
// default installation directory against the process environment.
func ResolveInstance(home string, homeSet bool) (*Instance, error) {
	env := newEnvironment(nil)
	cwd, _ := os.Getwd()
	return resolveInstance(env, cwd, home, homeSet)
}

func resolveInstance(env *environment, cwd, home string, homeSet bool) (*Instance, *CLIError) {
	var target string
	strict := false
	switch {
	case homeSet:
		if home == "" {
			return nil, usageErr("--home 不能为空", "例如: feedstock-connector --home /opt/feedstock-connector status")
		}
		target = absAgainstCwd(home, cwd)
	case env.Get("FEEDSTOCK_CONNECTOR_HOME") != "":
		target = absAgainstCwd(env.Get("FEEDSTOCK_CONNECTOR_HOME"), cwd)
	default:
		value, found, err := readPointer(env)
		if err != nil {
			if cli, ok := err.(*CLIError); ok {
				return nil, cli
			}
			return nil, usageErr(err.Error(), "使用 --home <安装目录> 临时指定实例，或重新运行 feedstock-connector use <安装目录>。")
		}
		if found {
			target = value
			strict = true
		} else {
			def, defErr := defaultInstallDir(env)
			if defErr != nil {
				if cli, ok := defErr.(*CLIError); ok {
					return nil, cli
				}
				return nil, usageErr(defErr.Error(), "使用 --home <安装目录> 临时指定实例。")
			}
			target = def
		}
	}
	return loadInstanceAt(target, strict, env)
}

// LoadInstance validates an installation directory (non-strict, like --home).
func LoadInstance(dir string) (*Instance, error) {
	env := newEnvironment(nil)
	return loadInstanceAt(dir, false, env)
}

// loadInstanceAt validates an installation directory. In strict mode the path
// must be canonical (no symlinked components, no trailing-slash mismatch) and
// install.env must not be a symlink; strict mode is used for pointer contents
// and `use`.
func loadInstanceAt(target string, strict bool, env *environment) (*Instance, *CLIError) {
	if strings.TrimSpace(target) == "" {
		return nil, usageErr("安装目录不能为空", "请传入连接器安装目录，例如 feedstock-connector use $HOME/.local/share/feedstock-connector")
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		return nil, usageErr("安装目录不可用："+target, "请确认安装目录后重试。")
	}
	cleaned := stripTrailingSlashes(filepath.Clean(abs))
	if isRootPath(cleaned) {
		return nil, usageErr("安装目录非法："+target, "请传入具体安装目录，例如 feedstock-connector use $HOME/.local/share/feedstock-connector")
	}
	info, statErr := os.Lstat(cleaned)
	if statErr != nil {
		if isNotExist(statErr) {
			return nil, usageErr("安装目录不存在或不是目录："+cleaned, "请确认安装目录；尚未安装时请先安装连接器，或用 --home <安装目录> 指定已有实例。")
		}
		return nil, usageErr("安装目录不存在或不可访问："+cleaned, "请检查目录权限后重试。")
	}
	if info.Mode()&os.ModeSymlink != 0 {
		if strict {
			return nil, usageErr("安装目录是符号链接，已拒绝: "+cleaned, "请传入真实安装目录（不要使用符号链接）。")
		}
	}
	if !info.IsDir() {
		if info.Mode()&os.ModeSymlink != 0 {
			// Lstat reports the link itself; resolve to make sure it points at a directory.
			if resolved, evalErr := filepath.EvalSymlinks(cleaned); evalErr == nil {
				if targetInfo, targetErr := os.Stat(resolved); targetErr == nil && targetInfo.IsDir() {
					return buildInstance(resolved, cleaned, strict, env)
				}
			}
		}
		return nil, usageErr("安装目录不存在或不是目录："+cleaned, "请确认安装目录；尚未安装时请先安装连接器，或用 --home <安装目录> 指定已有实例。")
	}
	resolved, evalErr := filepath.EvalSymlinks(cleaned)
	if evalErr != nil {
		return nil, usageErr("无法访问安装目录："+cleaned, "请检查目录权限后重试。")
	}
	if strict && !samePath(resolved, cleaned) {
		return nil, usageErr("安装目录路径包含符号链接或非规范路径，已拒绝: "+cleaned+"（实际路径 "+resolved+"）", "请传入规范的真实绝对路径。")
	}
	return buildInstance(resolved, cleaned, strict, env)
}

func buildInstance(dir, requested string, strict bool, env *environment) (*Instance, *CLIError) {
	envPath := filepath.Join(dir, "install.env")
	envInfo, err := os.Lstat(envPath)
	if err != nil {
		if isNotExist(err) {
			return nil, usageErr("不是有效的 feedstock 连接器安装目录（缺少 install.env）："+dir, "请使用连接器安装器安装；若已安装，请检查 --home <安装目录> 是否指向安装目录。")
		}
		return nil, usageErr("无法访问安装状态文件："+envPath, "请检查目录权限后重试。")
	}
	if envInfo.Mode()&os.ModeSymlink != 0 {
		if strict {
			return nil, usageErr("install.env 是符号链接，已拒绝: "+envPath, "请重新安装连接器或使用真实安装目录。")
		}
	}
	if !envInfo.Mode().IsRegular() {
		return nil, usageErr("install.env 不是普通文件："+envPath, "请重新运行连接器安装器升级/修复安装。")
	}
	values, err := readEnvFile(envPath)
	if err != nil {
		return nil, usageErr("无法读取安装状态文件："+envPath, "请重新运行连接器安装器升级/修复安装。")
	}
	if values["INSTALL_FORMAT"] != "1" {
		return nil, usageErr("安装状态文件无效（INSTALL_FORMAT 必须为 1）："+envPath, "请重新运行连接器安装器升级/修复安装。")
	}
	kind := strings.TrimSpace(values["INSTALL_KIND"])
	if !validKind(kind) {
		return nil, usageErr("安装状态缺少或包含非法的 INSTALL_KIND（需要 container|standalone|windows）："+envPath, "请使用新版连接器安装器重新安装/升级（旧安装布局不再支持）。")
	}
	if stateInstallDir := strings.TrimSpace(values["INSTALL_DIR"]); stateInstallDir != "" {
		candidate := stateInstallDir
		if !filepath.IsAbs(candidate) {
			candidate = filepath.Join(dir, candidate)
		}
		if !samePath(canonicalPath(candidate), dir) {
			return nil, usageErr("安装状态与当前目录不一致（install.env 的 INSTALL_DIR="+stateInstallDir+"，当前安装目录="+dir+"）", "请使用安装目录对应的路径执行，或重新运行连接器安装器。")
		}
	}

	controlName := "connector.sh"
	if kind == KindWindows {
		controlName = "connector.cmd"
	}
	controlEntry := filepath.Join(dir, controlName)
	controlInfo, controlErr := os.Stat(controlEntry)
	if controlErr != nil || controlInfo.IsDir() {
		return nil, usageErr("缺少实例控制入口："+controlEntry, "请重新运行连接器安装器恢复安装（"+controlName+" 应位于安装目录）。")
	}

	dataDir := strings.TrimSpace(values["CONNECTOR_DATA_DIR"])
	if dataDir == "" {
		dataDir = strings.TrimSpace(values["DATA_DIR"])
	}
	if dataDir == "" {
		dataDir = "data"
	}
	if !filepath.IsAbs(dataDir) {
		dataDir = filepath.Join(dir, dataDir)
	}
	dataDir = filepath.Clean(dataDir)

	connectorEnv := map[string]string{}
	connectorEnvPath := filepath.Join(dir, "connector.env")
	if fileExistsRegular(connectorEnvPath) {
		if parsed, parseErr := readEnvFile(connectorEnvPath); parseErr == nil {
			connectorEnv = parsed
		}
	}
	pick := func(keys ...string) string {
		for _, key := range keys {
			if value := strings.TrimSpace(values[key]); value != "" {
				return value
			}
		}
		return ""
	}
	pickConnector := func(keys ...string) string {
		for _, key := range keys {
			if value := strings.TrimSpace(connectorEnv[key]); value != "" {
				return value
			}
		}
		return ""
	}

	inst := &Instance{
		Dir:              dir,
		Kind:             kind,
		DataDir:          dataDir,
		EnvPath:          envPath,
		ConfigPath:       filepath.Join(dataDir, "connector.json"),
		PATFile:          filepath.Join(dataDir, "secrets", "pat.txt"),
		ControlEntry:     controlEntry,
		SourceVersion:    strings.TrimSpace(values["SOURCE_VERSION"]),
		Env:              values,
		AppDir:           filepath.Join(dir, "app"),
		ComposeFile:      filepath.Join(dir, "app", "docker", "connector-compose.yaml"),
		ConnectorEnvFile: connectorEnvPath,
		ProjectName:      pick("PROJECT_NAME"),
		ConnectorPort:    pick("CONNECTOR_PORT"),
		MCPPort:          pick("MCP_PORT"),
		ConnectorImage:   pick("CONNECTOR_IMAGE"),
		ConnectorUID:     pick("CONNECTOR_UID"),
		HostUID:          pick("HOST_UID"),
		HostGID:          pick("HOST_GID"),
		GlobalCLIPath:    pick("GLOBAL_CLI_PATH"),
		LogDir:           filepath.Join(dir, "logs"),
		OutLog:           filepath.Join(dir, "logs", "connector.out.log"),
		ErrLog:           filepath.Join(dir, "logs", "connector.err.log"),
		TrayPidFile:      filepath.Join(dir, "logs", "tray.pid"),
	}
	if inst.ProjectName == "" {
		inst.ProjectName = pickConnector("COMPOSE_PROJECT_NAME")
	}
	if inst.ProjectName == "" {
		inst.ProjectName = "feedstock-connector"
	}
	if inst.ConnectorPort == "" {
		inst.ConnectorPort = pickConnector("CONNECTOR_PORT")
	}
	if inst.ConnectorPort == "" {
		if kind == KindWindows {
			inst.ConnectorPort = "9045"
		} else {
			inst.ConnectorPort = "9044"
		}
	}
	if inst.MCPPort == "" {
		inst.MCPPort = pickConnector("MCP_PORT")
	}
	if inst.ConnectorImage == "" {
		inst.ConnectorImage = pickConnector("CONNECTOR_IMAGE")
	}
	if inst.ConnectorUID == "" {
		inst.ConnectorUID = pickConnector("CONNECTOR_UID")
	}
	if inst.ConnectorUID == "" {
		inst.ConnectorUID = currentUID()
	}
	if inst.HostUID == "" {
		inst.HostUID = currentUID()
	}
	if inst.HostGID == "" {
		inst.HostGID = pickConnector("HOST_GID")
	}
	if inst.HostGID == "" {
		inst.HostGID = currentGID()
	}
	if kind == KindWindows {
		inst.PidFile = filepath.Join(dir, "logs", "connector.pid")
	} else {
		inst.PidFile = filepath.Join(dir, ".run", "connector.pid")
	}
	return inst, nil
}

// useTargetDir validates the operand of `use`: it must be an absolute, canonical
// installation directory without symlinked components.
func useTargetDir(raw string, env *environment) (*Instance, *CLIError) {
	_ = env
	if strings.TrimSpace(raw) == "" {
		return nil, usageErr("use 的安装目录不能为空", "例如: feedstock-connector use $HOME/.local/share/feedstock-connector")
	}
	cleaned := stripTrailingSlashes(raw)
	if !filepath.IsAbs(cleaned) {
		return nil, usageErr("use 需要绝对路径安装目录: "+raw, "请传入绝对路径，例如 feedstock-connector use $HOME/.local/share/feedstock-connector")
	}
	if isRootPath(cleaned) {
		return nil, usageErr("use 的安装目录非法: "+raw, "请传入具体安装目录，例如 feedstock-connector use $HOME/.local/share/feedstock-connector")
	}
	return loadInstanceAt(cleaned, true, env)
}

// IsControlEntryPath reports whether path looks like an instance control entry
// for the given platform.
func IsControlEntryPath(path string) bool {
	base := filepath.Base(path)
	return base == "connector.sh" || base == "connector.cmd"
}

func platformName() string {
	if runtime.GOOS == "windows" {
		return "windows"
	}
	return runtime.GOOS
}

// wrapCLIError adapts a plain error to a CLIError.
func wrapCLIError(err error) *CLIError {
	if err == nil {
		return nil
	}
	var cli *CLIError
	if errors.As(err, &cli) {
		return cli
	}
	return runtimeErr(err.Error(), "请交由运维处理。")
}
