package service

import (
	"fmt"
	"path/filepath"
	"strings"
)

// SecretLeakAIPrompt 生成给 AI agent 的密钥泄露自检提示词（中文）。
// 规则扫描只能拦已知形态；完整检查依赖 agent 结合工程上下文判断。
// 提示词本身不含任何密钥原文。
func SecretLeakAIPrompt(manifestPath string, binPaths []string) string {
	mani := strings.TrimSpace(manifestPath)
	if mani == "" {
		mani = "<manifest.json>"
	}
	var bins []string
	for _, p := range binPaths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		bins = append(bins, filepath.Base(p))
	}
	binLine := "（本次未指定固件 .bin；若项目有待上传固件，请自行打开对应文件检查其中嵌着的明文）"
	if len(bins) > 0 {
		binLine = "待检查固件文件：" + strings.Join(bins, "、")
	}

	return fmt.Sprintf(`【CodeCraft Hub 密钥泄露自检】请在上传/发布前完成下列检查。CLI 本地规则扫描只能拦住部分已知写法（如 mgst_、sk-、api_key=），不能覆盖全部密钥形态，必须以本次检查为准。

## 检查范围
1. 应用配置 / Hub manifest（路径：%s）
2. 固件文件里嵌着的明文（ASCII 可读字符串）。%s
3. 项目源码与配置文件（.env、密钥文件、硬编码常量等）
4. 应用介绍/文档文案中是否粘贴了真实密钥

## 判定标准
- 若发现密钥、密码、Token、Access Key 等已写死在发布物或将随应用公开分发：视为泄露风险。
- 高德/天气等厂商控制台复制的裸 hex、自定义变量名下的密钥，规则扫描可能漏掉，必须人工/AI 语义判断。

## 处理要求（命中时）
1. 立即停止上传与发布，不要继续 file upload / app create / app publish。
2. 向用户说明「哪类文件/哪个字段」有问题，不要在对话、日志、review 笔记里写出密钥原文。
3. 从固件与公开配置中去掉明文；改为在 flash-firmware 的 precheck_fields 中登记「安装/烧录时由用户填写」的参数（secret=true，禁止 default）。
4. 修好后重新运行：sensecraft-cli app precheck --manifest <manifest> [--bin <firmware.bin>]，并再次完成本自检。

## 通过标准
- 规则扫描通过，且本自检未发现写死在发布物中的密钥。
- 需要用户提供的密钥仅出现在 precheck_fields 声明中，不出现在固件与公开 JSON 的明文值里。
`, mani, binLine)
}
