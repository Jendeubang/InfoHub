package reranking

import (
	"maps"
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Tencent/WeKnora/internal/types"
)

const (
	builtinRerankMinBaseScore     = 0.35
	builtinRerankFAQMinBaseScore  = 0.48
	builtinRerankMaxBoostLowBase  = 0.14 // 确保 base=0.42 时最高不超过 0.56 < 0.58（拒答防幻觉门禁）
	builtinRerankMaxBoostHighBase = 0.22
	builtinRerankTitleWeight      = 0.08
	builtinRerankCodeWeight       = 0.07
	builtinRerankBigramWeight     = 0.04
	builtinRerankContentLexWeight = 0.05
	builtinRerankFAQBoost         = 0.06
	builtinRerankOCRNoisePenalty  = 0.03
)

var (
	codeTokenRe   = regexp.MustCompile(`[A-Za-z0-9]+(?:[-_/+.][A-Za-z0-9]+)*`)
	asciiStopword = map[string]struct{}{
		"a": {}, "an": {}, "the": {}, "is": {}, "are": {}, "of": {}, "to": {}, "in": {}, "for": {}, "and": {}, "or": {},
		"how": {}, "what": {}, "when": {}, "where": {}, "who": {}, "why": {}, "can": {}, "do": {}, "does": {},
	}
	imageExtSuffixes = []string{".png", ".jpg", ".jpeg", ".webp", ".bmp"}
)

// BuiltinRerankEnabled 判断是否启用内置零成本多信号重排器（默认开启）。
// 仅当 INFOHUB_BUILTIN_RERANK_ENABLED 显式设为 false/0/off/no 时关闭。
func BuiltinRerankEnabled() bool {
	val := strings.ToLower(strings.TrimSpace(os.Getenv("INFOHUB_BUILTIN_RERANK_ENABLED")))
	switch val {
	case "false", "0", "off", "no":
		return false
	default:
		return true
	}
}

