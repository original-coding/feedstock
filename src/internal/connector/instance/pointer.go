package instance

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const maxPointerBytes = 8192

var errPointerNotFound = errors.New("pointer not found")

// ReadCurrentPointer returns the current instance directory from the pointer
// file. found is false when the pointer (or its directory) does not exist.
func ReadCurrentPointer() (string, bool, error) {
	env := newEnvironment(nil)
	return readPointer(env)
}

// CurrentPointerPath returns the absolute path of the current-instance pointer.
func CurrentPointerPath() (string, error) {
	return pointerPathForEnv(newEnvironment(nil))
}

// WriteCurrentPointer validates installDir as a strict installation and
// atomically updates the current-instance pointer. It returns the pointer path.
func WriteCurrentPointer(installDir string) (string, error) {
	env := newEnvironment(nil)
	inst, err := useTargetDir(installDir, env)
	if err != nil {
		return "", err
	}
	return writePointer(inst.Dir, env)
}

// readPointer validates and reads the current-instance pointer. It returns
// (value, false, nil) when the pointer is absent so callers can fall back to
// the default installation directory.
func readPointer(env *environment) (string, bool, error) {
	ptr, pathErr := pointerPathForEnv(env)
	if pathErr != nil {
		return "", false, pathErr
	}
	dir := filepath.Dir(ptr)

	dirInfo, err := os.Lstat(dir)
	if err != nil {
		if isNotExist(err) {
			return "", false, nil
		}
		return "", false, usageErr("无法访问当前实例指针目录："+dir, "请交由运维处理，或使用 --home <安装目录> 临时指定实例。")
	}
	if dirInfo.Mode()&os.ModeSymlink != 0 {
		return "", false, usageErr("当前实例指针目录是符号链接，已拒绝: "+dir, "移除该符号链接后重新运行 feedstock-connector use <安装目录>，或使用 --home <安装目录> 临时指定实例。")
	}
	if !dirInfo.IsDir() {
		return "", false, usageErr("当前实例指针路径不是目录: "+dir, "检查并移除该路径后重新运行 feedstock-connector use <安装目录>，或使用 --home <安装目录>。")
	}

	fileInfo, err := os.Lstat(ptr)
	if err != nil {
		if isNotExist(err) {
			return "", false, nil
		}
		return "", false, usageErr("无法访问当前实例指针："+ptr, "请交由运维处理，或使用 --home <安装目录> 临时指定实例。")
	}
	if fileInfo.Mode()&os.ModeSymlink != 0 {
		return "", false, usageErr("当前实例指针是符号链接，已拒绝: "+ptr, "移除该符号链接后重新运行 feedstock-connector use <安装目录>，或使用 --home <安装目录> 临时指定实例。")
	}
	if !fileInfo.Mode().IsRegular() {
		return "", false, usageErr("当前实例指针不是普通文件: "+ptr, "移除该路径后重新运行 feedstock-connector use <安装目录>，或使用 --home <安装目录>。")
	}
	if err := checkPointerPermissions(dir, ptr); err != nil {
		return "", false, usageErr(err.Error(), "修复指针权限/属主后重试，或重新运行 feedstock-connector use <安装目录>；也可使用 --home <安装目录> 临时指定实例。")
	}
	if fileInfo.Size() > maxPointerBytes {
		return "", false, usageErr("当前实例指针文件过大: "+ptr, "重新运行 feedstock-connector use <安装目录> 更新指针。")
	}
	raw, err := os.ReadFile(ptr)
	if err != nil {
		return "", false, usageErr("无法读取当前实例指针："+ptr, "请检查权限后重试，或使用 --home <安装目录> 临时指定实例。")
	}
	value, err := parsePointerContent(raw, ptr)
	if err != nil {
		return "", false, usageErr(err.Error(), "重新运行 feedstock-connector use <安装目录> 更新指针，或使用 --home <安装目录> 临时指定实例。")
	}
	return value, true, nil
}

func parsePointerContent(raw []byte, ptr string) (string, error) {
	if strings.IndexByte(string(raw), 0) >= 0 {
		return "", fmt.Errorf("当前实例指针包含非法 NUL 字节: %s", ptr)
	}
	value := string(raw)
	value = strings.TrimSuffix(value, "\n")
	if value == "" {
		return "", fmt.Errorf("当前实例指针内容为空: %s", ptr)
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("当前实例指针内容非法（必须是单行绝对路径）: %s", ptr)
		}
	}
	if !filepath.IsAbs(value) {
		return "", fmt.Errorf("当前实例指针不是绝对路径: %s", ptr)
	}
	return value, nil
}

