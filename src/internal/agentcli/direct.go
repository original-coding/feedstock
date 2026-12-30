package agentcli

import (
	"errors"
	"os"
)

// directPATOptions carries the direct-run (--config) PAT flags. Installed instance mode
// never consults these flags or the FEEDSTOCK_PAT* environment variables.
type directPATOptions struct {
	pat        string
	patSet     bool
	patFile    string
	patFileSet bool
}

// validateModeFlags enforces the boundary between installed instance mode and the
// uninstalled direct-run mode:
//   - --config and --home are mutually exclusive;
//   - credential overrides (--pat/--pat-file) are only valid together with --config.
func validateModeFlags(command string, configSet, homeSet, patSet, patFileSet bool) *Failure {
	helpHint := "运行 feedstock-connector-" + command + " --help 查看用法。"
	if configSet && homeSet {
		return usageFailure("--config 与 --home 不能同时使用", helpHint)
	}
	if !configSet && (patSet || patFileSet) {
		return usageFailure("--pat/--pat-file 仅用于 --config 直跑模式", "实例模式请使用实例数据目录中的 secrets/pat.txt；"+helpHint)
	}
	return nil
}

// resolveDirectPAT resolves the PAT for direct-run mode with the documented precedence:
// --pat > --pat-file > FEEDSTOCK_PAT > FEEDSTOCK_PAT_FILE. It never reads
// <config dir>/secrets/pat.txt; an explicit but invalid source fails instead of falling back.
func resolveDirectPAT(opts directPATOptions, command string) (string, *Failure) {
	helpHint := "运行 feedstock-connector-" + command + " --help 查看用法。"
	if opts.patSet {
		pat, err := normalizePATToken(opts.pat)
		if err != nil {
			return "", invalidPATFailure("--pat", err, helpHint)
		}
		return pat, nil
	}
	if opts.patFileSet {
		pat, err := readConnectorPAT(opts.patFile)
		if err != nil {
			return "", usageFailure("无法从 --pat-file 读取 PAT："+err.Error(), "请检查 --pat-file 路径与文件权限后重试；"+helpHint)
		}
		return pat, nil
	}
	if raw, ok := os.LookupEnv("FEEDSTOCK_PAT"); ok && raw != "" {
		pat, err := normalizePATToken(raw)
		if err != nil {
			return "", invalidPATFailure("FEEDSTOCK_PAT", err, helpHint)
		}
		return pat, nil
	}
	if raw, ok := os.LookupEnv("FEEDSTOCK_PAT_FILE"); ok && raw != "" {
		pat, err := readConnectorPAT(raw)
		if err != nil {
			return "", usageFailure("无法从 FEEDSTOCK_PAT_FILE 读取 PAT："+err.Error(), "请检查 FEEDSTOCK_PAT_FILE 路径与文件权限后重试；"+helpHint)
		}
		return pat, nil
	}
	return "", usageFailure("直跑模式缺少 PAT：请使用 --pat、--pat-file、环境变量 FEEDSTOCK_PAT 或 FEEDSTOCK_PAT_FILE", helpHint)
}

func invalidPATFailure(source string, err error, helpHint string) *Failure {
	var message string
	switch {
	case errors.Is(err, errPATEmpty):
		message = source + " 提供的 PAT 为空"
	case errors.Is(err, errPATTooLong):
		message = source + " 提供的 PAT 过长（最多 4096 字节）"
	default:
		message = source + " 提供的 PAT 内容无效（不能包含空白或控制字符）"
	}
	return usageFailure(message, "请检查 PAT 来源后重试，不要打印或分享 PAT；"+helpHint)
}