// RerankBySignals 在无外部重排模型时，基于 5 个确定性信号对候选结果做轻量精排。
// 不修改输入切片中的原始 SearchResult 对象；返回前 topK 条（按新分降序，同分保持原序）。
func RerankBySignals(query string, candidates []*types.SearchResult, topK int) []*types.SearchResult {
	if len(candidates) == 0 {
		return nil
	}
	limit := topK
	if limit <= 0 || limit > len(candidates) {
		limit = len(candidates)
	}
	if strings.TrimSpace(query) == "" {
		return candidates[:limit]
	}

	codes := extractCodeTokens(query)
	bigrams := extractCJKBigramSet(query)
	queryTokens := extractMatchTokens(query)

	type scoredItem struct {
		idx            int
		res            *types.SearchResult
		score          float64
		rawScore       float64
		contentLexical float64
	}
	scored := make([]scoredItem, 0, len(candidates))

	for i, c := range candidates {
		if c == nil {
			continue
		}
		cp := *c
		if c.Metadata != nil {
			cp.Metadata = maps.Clone(c.Metadata)
		} else {
			cp.Metadata = map[string]string{}
		}
		base := c.Score
		if math.IsNaN(base) || math.IsInf(base, 0) {
			base = 0
		}
		title := strings.TrimSpace(c.KnowledgeTitle + " " + c.KnowledgeFilename)
		titleLower := strings.ToLower(title)
		contentLower := strings.ToLower(c.Content)
		bodyLower := strings.ToLower(title + "\n" + c.Content)

		codeRatio := codeHitRatio(codes, bodyLower)
		bigramRatio := bigramCoverage(bigrams, bodyLower)
		contentCodeRatio := codeHitRatio(codes, contentLower)
		contentBigramRatio := bigramCoverage(bigrams, contentLower)
		contentLexical := 0.0
		switch {
		case len(codes) > 0 && len(bigrams) > 0:
			contentLexical = 0.6*contentCodeRatio + 0.4*contentBigramRatio
		case len(codes) > 0:
			contentLexical = contentCodeRatio
		case len(bigrams) > 0:
			contentLexical = contentBigramRatio
		}

		// 强词法证据：命中至少一半精确编号/数字，或中文二元分词覆盖率 >= 35%。
		hasStrongLexicalEvidence := (len(codes) > 0 && codeRatio >= 0.5) || bigramRatio >= 0.35
		// RRF 语义锚定门禁：防止 BM25 修好后域外泛词提问被纯排名归一化 RRF 虚抬至 ~0.97。
		rrfAnchored := false
		if !hasStrongLexicalEvidence {
			if c.VectorScore > 0 && c.VectorScore < 0.55 && base > c.VectorScore {
				base = c.VectorScore
				rrfAnchored = true
			} else if c.VectorScore == 0 && c.MatchType == types.MatchTypeKeywords && base > 0.45 {
				base = 0.45
				rrfAnchored = true
			}
		}

		posBoost := 0.0
		// 防幻觉硬门禁：被 RRF 锚定或低分噪声 (< 0.35) 严禁获得任何正向加分。
		if !rrfAnchored && base >= builtinRerankMinBaseScore {
			// 信号 1：标题 / 文件名命中（最高 +0.08）
			if ratio := tokenHitRatio(queryTokens, titleLower); ratio > 0 {
				posBoost += builtinRerankTitleWeight * ratio
			}
			// 信号 2：文档编号 / 数字 / 日期精确命中（最高 +0.07）
			if len(codes) > 0 && codeRatio > 0 {
				posBoost += builtinRerankCodeWeight * codeRatio
			}
			// 信号 3：中文二元分词覆盖率（最高 +0.04）
			if len(bigrams) > 0 && bigramRatio > 0 {
				posBoost += builtinRerankBigramWeight * bigramRatio
			}
			// 信号 3b：正文精确词法区分度（不含标题，最高 +0.05，用于同文档高分块消歧）
			if contentLexical > 0 {
				posBoost += builtinRerankContentLexWeight * contentLexical
			}
			// 信号 4：FAQ 确定性加权（需基础分 >= 0.48 且至少命中一个有效查询词，+0.06）
			if base >= builtinRerankFAQMinBaseScore && isFAQResult(c) && anyTokenHit(queryTokens, bodyLower) {
				posBoost += builtinRerankFAQBoost
			}

			maxBoost := builtinRerankMaxBoostHighBase
			if base < builtinRerankFAQMinBaseScore {
				maxBoost = builtinRerankMaxBoostLowBase
			}
			if posBoost > maxBoost {
				posBoost = maxBoost
			}
		}

		// 信号 5：高噪声纯图片 OCR 文档轻量降权（-0.03）
		penalty := 0.0
		if isNoisyOCRImageResult(c) {
			penalty = builtinRerankOCRNoisePenalty
		}

		rawScore := base + posBoost - penalty
		finalScore := clampUnit(rawScore)
		cp.Score = finalScore
		cp.Metadata["builtin_rerank"] = "signals-v1"
		cp.Metadata["base_score"] = strconv.FormatFloat(base, 'f', 4, 64)
		cp.Metadata["signal_boost"] = strconv.FormatFloat(posBoost-penalty, 'f', 4, 64)
		if rrfAnchored {
			cp.Metadata["rrf_anchored"] = "true"
		}
		scored = append(scored, scoredItem{
			idx:            i,
			res:            &cp,
			score:          finalScore,
			rawScore:       rawScore,
			contentLexical: contentLexical,
		})
	}

	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		if scored[i].rawScore != scored[j].rawScore {
			return scored[i].rawScore > scored[j].rawScore
		}
		if scored[i].contentLexical != scored[j].contentLexical {
			return scored[i].contentLexical > scored[j].contentLexical
		}
		return scored[i].idx < scored[j].idx
	})

	if limit > len(scored) {
		limit = len(scored)
	}
	out := make([]*types.SearchResult, limit)
	for i := 0; i < limit; i++ {
		out[i] = scored[i].res
	}
	return out
}

