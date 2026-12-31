package instance

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// runUninstall implements `uninstall [--purge-data] [--yes]`.
func (c *runContext) runUninstall(ctx context.Context, inst *Instance, purge, yes bool) int {
	// Validate the data directory before prompting or deleting anything when
	// --purge-data was requested explicitly.
	if purge {
		if ok, _ := dataDirInsideInstall(inst); !ok {
			return printCLIError(c.opts.Stderr, usageErr(
				"拒绝删除不在安装目录内的数据目录："+inst.DataDir,
				"请确认 data/ 位于安装目录内；如数据在外部，请手动备份/删除，或先不带 --purge-data 卸载。"))
		}
	}

	if !yes {
		if !c.stdinIsTTY() {
			return printCLIError(c.opts.Stderr, usageErr(
				"非交互模式卸载需要显式确认：请追加 --yes（如需删除 data/ 再加 --purge-data）",
				"示例：feedstock-connector uninstall --yes"))
		}
		reader := bufio.NewReader(c.opts.Stdin)
		fmt.Fprintf(c.opts.Stdout, "确认卸载 feedstock 连接器实例？\n  安装目录: %s\n  数据目录: %s（后续可选择是否清除，默认保留）\n", inst.Dir, inst.DataDir)
		fmt.Fprint(c.opts.Stdout, "继续卸载？[y/N]: ")
		answer := readPromptLine(reader)
		if !isYesAnswer(answer) {
			fmt.Fprint(c.opts.Stdout, "已取消，未做任何更改。\n")
			return 0
		}
		fmt.Fprintf(c.opts.Stdout, "是否同时清除数据目录？默认保留（不删除）。\n  数据目录: %s\n  清除后 connector.json、PAT、TLS 私钥、原文存储将永久删除且不可恢复。\n  输入 y 才会删除数据目录；直接回车或输入 n 保留。\n", inst.DataDir)
		fmt.Fprint(c.opts.Stdout, "清除数据目录？[y/N]（默认保留）: ")
		answer = readPromptLine(reader)
		if isYesAnswer(answer) {
			purge = true
		} else {
			purge = false
			fmt.Fprint(c.opts.Stdout, "已选择保留数据目录。\n")
		}
	}
	if purge {
		if ok, _ := dataDirInsideInstall(inst); !ok {
			return printCLIError(c.opts.Stderr, usageErr(
				"拒绝删除不在安装目录内的数据目录："+inst.DataDir,
				"请确认 data/ 位于安装目录内；如数据在外部，请手动备份/删除，或重新卸载并选择保留数据。"))
		}
	}

	relation, ptrPath, detail := inspectPointer(inst.Dir, c.env)

	// Stop the running service first (best effort for uninstall).
	switch inst.Kind {
	case KindContainer:
		if c.dockerAvailable(ctx) {
			down := c.runCommand(ctx, c.dockerBinary(), c.composeArgs(inst, "down", "--remove-orphans"), c.dockerEnv(), 60*time.Second)
			if down.Err == nil {
				fmt.Fprint(c.opts.Stdout, "已停止并移除连接器容器。\n")
			} else {
				fmt.Fprint(c.opts.Stderr, "提示：未能停止/移除连接器容器（Docker 不可用或容器不存在）；继续卸载安装文件。\n")
			}
		} else {
			fmt.Fprint(c.opts.Stderr, "提示：未找到 Docker，跳过容器清理；继续卸载安装文件。\n")
		}
	case KindWindows:
		if out, err := c.stopWindows(ctx, inst); err != nil {
			fmt.Fprintf(c.opts.Stderr, "提示：停止连接器进程失败（%s）；继续卸载安装文件。\n", err.Message)
		} else if strings.TrimSpace(out) != "" {
			fmt.Fprint(c.opts.Stdout, out)
		}
	default:
		if out, err := c.stopStandalone(ctx, inst); err != nil {
			fmt.Fprintf(c.opts.Stderr, "提示：停止连接器进程失败（%s）；继续卸载安装文件。\n", err.Message)
		} else if strings.TrimSpace(out) != "" {
			fmt.Fprint(c.opts.Stdout, out)
		}
	}

	// Remove installation files; every target is validated to stay inside the
	// install directory and symlinks are unlinked without being followed.
	dataInsideInstall, _ := dataDirInsideInstall(inst)
	removeTargets := []string{
		inst.AppDir,
		inst.LogDir,
		filepath.Join(inst.Dir, ".run"),
		filepath.Join(inst.Dir, ".docker-config"),
		filepath.Join(inst.Dir, "skills"),
		inst.ConnectorEnvFile,
		filepath.Join(inst.Dir, "install-info.txt"),
		inst.EnvPath,
		inst.ControlEntry,
		filepath.Join(inst.Dir, "connector-ca-trust.sh"),
	}
	if inst.Kind == KindWindows {
		removeTargets = append(removeTargets,
			filepath.Join(inst.Dir, "connector.ps1"),
			filepath.Join(inst.Dir, "uninstall-connector-windows.cmd"),
			filepath.Join(inst.Dir, "uninstall-connector-windows.ps1"),
		)
	}
	if dataInsideInstall {
		// Legacy agent task directories are temporary state; remove leftovers even
		// when the data directory itself is preserved.
		removeTargets = append(removeTargets,
			filepath.Join(inst.DataDir, ".download-tmp"),
			filepath.Join(inst.DataDir, ".ingest-tmp"),
		)
	}
	for _, target := range removeTargets {
		if err := safeRemoveInstallPath(inst.Dir, target); err != nil {
			return printCLIError(c.opts.Stderr, runtimeErr("无法移除安装文件："+target+"（"+err.Error()+"）", "请检查文件权限后重试：feedstock-connector uninstall --yes"))
		}
	}

	// Global CLI, agent CLI (plus legacy agent-tool leftovers), pointer and
	// Windows-specific artifacts are only touched when the current pointer points
	// at this installation.
	c.removeSharedArtifacts(ctx, inst, relation, ptrPath, detail)
	if inst.Kind == KindWindows {
		// Remove <InstallDir>\bin only if the installer-created fallback CLI
		// directory is now empty.
		_ = os.Remove(filepath.Join(inst.Dir, "bin"))
	}

	if purge {
		if err := safeRemoveInstallPath(inst.Dir, inst.DataDir); err != nil {
			return printCLIError(c.opts.Stderr, runtimeErr("无法删除数据目录："+inst.DataDir+"（"+err.Error()+"）", "请检查文件权限后重试，或手动删除该目录。"))
		}
		fmt.Fprintf(c.opts.Stdout, "数据目录已删除：%s\n", inst.DataDir)
	} else {
		if _, err := os.Lstat(inst.DataDir); err == nil {
			fmt.Fprintf(c.opts.Stdout, "数据目录已保留：%s\n", inst.DataDir)
		}
	}

	_ = os.Remove(inst.Dir)
	fmt.Fprint(c.opts.Stdout, "卸载完成。\n")
	if purge {
		fmt.Fprint(c.opts.Stdout, "下一步：如需重新安装，请运行连接器安装器。\n")
	} else if _, err := os.Lstat(inst.DataDir); err == nil {
		fmt.Fprintf(c.opts.Stdout, "下一步：数据目录已保留；如需重新安装，请运行连接器安装器；如需删除，请手动删除：%s\n", inst.DataDir)
	} else {
		fmt.Fprint(c.opts.Stdout, "下一步：如需重新安装，请运行连接器安装器。\n")
	}
	return 0
}

