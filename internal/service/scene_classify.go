package service

import "log"

const sceneClassifyLogPrefix = "[scene_classify]"

// ClassifyHubScene 按关键词规则归类场景 1–7。
// CLI 不内嵌、不读取任何 LLM API Key；更细的归类由外层 Agent 自行完成。
func ClassifyHubScene(appName, excerpt, introduction string) (sceneID int, source string, err error) {
	id := ClassifySceneByKeywords(appName, excerpt, introduction)
	log.Printf("%s 场景归类 source=rules scene=%d", sceneClassifyLogPrefix, id)
	return id, "rules", nil
}
