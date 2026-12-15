package service

import "log"

const llmChatLogPrefix = "[llm_chat]"

// ClassifyHubScene 按关键词规则归类场景 1–7。
// CLI 配套外层 Agent 使用：不在 CLI 内嵌真 LLM（用户无需再配 SENSECRAFT_LLM_API_KEY）。
// 需要更智能归类时，Agent 可自行调用模型；BuildSceneClassifyPrompt 仍可作为提示词模板。
func ClassifyHubScene(appName, excerpt, introduction string) (sceneID int, source string, err error) {
	id := MockClassifyScene(appName, excerpt, introduction)
	log.Printf("%s 场景归类 source=rules scene=%d", llmChatLogPrefix, id)
	return id, "rules", nil
}
