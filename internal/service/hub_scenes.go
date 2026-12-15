package service

import (
	"fmt"
	"strconv"
	"strings"
)

// HubScene 与 ai-service app_scenarios_array / Hub v1.2 新枚举对齐。
type HubScene struct {
	ID          int
	NameZH      string
	Name        string
	Key         string
	Description string
}

// NewHubScenes 返回发布侧场景分区 1–7（脚本与 CLI 共用，禁止另起枚举）。
func NewHubScenes() []HubScene {
	return []HubScene{
		{1, "效率工具", "Productivity", "productivity", "Practical utilities for monitoring, alerts, dashboards, data tracking, device management, automation, and workflow efficiency."},
		{2, "智能家居", "Smart Home", "smart_home", "Sensing, automation, or control of homes and household devices, including lighting, climate, appliances, energy, and home security."},
		{3, "游戏", "Games", "game", "Play-driven experiences with challenges, scores, competition, progression, puzzles, arcade action, or playful experimentation."},
		{4, "艺术 & 交互", "Art & Interaction", "art_interactive", "Creative expression, aesthetic experiences, generative media, interactive installations, and exploratory sensory interactions."},
		{5, "教育", "Education", "education", "Structured teaching, practice, explanation, or assessment through lessons, tutorials, quizzes, exercises, feedback, or guided projects."},
		{6, "社交", "Social", "social", "Person-to-person or community interaction, including messaging, collaboration, sharing, reactions, and multi-user participation."},
		{7, "其他", "Other", "other", "No defined scene fits, or the app content is insufficient for reliable classification."},
	}
}

// IsValidNewSceneID 判断是否为合法新场景 id。
func IsValidNewSceneID(id int) bool {
	return id >= 1 && id <= 7
}

// MappedRuleKind 存量应用一次性迁移辅助：固定映射 / 需按简介再分 / 直接 other。
// 表来自 Hub v1.2 上线时按现网已有应用定的归类，不是面向未来的长期新旧映射协议。
type MappedRuleKind string

const (
	OldSceneRule      MappedRuleKind = "rule"
	OldSceneClassify  MappedRuleKind = "classify"
	OldSceneOther     MappedRuleKind = "other"
)

// ResolveOldSceneRule 存量旧 scene → 新 1–7 的一次性迁移辅助（对齐当时现网归类结果）。
// 旧 1/999 无法单靠 id 映射，需结合名称/简介走关键词规则；空/未知落到 other=7。
func ResolveOldSceneRule(oldScene any) (kind MappedRuleKind, newScene *int, reason string) {
	if oldScene == nil {
		seven := 7
		return OldSceneOther, &seven, "空值→other"
	}
	s := strings.TrimSpace(fmt.Sprint(oldScene))
	if s == "" || s == "<nil>" {
		seven := 7
		return OldSceneOther, &seven, "空值→other"
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		seven := 7
		return OldSceneOther, &seven, fmt.Sprintf("未知非数字 scene=%v→other", oldScene)
	}
	// 数值：固定落到新枚举；"classify"：需看简介再分
	rules := map[int]any{
		1: "classify", 2: 2, 3: 7, 4: 7, 5: 2, 6: 5, 7: 2, 8: 2, 999: "classify",
	}
	rule, ok := rules[n]
	if !ok {
		if IsValidNewSceneID(n) {
			return OldSceneRule, &n, "已是新枚举 id，保留"
		}
		seven := 7
		return OldSceneOther, &seven, fmt.Sprintf("未知旧 id=%d→other", n)
	}
	if rule == "classify" {
		return OldSceneClassify, nil, fmt.Sprintf("旧 id=%d 需按名称/简介再分", n)
	}
	mapped := rule.(int)
	return OldSceneRule, &mapped, fmt.Sprintf("旧 id=%d→%d", n, mapped)
}

// ClassifySceneByKeywords 按名称/简介关键词粗分到 1–7（无 LLM）。
func ClassifySceneByKeywords(appName, excerpt, introduction string) int {
	blob := strings.ToLower(appName + " " + excerpt + " " + introduction)
	checks := []struct {
		id   int
		keys []string
	}{
		{3, []string{"game", "游戏", "score", "puzzle"}},
		{5, []string{"educat", "教育", "lesson", "quiz", "tutorial"}},
		{2, []string{"home", "家居", "wifi", "light", "climate", "smart home"}},
		{6, []string{"chat", "社交", "message", "community"}},
		{4, []string{"art", "艺术", "music", "generat", "交互"}},
		{1, []string{"monitor", "dashboard", "alert", "效率", "automati", "sensor"}},
	}
	for _, c := range checks {
		for _, k := range c.keys {
			if strings.Contains(blob, k) {
				return c.id
			}
		}
	}
	return 7
}

// MockClassifyScene 保留别名，兼容旧测试/调用。
func MockClassifyScene(appName, excerpt, introduction string) int {
	return ClassifySceneByKeywords(appName, excerpt, introduction)
}