func readPromptLine(reader *bufio.Reader) string {
	line, err := reader.ReadString('\n')
	line = strings.TrimRight(line, "\r\n")
	if err != nil && line == "" {
		return ""
	}
	return strings.TrimSpace(line)
}

func isYesAnswer(answer string) bool {
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return true
	}
	return false
}

// dataDirInsideInstall verifies that the real data directory is strictly inside
// the installation directory. Symlinks are resolved; dangling or unresolvable
// data paths are rejected conservatively.
func dataDirInsideInstall(inst *Instance) (bool, string) {
	installReal := canonicalPath(inst.Dir)
	data := inst.DataDir
	if data == "" {
		return false, "empty"
	}
	info, err := os.Lstat(data)
	if err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			resolved, evalErr := filepath.EvalSymlinks(data)
			if evalErr != nil {
				return false, "dangling symlink"
			}
			data = resolved
		} else {
			resolved, evalErr := filepath.EvalSymlinks(data)
			if evalErr != nil {
				return false, "unresolvable"
			}
			data = resolved
		}
	} else {
		// Do not create anything; resolve the nearest existing ancestor so a
		// symlinked parent cannot hide an external data directory.
		parent := filepath.Dir(data)
		if resolvedParent, evalErr := filepath.EvalSymlinks(parent); evalErr == nil {
			data = filepath.Join(resolvedParent, filepath.Base(data))
		}
	}
	rel, relErr := filepath.Rel(installReal, data)
	if relErr != nil {
		return false, "rel"
	}
	rel = filepath.Clean(rel)
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false, "outside"
	}
	return true, ""
}

