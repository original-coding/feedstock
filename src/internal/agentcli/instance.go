package agentcli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Instance is the resolved connector deployment selected for an agent command.
type Instance struct {
	Dir     string
	Kind    string
	Control string
	DataDir string
	Env     map[string]string
}

func instancePointerPath() (string, error) {
	if runtime.GOOS == "windows" {
		local := os.Getenv("LOCALAPPDATA")
		if local == "" {
			return "", errors.New("LOCALAPPDATA 未设置，无法确定当前实例指针位置")
		}
		return filepath.Join(local, "feedstock-connector", "current"), nil
	}
	base := os.Getenv("XDG_CONFIG_HOME")
	if base != "" {
		if !filepath.IsAbs(base) {
			return "", fmt.Errorf("XDG_CONFIG_HOME 必须是绝对路径：%s", base)
		}
	} else {
		home := os.Getenv("HOME")
		if home == "" {
			return "", errors.New("HOME 未设置，无法确定当前实例指针位置")
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "feedstock-connector", "current"), nil
}

func defaultInstallDir() (string, error) {
	if runtime.GOOS == "windows" {
		local := os.Getenv("LOCALAPPDATA")
		if local == "" {
			return "", errors.New("LOCALAPPDATA 未设置，无法确定默认安装目录")
		}
		return filepath.Join(local, "feedstock-connector"), nil
	}
	home := os.Getenv("HOME")
	if home == "" {
		return "", errors.New("HOME 未设置，无法确定默认安装目录")
	}
	return filepath.Join(home, ".local", "share", "feedstock-connector"), nil
}

func readPointer() (string, bool, error) {
	ptr, err := instancePointerPath()
	if err != nil {
		return "", false, err
	}
	dir := filepath.Dir(ptr)
	dirInfo, err := os.Lstat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("无法访问当前实例指针目录：%w", err)
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 {
		return "", false, fmt.Errorf("当前实例指针目录是符号链接，已拒绝：%s", dir)
	}
	if !dirInfo.IsDir() {
		return "", false, fmt.Errorf("当前实例指针路径不是目录：%s", dir)
	}
	fileInfo, err := os.Lstat(ptr)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("无法访问当前实例指针：%w", err)
	}
	if fileInfo.Mode()&os.ModeSymlink != 0 {
		return "", false, fmt.Errorf("当前实例指针是符号链接，已拒绝：%s", ptr)
	}
	if !fileInfo.Mode().IsRegular() {
		return "", false, fmt.Errorf("当前实例指针不是普通文件：%s", ptr)
	}
	if err := checkPointerPermissions(dir, ptr); err != nil {
		return "", false, err
	}
	if fileInfo.Size() > 8192 {
		return "", false, fmt.Errorf("当前实例指针文件过大：%s", ptr)
	}
	raw, err := os.ReadFile(ptr)
	if err != nil {
		return "", false, fmt.Errorf("无法读取当前实例指针：%w", err)
	}
	value := string(raw)
	value = strings.TrimSuffix(value, "\n")
	value = strings.TrimSuffix(value, "\r")
	if value == "" {
		return "", false, fmt.Errorf("当前实例指针内容为空：%s", ptr)
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return "", false, fmt.Errorf("当前实例指针内容非法（必须是单行绝对路径）：%s", ptr)
		}
	}
	if !filepath.IsAbs(value) {
		return "", false, fmt.Errorf("当前实例指针不是绝对路径：%s", ptr)
	}
	return value, true, nil
}

