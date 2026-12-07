package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

const llmChatLogPrefix = "[llm_chat]"

// LLMConfig 从环境变量读取聊天补全配置。
// 无 API key 时走 mock，便于本地 dry-run。
type LLMConfig struct {
	APIKey  string
	BaseURL string
	Model   string
	Mock    bool
}

// LoadLLMConfig 读取 LLM 配置。
// 环境变量：SENSECRAFT_LLM_API_KEY / OPENAI_API_KEY、SENSECRAFT_LLM_BASE_URL、SENSECRAFT_LLM_MODEL、SENSECRAFT_LLM_MOCK。
func LoadLLMConfig() LLMConfig {
	key := strings.TrimSpace(os.Getenv("SENSECRAFT_LLM_API_KEY"))
	if key == "" {
		key = strings.TrimSpace(os.Getenv("OPENAI_API_KEY"))
	}
	base := strings.TrimSpace(os.Getenv("SENSECRAFT_LLM_BASE_URL"))
	if base == "" {
		base = "https://api.openai.com/v1"
	}
	base = strings.TrimRight(base, "/")
	model := strings.TrimSpace(os.Getenv("SENSECRAFT_LLM_MODEL"))
	if model == "" {
		model = "gpt-4o-mini"
	}
	mockEnv := strings.ToLower(strings.TrimSpace(os.Getenv("SENSECRAFT_LLM_MOCK")))
	forceMock := mockEnv == "1" || mockEnv == "true" || mockEnv == "yes"
	cfg := LLMConfig{
		APIKey:  key,
		BaseURL: base,
		Model:   model,
		Mock:    forceMock || key == "",
	}
	if cfg.Mock {
		log.Printf("%s 使用 mock（无 API key 或 SENSECRAFT_LLM_MOCK 已开启）", llmChatLogPrefix)
	}
	return cfg
}

// ChatCompletion 调用 OpenAI 兼容 chat/completions；mock 时返回空串由调用方兜底。
func ChatCompletion(cfg LLMConfig, system, user string) (string, error) {
	if cfg.Mock {
		return "", nil
	}
	body := map[string]any{
		"model": cfg.Model,
		"messages": []map[string]string{
			{"role": "system", "content": system},
			{"role": "user", "content": user},
		},
		"temperature": 0,
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("marshal chat body: %w", err)
	}
	url := cfg.BaseURL + "/chat/completions"
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	client := &http.Client{Timeout: 60 * time.Second}
	log.Printf("%s 请求 model=%s url=%s", llmChatLogPrefix, cfg.Model, url)
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("%s 请求失败: %v", llmChatLogPrefix, err)
		return "", err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		log.Printf("%s HTTP %d（正文已截断，不打印密钥）", llmChatLogPrefix, resp.StatusCode)
		return "", fmt.Errorf("llm HTTP %d", resp.StatusCode)
	}
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(respBody, &parsed); err != nil {
		return "", fmt.Errorf("parse llm response: %w", err)
	}
	if len(parsed.Choices) == 0 {
		return "", fmt.Errorf("llm returned no choices")
	}
	return strings.TrimSpace(parsed.Choices[0].Message.Content), nil
}

// ClassifyHubScene 归类场景：真模型优先，失败或 mock 时用关键词 mock。
func ClassifyHubScene(appName, excerpt, introduction string) (sceneID int, source string, err error) {
	cfg := LoadLLMConfig()
	prompt := BuildSceneClassifyPrompt(appName, excerpt, introduction)
	if !cfg.Mock {
		text, chatErr := ChatCompletion(cfg, "You return only an integer scene id from 1 to 7.", prompt)
		if chatErr != nil {
			log.Printf("%s 真模型失败，回落 mock: %v", llmChatLogPrefix, chatErr)
		} else if id := ParseSceneIDFromAI(text); id > 0 {
			return id, "llm", nil
		} else {
			log.Printf("%s 模型输出无法解析为 1–7，回落 mock", llmChatLogPrefix)
		}
	}
	return MockClassifyScene(appName, excerpt, introduction), "mock", nil
}