// safeRemoveInstallPath deletes target only when it is strictly inside
// installDir. Symlinks are unlinked without following them.
func safeRemoveInstallPath(installDir, target string) error {
	installReal := canonicalPath(installDir)
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	absTarget = filepath.Clean(absTarget)
	rel, err := filepath.Rel(installReal, absTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("路径位于安装目录之外，已拒绝删除")
	}
	info, err := os.Lstat(absTarget)
	if err != nil {
		if isNotExist(err) {
			return nil
		}
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return os.Remove(absTarget)
	}
	resolved, err := filepath.EvalSymlinks(absTarget)
	if err != nil {
		return err
	}
	realRel, relErr := filepath.Rel(installReal, resolved)
	if relErr != nil || realRel == "." || realRel == ".." || strings.HasPrefix(realRel, ".."+string(filepath.Separator)) || filepath.IsAbs(realRel) {
		return fmt.Errorf("真实路径位于安装目录之外，已拒绝删除")
	}
	return os.RemoveAll(absTarget)
}

// removeSharedArtifacts handles the global CLI, agent tools, pointer and
// Windows-specific artifacts.
func (c *runContext) removeSharedArtifacts(ctx context.Context, inst *Instance, relation pointerRelation, ptrPath, detail string) {
	switch relation {
	case pointerOther:
		fmt.Fprintf(c.opts.Stderr, "提示：当前实例指针指向其他安装（%s），为避免影响其他实例，保留全局 CLI 与当前指针。\n", ptrPath)
		fmt.Fprintf(c.opts.Stderr, "下一步：确认没有其他实例使用同一 CLI 后，可手动删除本项目全局 CLI（%s）与指针（%s）。\n", displayCLIPath(inst), ptrPath)
		return
	case pointerInvalid:
		fmt.Fprintf(c.opts.Stderr, "提示：当前实例指针文件无效（%s），为避免误删其他实例的全局 CLI，保留全局 CLI 与当前指针。\n", ptrPath)
		if detail != "" {
			fmt.Fprintf(c.opts.Stderr, "  原因：%s\n", detail)
		}
		fmt.Fprintf(c.opts.Stderr, "下一步：修复或移除该指针文件后，再决定是否手动删除本项目全局 CLI（%s）。\n", displayCLIPath(inst))
		return
	case pointerMissing:
		fmt.Fprintf(c.opts.Stderr, "提示：当前实例指针缺失（%s），无法确认是否还有其他实例依赖同一全局 CLI；已保留全局 CLI 与指针。\n", ptrPath)
		fmt.Fprintf(c.opts.Stderr, "下一步：确认没有其他连接器实例后，再手动删除本项目全局 CLI（%s）。\n", displayCLIPath(inst))
		return
	}

	// Pointer points at this installation. Clean agent tools (including legacy
	// leftovers) per unique CLI directory first so they are still removed when
	// the main CLI binary is already missing or owned by someone else.
	seenDirs := map[string]struct{}{}
	for _, candidate := range c.globalCLICandidates(inst) {
		dir := filepath.Dir(candidate)
		if _, dup := seenDirs[dir]; dup {
			continue
		}
		seenDirs[dir] = struct{}{}
		c.removeAgentTools(inst, dir)
	}
	for _, candidate := range c.globalCLICandidates(inst) {
		info, err := os.Lstat(candidate)
		if err != nil {
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			fmt.Fprintf(c.opts.Stdout, "保留非本项目生成的全局 CLI：%s\n", candidate)
			continue
		}
		if !c.isManagedCLI(candidate) {
			fmt.Fprintf(c.opts.Stdout, "保留非本项目生成的全局 CLI：%s\n", candidate)
			continue
		}
		if err := os.Remove(candidate); err != nil {
			fmt.Fprintf(c.opts.Stderr, "提示：无法移除全局 CLI：%s\n", candidate)
			continue
		}
		fmt.Fprintf(c.opts.Stdout, "已移除全局 CLI：%s\n", candidate)
		cliDir := filepath.Dir(candidate)
		// Windows companion helper (.ps1) when it is ours.
		if inst.Kind == KindWindows {
			helper := c.windowsCLIHelper(inst, candidate, cliDir)
			if helper != "" {
				if helperInfo, herr := os.Lstat(helper); herr == nil && helperInfo.Mode().IsRegular() && helperInfo.Mode()&os.ModeSymlink == 0 && c.isManagedCLI(helper) {
					if os.Remove(helper) == nil {
						fmt.Fprintf(c.opts.Stdout, "已移除全局 CLI 配套脚本：%s\n", helper)
					}
				}
			}
		}
		c.removeEmptyCLIDir(inst, cliDir)
	}

	// Windows-specific artifacts (shortcuts, uninstall registry entry, PATH).
	if inst.Kind == KindWindows {
		c.removeWindowsExtras(ctx, inst)
	}

	if ptrPath != "" {
		if info, err := os.Lstat(ptrPath); err == nil && info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			if os.Remove(ptrPath) == nil {
				fmt.Fprintf(c.opts.Stdout, "已移除当前实例指针：%s\n", ptrPath)
			}
		}
		ptrDir := filepath.Dir(ptrPath)
		if !samePath(ptrDir, inst.Dir) {
			_ = os.Remove(ptrDir)
		}
	}
}