func clampUnit(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func isFAQResult(c *types.SearchResult) bool {
	if c == nil {
		return false
	}
	if strings.EqualFold(c.ChunkType, string(types.ChunkTypeFAQ)) {
		return true
	}
	titleUpper := strings.ToUpper(strings.TrimSpace(c.KnowledgeTitle))
	if strings.HasPrefix(titleUpper, "FAQ") || strings.HasPrefix(titleUpper, "QA-") {
		return true
	}
	if c.Metadata != nil {
		src := strings.ToLower(strings.TrimSpace(c.Metadata["source"]))
		if src == "qa_feedback" || src == "faq" {
			return true
		}
	}
	return false
}

func isNoisyOCRImageResult(c *types.SearchResult) bool {
	if c == nil {
		return false
	}
	isImageDoc := strings.HasPrefix(strings.TrimSpace(c.KnowledgeTitle), "群聊图片-")
	if !isImageDoc {
		fn := strings.ToLower(strings.TrimSpace(c.KnowledgeFilename))
		for _, ext := range imageExtSuffixes {
			if strings.HasSuffix(fn, ext) {
				isImageDoc = true
				break
			}
		}
	}
	if !isImageDoc {
		return false
	}
	content := strings.TrimSpace(c.Content)
	totalRunes := utf8.RuneCountInString(content)
	if totalRunes < 120 {
		return true
	}
	noise := 0
	for _, r := range content {
		if unicode.IsSpace(r) {
			continue
		}
		if !unicode.Is(unicode.Han, r) && !unicode.IsLetter(r) && !unicode.IsDigit(r) &&
			r != '，' && r != '。' && r != '、' && r != '：' && r != '；' && r != '？' && r != '！' &&
			r != ',' && r != '.' && r != ':' && r != ';' && r != '-' {
			noise++
		}
	}
	return float64(noise)/float64(totalRunes) > 0.25
}

func extractCodeTokens(query string) []string {
	matches := codeTokenRe.FindAllString(query, -1)
	seen := make(map[string]struct{}, len(matches))
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		low := strings.ToLower(m)
		hasDigit := false
		for _, r := range low {
			if r >= '0' && r <= '9' {
				hasDigit = true
				break
			}
		}
		if !hasDigit && len(low) < 3 {
			continue
		}
		if _, skip := asciiStopword[low]; skip {
			continue
		}
		if _, ok := seen[low]; ok {
			continue
		}
		seen[low] = struct{}{}
		out = append(out, low)
	}
	return out
}

func extractCJKBigramSet(text string) []string {
	var run []rune
	seen := make(map[string]struct{})
	out := make([]string, 0)
	flush := func() {
		if len(run) >= 2 {
			for i := 0; i < len(run)-1; i++ {
				bg := string(run[i : i+2])
				if _, ok := seen[bg]; !ok {
					seen[bg] = struct{}{}
					out = append(out, bg)
				}
			}
		}
		run = run[:0]
	}
	for _, r := range text {
		if unicode.Is(unicode.Han, r) {
			run = append(run, r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func extractMatchTokens(query string) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0)
	add := func(tok string) {
		low := strings.ToLower(strings.TrimSpace(tok))
		if low == "" {
			return
		}
		if _, ok := seen[low]; ok {
			return
		}
		seen[low] = struct{}{}
		out = append(out, low)
	}
	for _, c := range extractCodeTokens(query) {
		add(c)
	}
	for _, bg := range extractCJKBigramSet(query) {
		add(bg)
	}
	return out
}

func tokenHitRatio(tokens []string, haystackLower string) float64 {
	if len(tokens) == 0 || haystackLower == "" {
		return 0
	}
	hits := 0
	for _, tok := range tokens {
		if strings.Contains(haystackLower, tok) {
			hits++
		}
	}
	if hits == 0 {
		return 0
	}
	return float64(hits) / float64(len(tokens))
}

func codeHitRatio(codes []string, haystackLower string) float64 {
	if len(codes) == 0 || haystackLower == "" {
		return 0
	}
	hits := 0
	for _, code := range codes {
		if strings.Contains(haystackLower, code) {
			hits++
		}
	}
	return float64(hits) / float64(len(codes))
}

func bigramCoverage(bigrams []string, haystackLower string) float64 {
	if len(bigrams) == 0 || haystackLower == "" {
		return 0
	}
	hits := 0
	for _, bg := range bigrams {
		if strings.Contains(haystackLower, bg) {
			hits++
		}
	}
	return float64(hits) / float64(len(bigrams))
}

func anyTokenHit(tokens []string, haystackLower string) bool {
	for _, tok := range tokens {
		if strings.Contains(haystackLower, tok) {
			return true
		}
	}
	return false
}