// ResolveInstance resolves --home > FEEDSTOCK_CONNECTOR_HOME > current pointer > default.
func ResolveInstance(home string, homeSet bool) (*Instance, error) {
	target := ""
	strict := false
	if homeSet {
		target = home
	} else if envHome := os.Getenv("FEEDSTOCK_CONNECTOR_HOME"); envHome != "" {
		target = envHome
	} else {
		ptr, found, err := readPointer()
		if err != nil {
			return nil, usageFailure("当前实例指针无效："+err.Error(), "请交由运维处理，或使用 --home <安装目录> 临时指定实例。")
		}
		if found {
			target = ptr
			strict = true
		} else {
			def, err := defaultInstallDir()
			if err != nil {
				return nil, usageFailure(err.Error(), "请设置 HOME/LOCALAPPDATA，或使用 --home <安装目录> 临时指定实例。")
			}
			target = def
		}
	}
	return validateInstallDir(target, strict)
}

func validateInstallDir(target string, strict bool) (*Instance, error) {
	abs, err := filepath.Abs(target)
	if err != nil {
		return nil, usageFailure("安装目录不可用："+target, "请交由运维处理，或使用 --home <安装目录> 临时指定实例。")
	}
	clean := filepath.Clean(abs)
	if clean == string(filepath.Separator) || filepath.Dir(clean) == clean {
		return nil, usageFailure("安装目录非法："+target, "请交由运维处理。")
	}
	info, err := os.Lstat(clean)
	if err != nil {
		return nil, usageFailure("安装目录不存在或不可访问："+clean, "请交由运维处理，或使用 --home <安装目录> 临时指定实例。")
	}
	if strict && info.Mode()&os.ModeSymlink != 0 {
		return nil, usageFailure("安装目录是符号链接，已拒绝："+clean, "请使用真实安装目录。")
	}
	if !info.IsDir() {
		return nil, usageFailure("安装目录不是目录："+clean, "请交由运维处理。")
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return nil, usageFailure("无法访问安装目录："+clean, "请交由运维处理。")
	}
	if strict && !samePath(resolved, clean) {
		return nil, usageFailure("安装目录路径包含符号链接或非规范路径，已拒绝："+clean, "请使用真实安装目录。")
	}
	envPath := filepath.Join(resolved, "install.env")
	envInfo, err := os.Lstat(envPath)
	if err != nil {
		return nil, usageFailure("不是有效的 feedstock 连接器安装目录（缺少 install.env）："+resolved, "请交由运维处理，或使用 --home <安装目录> 指定已有实例。")
	}
	if strict && envInfo.Mode()&os.ModeSymlink != 0 {
		return nil, usageFailure("install.env 是符号链接，已拒绝："+envPath, "请交由运维处理。")
	}
	if !envInfo.Mode().IsRegular() {
		return nil, usageFailure("install.env 不是普通文件："+envPath, "请交由运维处理。")
	}
	env, err := readEnvFile(envPath)
	if err != nil {
		return nil, usageFailure("无法读取安装状态："+envPath, "请交由运维处理。")
	}
	if env["INSTALL_FORMAT"] != "1" {
		return nil, usageFailure("安装状态格式不受支持（INSTALL_FORMAT="+env["INSTALL_FORMAT"]+"）", "请交由运维处理。")
	}
	kind := env["INSTALL_KIND"]
	switch kind {
	case "container", "standalone", "windows":
	default:
		return nil, usageFailure("安装状态缺少有效的 INSTALL_KIND（"+kind+"）", "请交由运维处理。")
	}
	control := filepath.Join(resolved, "connector.sh")
	if runtime.GOOS == "windows" {
		control = filepath.Join(resolved, "connector.cmd")
	}
	if controlInfo, err := os.Stat(control); err != nil || controlInfo.IsDir() {
		return nil, usageFailure("缺少实例控制入口："+control, "请交由运维处理。")
	}
	dataDir := env["CONNECTOR_DATA_DIR"]
	if dataDir == "" {
		dataDir = env["DATA_DIR"]
	}
	if dataDir == "" {
		dataDir = filepath.Join(resolved, "data")
	}
	if !filepath.IsAbs(dataDir) {
		dataDir = filepath.Join(resolved, dataDir)
	}
	dataDir = filepath.Clean(dataDir)
	return &Instance{Dir: resolved, Kind: kind, Control: control, DataDir: dataDir, Env: env}, nil
}

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}