// removeAgentTools removes feedstock-connector-agent and cleans legacy
// feedstock-connector-download / feedstock-connector-ingest leftovers from
// cliDir. Legacy entries are never executable aliases; files are removed only
// when they are recognizably this project's tools.
func (c *runContext) removeAgentTools(inst *Instance, cliDir string) {
	agentTools := []struct {
		name   string
		legacy bool
	}{
		{name: "feedstock-connector-agent"},
		{name: "feedstock-connector-download", legacy: true},
		{name: "feedstock-connector-ingest", legacy: true},
	}
	for _, tool := range agentTools {
		for _, suffix := range toolSuffixes() {
			toolPath := filepath.Join(cliDir, tool.name+suffix)
			toolInfo, terr := os.Lstat(toolPath)
			if terr != nil {
				continue
			}
			if toolInfo.Mode()&os.ModeSymlink != 0 || !toolInfo.Mode().IsRegular() {
				fmt.Fprintf(c.opts.Stdout, "保留非本项目生成的 agent 工具：%s\n", toolPath)
				continue
			}
			if c.isManagedAgentTool(toolPath, tool.name) {
				if err := os.Remove(toolPath); err == nil {
					if tool.legacy {
						fmt.Fprintf(c.opts.Stdout, "已清理旧 agent 工具残留：%s\n", toolPath)
					} else {
						fmt.Fprintf(c.opts.Stdout, "已移除 agent 工具：%s\n", toolPath)
					}
				}
			} else {
				fmt.Fprintf(c.opts.Stdout, "保留非本项目生成的 agent 工具：%s\n", toolPath)
			}
		}
	}
	c.removeEmptyCLIDir(inst, cliDir)
}

// removeEmptyCLIDir removes cliDir only when it is empty and lives inside the
// installation directory (never a shared system bin directory).
func (c *runContext) removeEmptyCLIDir(inst *Instance, cliDir string) {
	rel, relErr := filepath.Rel(canonicalPath(inst.Dir), canonicalPath(cliDir))
	if relErr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return
	}
	_ = os.Remove(cliDir)
}

