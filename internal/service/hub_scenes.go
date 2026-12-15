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

// MappedRuleKind 与存量 remap 脚本一致：规则映射 / 需 AI / 直接 other。
type MappedRuleKind string

const (
	OldSceneRule  MappedRuleKind = "rule"
	OldSceneAI    MappedRuleKind = "ai"
	OldSceneOther MappedRuleKind = "other"
)

// ResolveOldSceneRule 对齐 hub_v12_remap：固定映射或需 AI。
// 旧 1/999 需 AI；空/未知落到 other=7。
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
	rules := map[int]any{
		1: "ai", 2: 2, 3: 7, 4: 7, 5: 2, 6: 5, 7: 2, 8: 2, 999: "ai",
	}
	rule, ok := rules[n]
	if !ok {
		if IsValidNewSceneID(n) {
			return OldSceneRule, &n, "已是新枚举 id，保留"
		}
		seven := 7
		return OldSceneOther, &seven, fmt.Sprintf("未知旧 id=%d→other", n)
	}
	if rule == "ai" {
		return OldSceneAI, nil, fmt.Sprintf("旧 id=%d 需 AI 扫简介", n)
	}
	mapped := rule.(int)
	return OldSceneRule, &mapped, fmt.Sprintf("旧 id=%d→%d", n, mapped)
}

// BuildSceneClassifyPrompt 构造「只返回 1–7」的归类提示词（与 Hub remap 对齐）。
// CLI 自身不调 LLM；外层 Agent 若要用模型归类可复用此模板。
func BuildSceneClassifyPrompt(appName, excerpt, introduction string) string {
	var b strings.Builder
	b.WriteString("You classify a SenseCraft Hub application into exactly one scene id.\n")
	b.WriteString("Return ONLY the integer scene id (1-7), no other text.\n")
	b.WriteString("Scene catalog:\n")
	for _, s := range NewHubScenes() {
		b.WriteString(fmt.Sprintf("%d %s/%s (%s): %s\n", s.ID, s.NameZH, s.Name, s.Key, s.Description))
	}
	b.WriteString("\n")
	b.WriteString("App name: " + appName + "\n")
	b.WriteString("Excerpt: " + excerpt + "\n")
	b.WriteString("Introduction: " + introduction + "\n")
	return b.String()
}

// ParseSceneIDFromAI 从模型输出解析 1–7；失败返回 0。
func ParseSceneIDFromAI(text string) int {
	text = strings.TrimSpace(text)
	for _, part := range strings.FieldsFunc(text, func(r rune) bool {
		return r < '0' || r > '9'
	}) {
		if part == "" {
			continue
		}
		n, err := strconv.Atoi(part)
		if err == nil && IsValidNewSceneID(n) {
			return n
		}
	}
	return 0
}

// MockClassifyScene 无真实模型时按关键词粗分，便于本地测通。
func MockClassifyScene(appName, excerpt, introduction string) int {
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
