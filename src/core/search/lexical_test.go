package search

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// 本文件覆盖检索词法归一化、统一 token 切分、名称/标签/路径多 token 匹配与摘要关键词
// （CJK 二元 n-gram 覆盖 + BM25 等价打分）的确定性行为。集成行为见 tests/center/search*_test.go。

func TestQueryNormalizationAndTokenization(t *testing.T) {
	cases := []struct {
		name   string
		query  string
		norm   string
		tokens []string
	}{
		{
			name:   "全角转半角并小写",
			query:  "ＦＡＱ　招聘",
			norm:   "faq 招聘",
			tokens: []string{"faq", "招聘"},
		},
		{
			name:   "标点空白连字符作为分隔",
			query:  "招聘、面试，编码-规范_bge",
			norm:   "招聘、面试,编码-规范_bge",
			tokens: []string{"招聘", "面试", "编码", "规范", "bge"},
		},
		{
			name:   "中文连续片段与拉丁数字词统一规范",
			query:  "2024年Q4收入周报",
			norm:   "2024年q4收入周报",
			tokens: []string{"2024", "年", "q4", "收入周报"},
		},
		{
			name:   "中文标签内空格归一化",
			query:  "  数据   治理\t规范  ",
			norm:   "数据 治理 规范",
			tokens: []string{"数据", "治理", "规范"},
		},
		{
			name:   "纯标点无 token",
			query:  "、、、？！",
			norm:   "、、、?!",
			tokens: []string{},
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			got := newQueryInfo(tc.query)
			if got.norm != tc.norm {
				t.Errorf("norm=%q want %q", got.norm, tc.norm)
			}
			if !reflect.DeepEqual(got.tokens, tc.tokens) {
				t.Errorf("tokens=%v want %v", got.tokens, tc.tokens)
			}
		})
	}
}

func TestNameMatchMultiTokenAndReverseBoundary(t *testing.T) {
	name := "招聘面试题库"
	cases := []struct {
		query string
		want  int
	}{
		{"招聘面试题库", 2},
		{"招聘 面试 题库", 2}, // 空格不影响精确身份
		{"招聘、面试", 1},    // 多 token 全包含
		{"招聘 面试", 1},
		{"面试", 1},
		{"招聘面试", 1},
		{"招聘 财务", 0}, // 非全部 token 包含
		// 长查询包含短名称：不做反向包含，避免误召回。
		{"招聘面试题库使用说明", 0},
		{"招聘面试题库 使用说明", 0},
	}
	for _, tc := range cases {
		t.Run(tc.query, func(t *testing.T) {
			if got := nameMatchTier(newQueryInfo(tc.query), name); got != tc.want {
				t.Errorf("nameMatchTier(%q)=%d want %d", tc.query, got, tc.want)
			}
		})
	}

	// 全半角/大小写归一化。
	if got := nameMatchTier(newQueryInfo("ＦＡＱ　客服"), "FAQ客服"); got != 2 {
		t.Errorf("fullwidth exact name tier=%d want 2", got)
	}
	if got := nameMatchTier(newQueryInfo("ｆａｑ"), "FAQ客服"); got != 1 {
		t.Errorf("fullwidth partial name tier=%d want 1", got)
	}
}

func TestTagMatchMultiTokenAndReverseBoundary(t *testing.T) {
	tags := []string{"招聘", "面试", "人才"}
	cases := []struct {
		name  string
		query string
		tags  []string
		want  int
	}{
		{"标签全等", "招聘", tags, 2},
		{"多 token 跨标签覆盖", "招聘 面试", tags, 1},
		{"标点分隔多 token 覆盖", "招聘、面试", tags, 1},
		{"短关键词包含标签", "招聘数据", tags, 1},
		{"标点分隔多 token 有未覆盖项不命中", "招聘、数据", tags, 0},
		{"长查询不反向包含标签", "招聘数据分析与可视化报告", tags, 0},
		{"多 token 有未覆盖项不命中", "招聘 数据", tags, 0},
		{"全角标签全等", "ＦＡＱ", []string{"FAQ", "客服"}, 2},
		{"短混合关键词包含标签", "faq文档", []string{"FAQ", "客服"}, 1},
		{"带空格混合查询不反向包含", "faq 文档", []string{"FAQ", "客服"}, 0},
		{"单字符标签不反向包含", "abc", []string{"a"}, 0},
		{"查询是标签子串", "客户", []string{"客户案例"}, 1},
		{"多 token 命中同一标签", "客户 案例", []string{"客户案例"}, 2},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			if got := tagMatchTier(newQueryInfo(tc.query), tc.tags); got != tc.want {
				t.Errorf("tagMatchTier(%q, %v)=%d want %d", tc.query, tc.tags, got, tc.want)
			}
		})
	}
}

