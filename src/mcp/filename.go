package mcp

import (
	"errors"
	"strings"
	"unicode/utf8"
)

const (
	downloadTempPrefix = ".feedstock-tmp-"
	maxFilenameBytes   = 200
)

var errDownloadPathInvalid = errors.New("download path invalid")

const asciiSpace = " \t\n\r\v\f"

func trimASCIISpace(s string) string { return strings.Trim(s, asciiSpace) }

// parseContentDisposition 解析 Content-Disposition 的 filename*（RFC 5987，仅 UTF-8）
// 与 filename 参数。返回值：
//   - star：仅当 filename* 存在且按 UTF-8 成功解码时非 nil；
//   - plain：filename 参数原文（已去引号/反转义）；
//   - ok：header 结构可解析；false 时调用方按"无可用文件名"回退到路径来源。
func parseContentDisposition(header string) (star *string, plain *string, ok bool) {
	h := strings.TrimSpace(header)
	if h == "" {
		return nil, nil, true
	}
	idx := strings.IndexByte(h, ';')
	if idx < 0 {
		return nil, nil, true
	}
	rest := h[idx+1:]
	var starRaw, plainRaw *string
	i := 0
	for i < len(rest) {
		for i < len(rest) && (rest[i] == ' ' || rest[i] == '\t' || rest[i] == ';') {
			i++
		}
		if i >= len(rest) {
			break
		}
		start := i
		for i < len(rest) && rest[i] != '=' && rest[i] != ';' {
			i++
		}
		name := strings.ToLower(strings.TrimSpace(rest[start:i]))
		if i >= len(rest) || rest[i] == ';' {
			// 无等号的参数：跳过。
			continue
		}
		i++ // '='
		for i < len(rest) && (rest[i] == ' ' || rest[i] == '\t') {
			i++
		}
		var value string
		if i < len(rest) && rest[i] == '"' {
			i++
			var sb strings.Builder
			closed := false
			for i < len(rest) {
				c := rest[i]
				if c == '\\' {
					if i+1 >= len(rest) {
						return nil, nil, false
					}
					sb.WriteByte(rest[i+1])
					i += 2
					continue
				}
				if c == '"' {
					i++
					closed = true
					break
				}
				sb.WriteByte(c)
				i++
			}
			if !closed {
				return nil, nil, false
			}
			value = sb.String()
			for i < len(rest) && rest[i] != ';' {
				i++
			}
		} else {
			startV := i
			for i < len(rest) && rest[i] != ';' {
				i++
			}
			value = strings.TrimRight(rest[startV:i], " \t")
		}
		switch name {
		case "filename*":
			if starRaw == nil {
				v := value
				starRaw = &v
			}
		case "filename":
			if plainRaw == nil {
				v := value
				plainRaw = &v
			}
		}
	}
	if starRaw != nil {
		if decoded, valid := decodeRFC5987UTF8(*starRaw); valid {
			star = &decoded
		}
	}
	return star, plainRaw, true
}

// decodeRFC5987UTF8 解码 ext-value：charset "'" [language] "'" value-chars。
// 只接受 UTF-8 字符集（大小写不敏感）；百分号解码或 UTF-8 校验失败返回 false。
func decodeRFC5987UTF8(raw string) (string, bool) {
	i1 := strings.IndexByte(raw, '\'')
	if i1 < 0 {
		return "", false
	}
	rest := raw[i1+1:]
	i2 := strings.IndexByte(rest, '\'')
	if i2 < 0 {
		return "", false
	}
	charset := raw[:i1]
	encoded := rest[i2+1:]
	if !strings.EqualFold(charset, "UTF-8") {
		return "", false
	}
	out := make([]byte, 0, len(encoded))
	for i := 0; i < len(encoded); i++ {
		c := encoded[i]
		if c == '%' {
			if i+2 >= len(encoded) {
				return "", false
			}
			hi, ok1 := hexValue(encoded[i+1])
			lo, ok2 := hexValue(encoded[i+2])
			if !ok1 || !ok2 {
				return "", false
			}
			out = append(out, hi<<4|lo)
			i += 2
			continue
		}
		out = append(out, c)
	}
	if !utf8.Valid(out) {
		return "", false
	}
	return string(out), true
}

func hexValue(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	default:
		return 0, false
	}
}

