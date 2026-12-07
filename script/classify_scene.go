// 本地场景分类 dry-run 入口（不依赖已安装的 CLI 二进制）。
//
// 用法：
//
//	SENSECRAFT_LLM_MOCK=1 go run ./script/classify_scene.go --name "Home light" --excerpt "wifi lamp"
//	go run ./script/classify_scene.go --old-scene 6 --name "Lesson"
//
// 有 API key 时走真模型：SENSECRAFT_LLM_API_KEY / OPENAI_API_KEY。
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"sensecraft-cloud-terminal/internal/service"
)

func main() {
	name := flag.String("name", "", "app name")
	excerpt := flag.String("excerpt", "", "excerpt")
	intro := flag.String("introduction", "", "introduction")
	oldScene := flag.String("old-scene", "", "optional old scene id for remap rules")
	flag.Parse()

	out := map[string]any{}
	if *oldScene != "" {
		kind, mapped, reason := service.ResolveOldSceneRule(*oldScene)
		out["old_scene"] = *oldScene
		out["rule_kind"] = string(kind)
		out["rule_reason"] = reason
		if kind == service.OldSceneRule || kind == service.OldSceneOther {
			if mapped != nil {
				out["scene_id"] = *mapped
				out["source"] = "rule"
			}
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			_ = enc.Encode(out)
			return
		}
	}
	id, src, err := service.ClassifyHubScene(*name, *excerpt, *intro)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	out["scene_id"] = id
	out["source"] = src
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
}
