package search

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// 词法归一化与匹配规则。
//
// 统一约定：
//   - 所有查询与文本先做 NFKC 全半角归一化 → 小写 → 空白折叠（连续空白归一为单个 ASCII 空格并去首尾）；
//   - token 切分把 CJK 连续片段与拉丁/数字/下划线词分开，空白与标点（含连字符等）作为分隔；
//   - compact 文本去掉空白与标点（保留 CJK、字母、数字、下划线），用于忽略空格/标点/全半角差异的匹配；
//   - 名称/标签/路径的多 token 匹配要求查询 token 全覆盖；名称与路径不反向包含，标签仅对短单关键词
//     保留“查询包含标签”的反向包含（≤8 rune，且无空白/标点分隔）。
const (
	// tagReverseMaxRunes 是允许“短关键词查询包含标签”的最大 rune 数。
	tagReverseMaxRunes = 8
)

// queryInfo 是一次查询的归一化视图。
type queryInfo struct {
	norm    string   // NFKC + 小写 + 空白折叠后的查询
	compact string   // 去掉空白/标点后的查询
	tokens  []string // 统一 token 切分结果
	short   bool     // 无分隔符且总长度不超过 tagReverseMaxRunes 的短关键词
}

func newQueryInfo(q string) queryInfo {
	n := normalizeText(q)
	toks := tokenizeText(n)
	compact := compactText(n)
	short := !hasSeparator(n) && runeCount(compact) <= tagReverseMaxRunes
	return queryInfo{norm: n, compact: compact, tokens: toks, short: short}
}

// normalizeText 做 NFKC、小写与空白折叠；标点保持不变。
func normalizeText(s string) string {
	if s == "" {
		return ""
	}
	s = norm.NFKC.String(s)
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := true
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		b.WriteRune(unicode.ToLower(r))
		lastSpace = false
	}
	return strings.TrimSuffix(b.String(), " ")
}

func isCJKRune(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul)
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

func isLexicalRune(r rune) bool {
	return isCJKRune(r) || isWordRune(r)
}

// tokenizeText 把已归一化文本切成 CJK 连续片段与拉丁/数字/下划线词。
func tokenizeText(normalized string) []string {
	var (
		out    []string
		cur    []rune
		curCJK bool
		hasCur bool
		flush  = func() {
			if !hasCur {
				return
			}
			tok := strings.Trim(string(cur), "_")
			if tok != "" {
				out = append(out, tok)
			}
			cur = cur[:0]
			hasCur = false
		}
	)
	for _, r := range normalized {
		if !isLexicalRune(r) {
			flush()
			continue
		}
		rCJK := isCJKRune(r)
		if hasCur && rCJK != curCJK {
			flush()
		}
		cur = append(cur, r)
		curCJK = rCJK
		hasCur = true
	}
	flush()
	if out == nil {
		return []string{}
	}
	return out
}

