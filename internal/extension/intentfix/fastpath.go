package intentfix

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Tencent/WeKnora/internal/types"
)

// 企业知识库领域强特征：命中任意一项时绝不走非知识库直答快路，必须交由完整意图分类与检索链路。
var kbDomainHintRe = regexp.MustCompile(`(?i)(知识库|文档|文件|资料|制度|规范|标准|规程|流程|手册|报告|群聊|日报|周报|月报|微盘|会议|纪要|审批|部门|公司|项目|产品|物料|齐套|工艺|参数|配方|注塑|烘料|检验|报销|请假|考勤|员工|同事|客户|订单|合同|编号|型号|报价|价格|库存|设备|模具|故障|异常|出入口|sop|erp|crm|oa|pdf|word|excel|[a-z]{2,}-\d+)`)

// 纯问候 / 致谢 / 告别短语。
var pureGreetingSet = map[string]struct{}{
	"你好": {}, "您好": {}, "你好呀": {}, "你好啊": {}, "嗨": {}, "哈喽": {},
	"hi": {}, "hello": {}, "hey": {}, "hola": {},
	"在吗": {}, "在不在": {}, "在么": {},
	"早上好": {}, "上午好": {}, "中午好": {}, "下午好": {}, "晚上好": {}, "早安": {}, "晚安": {},
	"谢谢": {}, "谢谢你": {}, "非常感谢": {}, "感谢": {}, "多谢": {}, "辛苦了": {}, "thanks": {}, "thank you": {},
	"再见": {}, "拜拜": {}, "bye": {}, "byebye": {}, "88": {},
}

// 机器人身份与能力询问（不需要检索企业知识库）。
var botIdentityRe = regexp.MustCompile(`^(请问)?(你|您)?(是谁|叫什么|叫什么名字|能做什么|可以做什么|会做什么|有什么功能|介绍一下你自己|自我介绍|是什么模型|用的什么模型|是哪个模型)$`)

// 纯算术运算识别：必须包含至少两个数字和至少一个运算符，且剥离数字/运算符/常见算术引导词后无其余业务词。
var (
	mathNumberRe   = regexp.MustCompile(`\d+(?:\.\d+)?`)
	mathOperatorRe = regexp.MustCompile(`[+\-*/×÷^]|加|减|乘以|乘|除以|除`)
	mathStripRe    = regexp.MustCompile(`(?i)(请问|帮我|请帮我|麻烦|算一下|算一算|计算一下|计算|求一下|求|等于几|等于多少|是多少|得几|得多少|等于|的结果|乘以|除以|[+\-*/×÷^=()（）加减乘除]|多少|几|吗|呢|呀|啊|吧|\d+(?:\.\d+)?|\s+)`)
	trimPunctRe    = regexp.MustCompile(`^[\s\p{P}\p{S}]+|[\s\p{P}\p{S}]+$`)
)

// FastClassifyNonKB 在不消耗任何 LLM Token 的前提下，对高置信度的非知识库提问
// （纯问候、机器人自我介绍、纯数学四则运算等）做确定性意图识别，直接跳过改写 LLM、
// 向量检索与 Rerank，降低响应延迟并避免在 LLM 异常时误输出无关知识库片段。
func FastClassifyNonKB(query string) (types.QueryIntent, bool) {
	q := strings.TrimSpace(query)
	if q == "" || utf8.RuneCountInString(q) > 60 {
		return "", false
	}
	if kbDomainHintRe.MatchString(q) {
		return "", false
	}

	cleaned := strings.ToLower(strings.TrimSpace(trimPunctRe.ReplaceAllString(q, "")))
	if cleaned == "" {
		return "", false
	}

	if _, ok := pureGreetingSet[cleaned]; ok {
		return types.IntentGreeting, true
	}

	if botIdentityRe.MatchString(cleaned) {
		return types.IntentChitchat, true
	}

	// 纯四则运算（如 "1+1", "1+1等于几?", "(12+8)*3是多少", "100除以4等于多少"）
	if isPureArithmeticQuery(q) {
		return types.IntentChitchat, true
	}

	return "", false
}

func isPureArithmeticQuery(q string) bool {
	nums := mathNumberRe.FindAllString(q, -1)
	if len(nums) < 2 {
		return false
	}
	if !mathOperatorRe.MatchString(q) {
		return false
	}
	rest := mathStripRe.ReplaceAllString(q, "")
	rest = trimPunctRe.ReplaceAllString(rest, "")
	return rest == ""
}
