package chatpipeline

import "testing"

func TestIsDegradedSystemReply(t *testing.T) {
	poisoned := []string{
		"AI 生成失败，已切换为文件搜索模式。以下为检索到的原文片段（未经 AI 汇总，请自行核对来源）：\n【IMG.jpg】",
		"AI生成失败，已切换为文件搜索模式。",
		"抱歉，处理您的问题时出现了异常，请稍后再试。",
		"抱歉，我暂时无法回答这个问题。",
		"抱歉，回答已被取消。",
		"当前问题涉及你没有权限访问的知识库。若需检索，请联系管理员申请相应权限。",
	}
	for _, s := range poisoned {
		if !isDegradedSystemReply(s) {
			t.Errorf("expected poisoned reply to be filtered: %q", s)
		}
	}

	normal := []string{
		"1+1 等于 2。",
		"根据《原材料烘料作业工艺规定》，ABS 的烘料温度为 80℃。",
		"你好！我是企业知识助手，可以帮你查询公司制度、工艺规范与群聊记录。",
	}
	for _, s := range normal {
		if isDegradedSystemReply(s) {
			t.Errorf("normal reply must not be filtered: %q", s)
		}
	}
}