func TestPathMatchMultiTokenAndNormalization(t *testing.T) {
	cases := []struct {
		name string
		q    string
		path string
		want int
	}{
		{"完整路径全等", "规范/编码规范.md", "规范/编码规范.md", 2},
		{"文件名去扩展名全等", "编码规范", "规范/编码规范.md", 2},
		{"目录分段全等", "规范", "规范/编码规范.md", 2},
		{"中文无空格命中斜杠路径", "收入周报", "收入/周报.md", 1},
		{"空格分隔命中斜杠路径", "收入 周报", "收入/周报.md", 1},
		{"斜杠查询命中路径", "收入/周报", "收入/周报.md", 1},
		{"多 token 跨路径分段", "客户 案例", "客户/案例复盘.md", 1},
		{"多 token 与去扩展名文件名全等", "案例 复盘", "客户/案例复盘.md", 2},
		{"编码规范多 token", "编码 规范", "规范/编码规范.md", 2},
		{"大小写与全角归一化", "ＦＡＱ", "客服/FAQ.md", 2},
		{"路径子串", "上线", "模板/上线检查单.md", 1},
		{"长查询不反向包含路径", "docs/a.md 使用说明", "docs/a.md", 0},
		{"无关查询不命中", "财务", "规范/编码规范.md", 0},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			if got := pathMatchTier(newQueryInfo(tc.q), tc.path); got != tc.want {
				t.Errorf("pathMatchTier(%q, %q)=%d want %d", tc.q, tc.path, got, tc.want)
			}
		})
	}
}

func TestMatchTierEmptyAndPunctuationQueries(t *testing.T) {
	// 纯标点查询：仅允许归一化后的精确名称/标签/路径相等，不做子串或反向匹配。
	q := newQueryInfo("？？")
	if got := nameMatchTier(q, "？？"); got != 2 {
		t.Errorf("punctuation exact name tier=%d want 2", got)
	}
	if got := nameMatchTier(q, "项目？？说明"); got != 0 {
		t.Errorf("punctuation substring name tier=%d want 0", got)
	}
	if got := tagMatchTier(q, []string{"？？"}); got != 2 {
		t.Errorf("punctuation exact tag tier=%d want 2", got)
	}
	if got := tagMatchTier(q, []string{"其他"}); got != 0 {
		t.Errorf("punctuation unrelated tag tier=%d want 0", got)
	}
	if got := tagMatchTier(q, []string{"项目？？说明"}); got != 0 {
		t.Errorf("punctuation substring tag tier=%d want 0", got)
	}
	if got := pathMatchTier(q, "docs/项目？？说明.md"); got != 0 {
		t.Errorf("punctuation substring path tier=%d want 0", got)
	}
	if got := pathMatchTier(q, "？？"); got != 2 {
		t.Errorf("punctuation exact path tier=%d want 2", got)
	}
}

func TestTagReverseBoundaryLength(t *testing.T) {
	// 8 rune 内且无分隔符的短关键词可反向包含标签；超过 8 rune 或含分隔符均不允许。
	tags := []string{"数据", "治理"}
	if got := tagMatchTier(newQueryInfo("数据质量怎么检查"), tags); got != 1 {
		t.Errorf("8-rune short keyword tier=%d want 1", got)
	}
	if got := tagMatchTier(newQueryInfo("数据质量管理与检查规则"), tags); got != 0 {
		t.Errorf("long keyword tier=%d want 0", got)
	}
	// 8 rune 边界（含标签）与 9 rune 边界。
	if got := tagMatchTier(newQueryInfo("数据治理规范说明文档"), tags); got != 0 {
		t.Errorf("9-rune keyword tier=%d want 0", got)
	}
	if got := tagMatchTier(newQueryInfo(fmt.Sprintf("数据%s", "治理与质量检查")), tags); got != 0 {
		t.Errorf("long mixed keyword tier=%d want 0", got)
	}
}

func summaryMatchForTest(query string, fields ...string) (tier int, score float64, ok bool) {
	q := newQueryInfo(query)
	doc := newSummaryDoc(fields...)
	scorer := newSummaryScorer(q, []summaryDoc{doc})
	return scorer.match(doc)
}