// safeDispositionCandidate 应用 Content-Disposition 文件名安全规则；违规返回 false
// （直接失败 mcp.download_path_invalid，不回退）。
func safeDispositionCandidate(raw string) (string, bool) {
	trimmed := trimASCIISpace(raw)
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return "", false
	}
	if !utf8.ValidString(trimmed) {
		return "", false
	}
	if strings.HasPrefix(trimmed, downloadTempPrefix) {
		return "", false
	}
	for _, r := range trimmed {
		if r == '/' || r < 0x20 || r == 0x7f {
			return "", false
		}
	}
	candidate := trimmed
	if strings.Contains(candidate, `\`) {
		segments := strings.Split(candidate, `\`)
		for _, seg := range segments {
			if seg == "" || seg == "." || seg == ".." {
				return "", false
			}
		}
		candidate = segments[len(segments)-1]
	}
	if candidate == "" || candidate == "." || candidate == ".." || strings.HasPrefix(candidate, downloadTempPrefix) {
		return "", false
	}
	for _, r := range candidate {
		if r == '/' || r < 0x20 || r == 0x7f {
			return "", false
		}
	}
	return candidate, true
}

// normalizeCDName 对通过安全规则的文件名做归一化：去尾随空格/点、按 UTF-8 边界截断
// 到 200 字节；为空或 Windows 保留设备名时返回 false（调用方回退到下一来源）。
func normalizeCDName(candidate string) (string, bool) {
	name := strings.TrimRight(candidate, " .")
	name = truncateUTF8Bytes(name, maxFilenameBytes)
	name = strings.TrimRight(name, " .")
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, downloadTempPrefix) || isWindowsReservedName(name) {
		return "", false
	}
	return name, true
}

var windowsReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

func isWindowsReservedName(name string) bool {
	base := name
	if i := strings.IndexByte(base, '.'); i >= 0 {
		base = base[:i]
	}
	return windowsReservedNames[strings.ToUpper(base)]
}

func truncateUTF8Bytes(s string, max int) string {
	if len(s) <= max {
		return s
	}
	out := make([]byte, 0, max)
	for _, r := range s {
		l := utf8.RuneLen(r)
		if l < 0 {
			l = len(string(r))
		}
		if len(out)+l > max {
			break
		}
		out = append(out, string(r)...)
	}
	return string(out)
}

// pathDerivedName 从中心 path 提取安全文件名；不满足时返回 false，由调用方回退 file-<id>。
func pathDerivedName(centerPath string) (string, bool) {
	if centerPath == "" {
		return "", false
	}
	last := -1
	for i := 0; i < len(centerPath); i++ {
		if centerPath[i] == '/' || centerPath[i] == '\\' {
			last = i
		}
	}
	base := centerPath[last+1:]
	var sb strings.Builder
	for _, r := range base {
		if r < 0x20 || r == 0x7f {
			continue
		}
		sb.WriteRune(r)
	}
	name := strings.TrimRight(sb.String(), " .")
	name = truncateUTF8Bytes(name, maxFilenameBytes)
	name = strings.TrimRight(name, " .")
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, downloadTempPrefix) || isWindowsReservedName(name) {
		return "", false
	}
	if strings.ContainsAny(name, "/\\") {
		return "", false
	}
	return name, true
}

// resolveDownloadFilename 按契约优先级解析最终保存文件名：
// filename* → filename → 中心 path 末段 → file-<file_id>。
// Content-Disposition 文件名违反安全规则时返回 errDownloadPathInvalid（不创建临时文件）。
func resolveDownloadFilename(header, centerPath, fileID string) (string, error) {
	star, plain, ok := parseContentDisposition(header)
	if !ok {
		star, plain = nil, nil
	}
	if star != nil {
		candidate, safe := safeDispositionCandidate(*star)
		if !safe {
			return "", errDownloadPathInvalid
		}
		if name, usable := normalizeCDName(candidate); usable {
			return name, nil
		}
	}
	if plain != nil {
		candidate, safe := safeDispositionCandidate(*plain)
		if !safe {
			return "", errDownloadPathInvalid
		}
		if name, usable := normalizeCDName(candidate); usable {
			return name, nil
		}
	}
	if name, usable := pathDerivedName(centerPath); usable {
		return name, nil
	}
	return "file-" + strings.ToLower(fileID), nil
}
