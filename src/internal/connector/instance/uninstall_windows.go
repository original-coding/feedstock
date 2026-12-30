//go:build windows

package instance

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
)

// removeWindowsExtras best-effort removes Windows-specific artifacts owned by
// this installation: the uninstall registry entry (only when InstallLocation
// matches this install), the PATH entry added by this installer (only when
// PATH_ENTRY_ADDED=1 and CLI_DIR matches the recorded CLI path), and Start Menu
// shortcuts targeting this install. Failures only print warnings.
func (c *runContext) removeWindowsExtras(ctx context.Context, inst *Instance) {
	// Uninstall registry entry.
	regPath := `HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\feedstock-connector`
	script := `$k = Get-ItemProperty -Path '` + regPath + `' -ErrorAction SilentlyContinue; if ($null -ne $k -and $k.InstallLocation -and ($k.InstallLocation.TrimEnd('\') -ieq '` + strings.TrimRight(inst.Dir, `\`) + `')) { Remove-Item -Path '` + regPath + `' -Recurse -Force -ErrorAction SilentlyContinue; 'removed' } else { 'kept' }`
	if out, ok := runPowerShell(script, 15_000_000_000); ok {
		if out == "removed" {
			fmt.Fprint(c.opts.Stdout, "已移除卸载注册项。\n")
		}
	}

	// PATH entry: only when this installer added it.
	if strings.TrimSpace(inst.Env["PATH_ENTRY_ADDED"]) == "1" {
		cliDir := strings.TrimSpace(inst.Env["CLI_DIR"])
		cliPath := strings.TrimSpace(inst.Env["GLOBAL_CLI_PATH"])
		if cliDir != "" && cliPath != "" && samePath(filepath.Dir(cliPath), cliDir) {
			ps := `$dir = [System.Environment]::ExpandEnvironmentVariables('` + strings.ReplaceAll(cliDir, "'", "''") + `').TrimEnd('\'); ` +
				`$key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment', $true); if ($null -eq $key) { exit 0 }; ` +
				`$kind = $key.GetValueKind('Path'); $raw = [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames); ` +
				`$parts = $raw -split ';'; $kept = @(); $removed = $false; foreach ($p in $parts) { $expanded = [System.Environment]::ExpandEnvironmentVariables($p).TrimEnd('\'); if ($p -ne '' -and ($expanded -ieq $dir)) { $removed = $true; continue }; $kept += $p }; ` +
				`if ($removed) { $key.SetValue('Path', ($kept -join ';'), $kind); 'removed' } else { 'kept' }; $key.Close()`
			if out, ok := runPowerShell(ps, 15_000_000_000); ok && out == "removed" {
				fmt.Fprint(c.opts.Stdout, "已移除本安装追加的 PATH 项。\n")
			}
		}
	}

	// Start Menu / Startup shortcuts targeting this install.
	ps := `$ws = New-Object -ComObject WScript.Shell; ` +
		`$roots = @([Environment]::GetFolderPath('Programs'), [Environment]::GetFolderPath('Startup')); ` +
		`$install = '` + strings.ReplaceAll(inst.Dir, "'", "''") + `'.TrimEnd('\'); ` +
		`foreach ($root in $roots) { if (-not (Test-Path -LiteralPath $root)) { continue }; ` +
		`Get-ChildItem -LiteralPath $root -Filter '*.lnk' -Recurse -ErrorAction SilentlyContinue | ForEach-Object { ` +
		`try { $sc = $ws.CreateShortcut($_.FullName); $target = [string]$sc.TargetPath; $args = [string]$sc.Arguments; ` +
		`if (($target + ' ' + $args) -like ('*' + $install + '*')) { Remove-Item -LiteralPath $_.FullName -Force -ErrorAction SilentlyContinue; 'removed' } } catch {} } }`
	if out, ok := runPowerShell(ps, 20_000_000_000); ok && strings.Contains(out, "removed") {
		fmt.Fprint(c.opts.Stdout, "已移除本安装的开始菜单/启动快捷方式。\n")
	}
	_ = ctx
}