// writePointer atomically writes target (a canonical absolute installation
// directory) into the current-instance pointer with directory 0700 / file 0600.
func writePointer(target string, env *environment) (string, error) {
	ptr, pathErr := pointerPathForEnv(env)
	if pathErr != nil {
		return "", pathErr
	}
	dir := filepath.Dir(ptr)

	if dirInfo, err := os.Lstat(dir); err == nil {
		if dirInfo.Mode()&os.ModeSymlink != 0 {
			return "", usageErr("当前实例指针目录是符号链接，已拒绝覆盖: "+dir, "请移除该符号链接后重试；原指针未修改。")
		}
		if !dirInfo.IsDir() {
			return "", usageErr("当前实例指针路径不是目录: "+dir, "检查并移除该路径后重试；原指针未修改。")
		}
		if err := checkPointerDirOwner(dir); err != nil {
			return "", usageErr(err.Error(), "请检查该目录权限/属主后重试；原指针未修改。")
		}
	} else if isNotExist(err) {
		if mkErr := os.MkdirAll(dir, 0o700); mkErr != nil {
			return "", usageErr("无法创建当前实例指针目录: "+dir, "请检查目录权限后重试；原指针未修改。")
		}
	} else {
		return "", usageErr("无法访问当前实例指针目录: "+dir, "请检查目录权限后重试；原指针未修改。")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return "", usageErr("无法设置当前实例指针目录权限为 700: "+dir, "请检查目录权限后重试；原指针未修改。")
	}

	if fileInfo, err := os.Lstat(ptr); err == nil {
		if fileInfo.Mode()&os.ModeSymlink != 0 {
			return "", usageErr("当前实例指针文件是符号链接，已拒绝覆盖: "+ptr, "请移除该符号链接后重试；原指针未修改。")
		}
		if !fileInfo.Mode().IsRegular() {
			return "", usageErr("当前实例指针不是普通文件: "+ptr, "请移除该路径后重试；原指针未修改。")
		}
		if err := checkPointerFileOwner(ptr); err != nil {
			return "", usageErr(err.Error(), "请检查该文件属主后重试；原指针未修改。")
		}
	} else if !isNotExist(err) {
		return "", usageErr("无法访问当前实例指针: "+ptr, "请检查权限后重试；原指针未修改。")
	}

	tmp, err := os.CreateTemp(dir, ".current.*")
	if err != nil {
		return "", usageErr("无法在指针目录创建临时文件: "+dir, "请检查目录权限后重试；原指针未修改。")
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return "", usageErr("无法设置当前实例指针权限为 600: "+tmpPath, "请检查文件系统后重试；原指针未修改。")
	}
	if _, err := tmp.WriteString(target + "\n"); err != nil {
		cleanup()
		return "", usageErr("写入当前实例指针临时文件失败: "+tmpPath, "请检查磁盘空间与目录权限后重试；原指针未修改。")
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return "", usageErr("同步当前实例指针临时文件失败: "+tmpPath, "请检查磁盘状态后重试；原指针未修改。")
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", usageErr("关闭当前实例指针临时文件失败: "+tmpPath, "请检查磁盘状态后重试；原指针未修改。")
	}
	if err := os.Rename(tmpPath, ptr); err != nil {
		_ = os.Remove(tmpPath)
		return "", usageErr("更新当前实例指针失败: "+ptr, "请检查目录权限后重试；原指针未修改。")
	}
	tightenPointerACL(dir, ptr)
	return ptr, nil
}

type pointerRelation string

const (
	pointerMissing pointerRelation = "missing"
	pointerSelf    pointerRelation = "self"
	pointerOther   pointerRelation = "other"
	pointerInvalid pointerRelation = "invalid"
)

// inspectPointer classifies the current pointer relative to installDir for
// uninstall decisions. detail carries a non-secret explanation for invalid
// states.
func inspectPointer(installDir string, env *environment) (relation pointerRelation, ptrPath string, detail string) {
	ptr, err := pointerPathForEnv(env)
	if err != nil {
		return pointerMissing, "", ""
	}
	value, found, readErr := readPointer(env)
	if readErr != nil {
		return pointerInvalid, ptr, readErr.Error()
	}
	if !found {
		return pointerMissing, ptr, ""
	}
	selfReal := canonicalPath(installDir)
	ptrReal := canonicalPath(value)
	if samePath(selfReal, ptrReal) {
		return pointerSelf, ptr, ""
	}
	return pointerOther, ptr, value
}
