package enum

const (
	DeviceTypeGtw  = 1
	DeviceTypeNode = 2
	DeviceTypeKit  = 5
)

const (
	DevKitSKUBlankDevice   = "blank_device"
	DevKitSKUXiao          = "xiao"
	DevKitSKUGroveVisionAI = "grove_vision_ai"
	// DevKitSKUCodeCraftHardware 是 CodeCraft Hub 应用广场（v1.2）新增的开发套件类型。
	// 后端全局常量表（uniform type）中 key 为 64，中英文名均为 codecraft-hardware。
	// 注意：本地只做白名单校验，后端对每个组织每种 SKU 的数量上限（5 个）与其他 SKU 一致。
	DevKitSKUCodeCraftHardware = "codecraft_hardware"
)

// DevKitSKUList 是 `device devkit create --sku` 允许的取值。
// 白名单是本地硬编码的，后端新增套件类型时必须同步在这里追加，否则 CLI 会在发请求前就拒绝。
var DevKitSKUList = []string{
	DevKitSKUBlankDevice,
	DevKitSKUXiao,
	DevKitSKUGroveVisionAI,
	DevKitSKUCodeCraftHardware,
}