// compactText 去掉空白与标点，仅保留 CJK、字母、数字与下划线。
func compactText(s string) string {
	if s == "" {
		return ""
	}
	n := normalizeText(s)
	var b strings.Builder
	b.Grow(len(n))
	for _, r := range n {
		if isLexicalRune(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// hasSeparator 判断归一化查询中是否存在空白或标点等分隔符。
func hasSeparator(normalized string) bool {
	for _, r := range normalized {
		if !isLexicalRune(r) {
			return true
		}
	}
	return false
}

func runeCount(s string) int {
	if s == "" {
		return 0
	}
	return len([]rune(s))
}

func isCJKToken(tok string) bool {
	if tok == "" {
		return false
	}
	for _, r := range tok {
		if !isCJKRune(r) {
			return false
		}
	}
	return true
}

// tokenContained 判断单个查询 token 是否出现在文本中：CJK token 用 compact 文本（忽略标点/空白），
// 拉丁/数字 token 用归一化文本（不跨标点/空白拼接）。
func tokenContained(tok, normText, compactText string) bool {
	if tok == "" {
		return false
	}
	if isCJKToken(tok) {
		return strings.Contains(compactText, tok)
	}
	return strings.Contains(normText, tok)
}

// nameMatchTier：归一化后与名称全等（2）> 查询所有 token 均出现在名称中（1）；不做反向包含。
func nameMatchTier(q queryInfo, name string) int {
	if q.norm == "" {
		return 0
	}
	n := normalizeText(name)
	if n == "" {
		return 0
	}
	nc := compactText(n)
	if q.norm == n || (q.compact != "" && q.compact == nc) {
		return 2
	}
	if len(q.tokens) == 0 {
		return 0
	}
	for _, tok := range q.tokens {
		if !tokenContained(tok, n, nc) {
			return 0
		}
	}
	return 1
}

// tagMatchTier：标签全等（2）> 查询是标签子串或多 token 跨标签全覆盖/短关键词包含标签（1）。
// 短关键词反向包含仅用于“无分隔符且 ≤8 rune”的查询，避免长查询/多词查询因包含短标签而误召回。
func tagMatchTier(q queryInfo, tags []string) int {
	if q.norm == "" || len(tags) == 0 {
		return 0
	}
	type normTag struct{ norm, compact string }
	ntags := make([]normTag, 0, len(tags))
	for _, raw := range tags {
		n := normalizeText(raw)
		if n == "" {
			continue
		}
		ntags = append(ntags, normTag{norm: n, compact: compactText(n)})
	}
	if len(ntags) == 0 {
		return 0
	}
	// 纯标点查询只允许精确匹配，避免任意标点片段作为子串误命中。
	if len(q.tokens) == 0 {
		for _, t := range ntags {
			if q.norm == t.norm || (q.compact != "" && q.compact == t.compact) {
				return 2
			}
		}
		return 0
	}

	best := 0
	for _, t := range ntags {
		if q.norm == t.norm || (q.compact != "" && q.compact == t.compact) {
			return 2
		}
		if strings.Contains(t.norm, q.norm) || (q.compact != "" && strings.Contains(t.compact, q.compact)) {
			best = 1
			continue
		}
		if q.short && runeCount(t.norm) >= 2 {
			if strings.Contains(q.norm, t.norm) || (t.compact != "" && strings.Contains(q.compact, t.compact)) {
				best = 1
			}
		}
	}

	// 多 token 全覆盖：每个查询 token 至少被一个标签包含（可跨标签）。
	if best == 0 && len(q.tokens) > 0 {
		all := true
		for _, tok := range q.tokens {
			found := false
			for _, t := range ntags {
				if tokenContained(tok, t.norm, t.compact) {
					found = true
					break
				}
			}
			if !found {
				all = false
				break
			}
		}
		if all {
			best = 1
		}
	}
	return best
}

// pathMatchTier：整路径/文件名/去扩展名文件名/目录分段全等（2）>
// 查询子串（忽略空格、标点、全半角与大小写）或多 token 全包含（1）。
// 不做“路径包含于长查询”的反向匹配。
func pathMatchTier(q queryInfo, path string) int {
	if q.norm == "" || path == "" {
		return 0
	}
	p := normalizeText(path)
	if p == "" {
		return 0
	}
	pc := compactText(p)

	segs := splitPathSegments(p)
	base := p
	if len(segs) > 0 {
		base = segs[len(segs)-1]
	}
	stem := base
	if dot := strings.LastIndex(base, "."); dot > 0 {
		stem = base[:dot]
	}

	variants := make([]string, 0, 3+len(segs))
	variants = append(variants, p, base, stem)
	variants = append(variants, segs...)
	variantsCompact := make([]string, 0, len(variants))
	for _, v := range variants {
		variantsCompact = append(variantsCompact, compactText(v))
	}

	for i, v := range variants {
		if q.norm == v || (q.compact != "" && q.compact == variantsCompact[i]) {
			return 2
		}
	}
	// 纯标点查询只允许精确匹配，避免任意标点片段作为子串误命中。
	if len(q.tokens) == 0 {
		return 0
	}
	for _, v := range variants {
		if strings.Contains(v, q.norm) {
			return 1
		}
	}
	if q.compact != "" {
		if strings.Contains(pc, q.compact) {
			return 1
		}
		for _, vc := range variantsCompact {
			if strings.Contains(vc, q.compact) {
				return 1
			}
		}
	}
	if len(q.tokens) > 0 {
		all := true
		for _, tok := range q.tokens {
			if !tokenContained(tok, p, pc) {
				all = false
				break
			}
		}
		if all {
			return 1
		}
	}
	return 0
}

func splitPathSegments(p string) []string {
	parts := strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' })
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}