func displayCLIPath(inst *Instance) string {
	if inst.GlobalCLIPath != "" {
		return inst.GlobalCLIPath
	}
	return "默认位置的 feedstock-connector"
}

func toolSuffixes() []string {
	if isWindows() {
		return []string{".exe"}
	}
	return []string{""}
}

// globalCLICandidates returns the CLI paths to consider for removal. The
// recorded GLOBAL_CLI_PATH wins; otherwise the default locations are probed
// (root /usr/local/bin and per-user ~/.local/bin on Linux; WindowsApps and
// <install>/bin on Windows).
func (c *runContext) globalCLICandidates(inst *Instance) []string {
	var candidates []string
	if inst.GlobalCLIPath != "" && filepath.IsAbs(inst.GlobalCLIPath) {
		return []string{inst.GlobalCLIPath}
	}
	if isWindowsKind(inst) {
		local := c.env.Get("LOCALAPPDATA")
		if local != "" {
			candidates = append(candidates, filepath.Join(local, "Microsoft", "WindowsApps", "feedstock-connector.cmd"))
		}
		candidates = append(candidates, filepath.Join(inst.Dir, "bin", "feedstock-connector.cmd"))
		return candidates
	}
	if os.Geteuid() == 0 {
		candidates = append(candidates, "/usr/local/bin/feedstock-connector")
	}
	if home := c.env.Get("HOME"); home != "" {
		candidates = append(candidates, filepath.Join(home, ".local", "bin", "feedstock-connector"))
	}
	return candidates
}

func isWindowsKind(inst *Instance) bool {
	return inst.Kind == KindWindows
}

func (c *runContext) windowsCLIHelper(inst *Instance, cliPath, cliDir string) string {
	if helper := strings.TrimSpace(inst.Env["GLOBAL_CLI_HELPER"]); helper != "" && filepath.IsAbs(helper) && samePath(filepath.Dir(helper), cliDir) {
		return helper
	}
	if strings.HasSuffix(strings.ToLower(cliPath), ".cmd") {
		return filepath.Join(cliDir, "feedstock-connector-cli.ps1")
	}
	return ""
}

// isManagedCLI checks whether path is a connector CLI managed by this project:
// a legacy marker script, or an executable whose `--version` identifies as
// feedstock-connector (the target Go binary has no text marker).
func (c *runContext) isManagedCLI(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	if c.fileHasMarker(path) {
		return true
	}
	version, ok := c.versionOutput(path)
	if !ok {
		return false
	}
	return strings.HasPrefix(version, "feedstock-connector ")
}

func (c *runContext) isManagedAgentTool(path, toolName string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	if !isWindows() && info.Mode().Perm()&0o111 == 0 {
		return false
	}
	if c.fileHasMarker(path) {
		return true
	}
	version, ok := c.versionOutput(path)
	if !ok {
		return false
	}
	return strings.HasPrefix(version, toolName+" ")
}

func (c *runContext) fileHasMarker(path string) bool {
	raw, err := readFileBounded(path, 64*1024)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "# feedstock-connector-managed: v1" || line == "rem feedstock-connector-managed: v1" {
			return true
		}
	}
	return false
}

func (c *runContext) versionOutput(path string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if isWindows() && (strings.HasSuffix(strings.ToLower(path), ".cmd") || strings.HasSuffix(strings.ToLower(path), ".bat")) {
		cmd = exec.CommandContext(ctx, "cmd.exe", "/c", path, "--version")
	} else {
		cmd = exec.CommandContext(ctx, path, "--version")
	}
	cmd.Env = c.childEnv()
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	text := strings.TrimSpace(string(out))
	if text == "" {
		return "", false
	}
	line := text
	if idx := strings.IndexAny(line, "\r\n"); idx >= 0 {
		line = line[:idx]
	}
	return strings.TrimSpace(line), true
}

// readFileBounded reads up to limit bytes from path.
func readFileBounded(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("file too large")
	}
	return data, nil
}

func statFile(path string) (os.FileInfo, error) {
	return os.Stat(path)
}
