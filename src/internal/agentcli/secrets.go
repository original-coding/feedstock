package agentcli

import "regexp"

// secretPattern defines a business-credential shape scanned in ingest requests.
// The patterns are ported from the retired Python preflight checker; labels are
// deliberately phrased as governance categories ("数据源令牌形态") rather than
// naming the current instance's own credential mechanisms.
type secretPattern struct {
	label   string
	pattern *regexp.Regexp
}

// secretPatterns are scanned against the raw request text before JSON parsing
// and are also used as a last-resort redaction pass on agent-facing errors.
var secretPatterns = []secretPattern{
	{label: "数据源令牌形态", pattern: regexp.MustCompile(`fspat_[A-Za-z0-9_-]{12,}`)},
	{label: "连接器凭据形态", pattern: regexp.MustCompile(`fsc_[A-Za-z0-9_-]{12,}`)},
	{label: "私钥 PEM", pattern: regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----`)},
	{label: "云访问密钥形态", pattern: regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)},
	{label: "GitHub token 形态", pattern: regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}\b`)},
}

// scanSecrets appends one governance error per matched business-credential
// pattern. It never reports the matched content.
func scanSecrets(raw string, errors *[]string) {
	for _, item := range secretPatterns {
		if item.pattern.MatchString(raw) {
			*errors = append(*errors, "请求文本疑似包含"+item.label+"；请移除凭据/私钥后再提交（为安全起见不显示匹配内容）")
		}
	}
}
