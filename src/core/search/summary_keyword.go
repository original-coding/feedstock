package search

import (
	"math"
	"sort"
	"strings"
)

// 摘要关键词通道：CJK 二元 n-gram 覆盖 + BM25 等价打分。
//
// 语义：
//   - 查询 token 必须全部被文本覆盖（沿用“全包含”直觉）：拉丁/数字词与 1–3 字 CJK token 要求精确子串；
//     4 字及以上 CJK token 在精确子串不成立时，允许二元 n-gram 覆盖（覆盖率 ≥ summaryFuzzyMinCoverage，
//     至少命中 summaryFuzzyMinMatchedBigrams 个不同二元组，且命中片段覆盖查询前半/后半、锚定首或尾二元组）。
//     该锚定与首尾覆盖约束用于抑制“只共享常见后缀/中间片段”的误召回（如“客服常见问题”只共享“常见问题”）。
//   - 全部 token 精确覆盖为精确档（tier 1，沿用既有摘要关键词档位）；出现 n-gram 覆盖为模糊档（tier 0），
//     在通道内排在精确档之后，不参与最终 exactTier 并列，但命中仍计入 keyword 词法信号。
//   - 打分使用 BM25 词频饱和项与语料内 IDF；长度归一化参数 b=0（不做长度惩罚）：相同词频的精确命中保持
//     既有 updated_at 并列顺序，避免改变 RRF 精确档位兼容性；重复词频与更稀有词获得更高分。
//     各项按排序后的 term 顺序累加，保证同一输入稳定复现。
//   - 超长 CJK token（> summaryFuzzyMaxRunes）只允许精确匹配，限制模糊匹配的最坏开销。
const (
	summaryFuzzyMinRunes          = 4
	summaryFuzzyMaxRunes          = 128
	summaryFuzzyMinMatchedBigrams = 2
	summaryFuzzyMinCoverage       = 0.40
	bm25K1                        = 1.2
)

// summaryDoc 是一个待匹配文本（项目侧：名称 + 各标签 + 摘要；文件侧：文件摘要）的归一化视图。
// 字段之间用分隔符连接，避免跨字段拼出子串/二元组。
type summaryDoc struct {
	norm    string // 字段 NFKC/小写/空白折叠后用换行连接（拉丁词匹配）
	compact string // 字段去空白/标点后用 NUL 连接（CJK 匹配，防止跨字段拼接）
}

func newSummaryDoc(fields ...string) summaryDoc {
	normFields := make([]string, 0, len(fields))
	compactFields := make([]string, 0, len(fields))
	for _, f := range fields {
		n := normalizeText(f)
		if n == "" {
			continue
		}
		c := compactText(n)
		if c == "" {
			continue
		}
		normFields = append(normFields, n)
		compactFields = append(compactFields, c)
	}
	return summaryDoc{
		norm:    strings.Join(normFields, "\n"),
		compact: strings.Join(compactFields, "\x00"),
	}
}

type tokenMatch struct {
	matched bool
	fuzzy   bool
}

// matchSummaryToken 判断单个查询 token 是否被文档覆盖。
func matchSummaryToken(tok string, doc summaryDoc) tokenMatch {
	if tok == "" {
		return tokenMatch{}
	}
	if isCJKToken(tok) {
		if strings.Contains(doc.compact, tok) {
			return tokenMatch{matched: true}
		}
		n := runeCount(tok)
		if n < summaryFuzzyMinRunes || n > summaryFuzzyMaxRunes {
			return tokenMatch{}
		}
		runes := []rune(tok)
		grams := make([]string, n-1)
		for i := 0; i+1 < n; i++ {
			grams[i] = string(runes[i : i+2])
		}
		present := make([]bool, len(grams))
		distinct := make(map[string]struct{}, len(grams))
		matchedDistinct := 0
		for i, g := range grams {
			hit := strings.Contains(doc.compact, g)
			present[i] = hit
			if _, seen := distinct[g]; seen {
				continue
			}
			distinct[g] = struct{}{}
			if hit {
				matchedDistinct++
			}
		}
		if matchedDistinct < summaryFuzzyMinMatchedBigrams {
			return tokenMatch{}
		}
		if float64(matchedDistinct)/float64(len(distinct)) < summaryFuzzyMinCoverage {
			return tokenMatch{}
		}
		// 命中需跨越查询前半/后半，并锚定首或尾二元组。
		half := len(grams) / 2
		left, right := false, false
		for i, p := range present {
			if !p {
				continue
			}
			if i < half {
				left = true
			} else {
				right = true
			}
		}
		if !left || !right {
			return tokenMatch{}
		}
		if !present[0] && !present[len(present)-1] {
			return tokenMatch{}
		}
		return tokenMatch{matched: true, fuzzy: true}
	}
	if strings.Contains(doc.norm, tok) {
		return tokenMatch{matched: true}
	}
	return tokenMatch{}
}

// summaryQueryTerms 生成 BM25 查询词项：CJK token 取去重二元组（单字取单字），其他 token 取完整词。
func summaryQueryTerms(q queryInfo) []string {
	set := make(map[string]struct{})
	for _, tok := range q.tokens {
		if isCJKToken(tok) {
			runes := []rune(tok)
			if len(runes) == 1 {
				set[tok] = struct{}{}
				continue
			}
			for i := 0; i+1 < len(runes); i++ {
				set[string(runes[i:i+2])] = struct{}{}
			}
			continue
		}
		set[tok] = struct{}{}
	}
	out := make([]string, 0, len(set))
	for term := range set {
		out = append(out, term)
	}
	sort.Strings(out)
	return out
}

func summaryTermFreq(doc summaryDoc, term string) int {
	if term == "" {
		return 0
	}
	if isCJKToken(term) {
		return strings.Count(doc.compact, term)
	}
	return strings.Count(doc.norm, term)
}

type summaryScorer struct {
	q     queryInfo
	terms []string
	df    map[string]int
	n     int
	k1    float64
}

// newSummaryScorer 在给定通道语料（全部可见项目或全部可见文件）上预计算查询词项的文档频率。
func newSummaryScorer(q queryInfo, docs []summaryDoc) *summaryScorer {
	s := &summaryScorer{q: q, terms: summaryQueryTerms(q), df: make(map[string]int, len(q.tokens)), n: len(docs), k1: bm25K1}
	for _, term := range s.terms {
		df := 0
		for i := range docs {
			if summaryTermFreq(docs[i], term) > 0 {
				df++
			}
		}
		s.df[term] = df
	}
	return s
}

// match 返回摘要关键词命中档位（1 精确、0 模糊）、BM25 分与是否命中。
func (s *summaryScorer) match(doc summaryDoc) (tier int, score float64, ok bool) {
	if len(s.q.tokens) == 0 {
		return 0, 0, false
	}
	fuzzy := false
	for _, tok := range s.q.tokens {
		tm := matchSummaryToken(tok, doc)
		if !tm.matched {
			return 0, 0, false
		}
		fuzzy = fuzzy || tm.fuzzy
	}
	tier = 1
	if fuzzy {
		tier = 0
	}
	for _, term := range s.terms {
		tf := summaryTermFreq(doc, term)
		if tf == 0 {
			continue
		}
		df := s.df[term]
		if df == 0 {
			continue
		}
		idf := math.Log(1 + (float64(s.n-df)+0.5)/(float64(df)+0.5))
		// BM25 词频饱和项；b=0，不做文档长度归一化（见文件头说明）。
		score += idf * (float64(tf) * (s.k1 + 1)) / (float64(tf) + s.k1)
	}
	return tier, score, true
}