func TestSummaryKeywordMatching(t *testing.T) {
	cases := []struct {
		name     string
		query    string
		fields   []string
		wantOK   bool
		wantTier int
	}{
		{"多 token 全包含", "收入 回款", []string{"公司收入周报与回款分析"}, true, 1},
		{"标点分隔全包含", "收入、回款", []string{"收入与回款专题"}, true, 1},
		{"全半角与大小写统一", "ＷＥＥＫＬＹ　report", []string{"Weekly Revenue REPORT"}, true, 1},
		{"多 token 跨字段", "招聘 面试", []string{"招聘面试题库", "面试", "各岗位题库"}, true, 1},
		{"无空格查询模糊覆盖分隔文本", "编码规范", []string{"研发编码与规范"}, true, 0},
		{"自然语言长查询模糊覆盖", "本周回款情况", []string{"本周收入与回款周报，含重点客户回款进度"}, true, 0},
		{"自然语言前缀后缀覆盖", "数据质量怎么检查", []string{"核心指标口径、数据质量检查规则与问题上报流程"}, true, 0},
		{"仅有公共后缀不命中", "客服常见问题", []string{"差旅、招待与日常报销流程指引及常见问题说明"}, false, 0},
		{"仅有公共内部片段不命中", "员工项目数据", []string{"项目人员安排与数据看板"}, false, 0},
		{"无关查询不命中", "员工食堂菜单", []string{"项目人员安排与值班制度"}, false, 0},
		{"所有 token 都必须覆盖", "收入 不存在词", []string{"公司收入周报"}, false, 0},
		{"拉丁词不做模糊覆盖", "weeklyreport", []string{"weekly report"}, false, 0},
		{"三字 token 不做模糊覆盖", "编码规", []string{"研发编码与规范"}, false, 0},
		{"纯标点查询不命中", "、、、", []string{"项目、计划、人员"}, false, 0},
		{"重复二元组仍按位置覆盖", "研究研究", []string{"研究，究研"}, true, 0},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			tier, _, ok := summaryMatchForTest(tc.query, tc.fields...)
			if ok != tc.wantOK {
				t.Fatalf("match(%q)=%v want %v", tc.query, ok, tc.wantOK)
			}
			if ok && tier != tc.wantTier {
				t.Errorf("match(%q) tier=%d want %d", tc.query, tier, tc.wantTier)
			}
		})
	}

	// 超过模糊上限的长 token 只允许精确匹配。
	longToken := "长" + strings.Repeat("测", summaryFuzzyMaxRunes) + "试"
	doc := newSummaryDoc("前缀" + longToken[:len(longToken)/2] + "中间不同内容" + longToken[len(longToken)/2:] + "后缀")
	if _, _, ok := summaryMatchForTest(longToken, doc.norm); ok {
		t.Errorf("overlong token must not fuzzy match")
	}
	if _, _, ok := summaryMatchForTest(longToken, "标题\n"+longToken+"\n摘要"); !ok {
		t.Errorf("overlong token exact match should succeed")
	}
}

func TestSummaryBM25Scoring(t *testing.T) {
	q := newQueryInfo("回款")
	docs := []summaryDoc{
		newSummaryDoc("回款说明"),
		newSummaryDoc("回款回款"),
		newSummaryDoc("回款回款回款说明"),
	}
	scorer := newSummaryScorer(q, docs)
	scores := make([]float64, len(docs))
	for i, d := range docs {
		tier, score, ok := scorer.match(d)
		if !ok || tier != 1 {
			t.Fatalf("doc %d match ok=%v tier=%d want exact", i, ok, tier)
		}
		scores[i] = score
	}
	if !(scores[2] > scores[1] && scores[1] > scores[0]) {
		t.Errorf("BM25 should reward term frequency: scores=%v", scores)
	}

	// 文档长度不参与归一化（b=0）：同样词频的精确命中保持 updated_at 并列顺序的兼容性。
	short := newSummaryDoc("回款")
	long := newSummaryDoc("公司级运营管理周会材料，覆盖收入回款、项目进度与人员安排")
	shortScore := newSummaryScorer(q, []summaryDoc{short, long})
	if _, s1, _ := shortScore.match(short); s1 <= 0 {
		t.Errorf("short doc score=%v want >0", s1)
	}
	if _, s2, _ := shortScore.match(long); s2 <= 0 {
		t.Errorf("long doc score=%v want >0", s2)
	}

	// IDF：同为 2 个命中词，含更稀有词的文档得分更高。
	q2 := newQueryInfo("回款 收入")
	rare := newSummaryDoc("回款 收入 收入")
	common := newSummaryDoc("回款 回款 收入")
	others := []summaryDoc{newSummaryDoc("回款 其他"), newSummaryDoc("回款 其他"), newSummaryDoc("其他")}
	sc := newSummaryScorer(q2, append([]summaryDoc{rare, common}, others...))
	_, rareScore, okRare := sc.match(rare)
	_, commonScore, okCommon := sc.match(common)
	if !okRare || !okCommon {
		t.Fatalf("rare/common should both match: %v %v", okRare, okCommon)
	}
	if !(rareScore > commonScore) {
		t.Errorf("IDF should favor rarer term: rare=%v common=%v", rareScore, commonScore)
	}

	// 模糊命中同样产生正分，且确定性可复现。
	fq := newQueryInfo("编码规范")
	fdoc := newSummaryDoc("研发编码与规范")
	fs := newSummaryScorer(fq, []summaryDoc{fdoc})
	tier1, score1, ok1 := fs.match(fdoc)
	fs2 := newSummaryScorer(fq, []summaryDoc{fdoc})
	tier2, score2, ok2 := fs2.match(fdoc)
	if !ok1 || !ok2 || tier1 != 0 || tier2 != 0 || score1 <= 0 || score1 != score2 {
		t.Errorf("fuzzy scoring unexpected: ok=%v/%v tier=%d/%d score=%v/%v", ok1, ok2, tier1, tier2, score1, score2)
	}

	// 相同文本的文档得分严格相等（无 map 顺序相关误差）。
	dupA := newSummaryDoc("回款 收入 周报")
	dupB := newSummaryDoc("回款 收入 周报")
	dc := newSummaryScorer(q2, []summaryDoc{dupA, dupB})
	_, sa, _ := dc.match(dupA)
	_, sb, _ := dc.match(dupB)
	if sa != sb {
		t.Errorf("identical docs scored differently: %v vs %v", sa, sb)
	}
}
