package swarm

import "strings"

// inheritLeadBeeModel 把主会话当前使用的 provider + model 作为子代理的默认模型写入配置。
// apply 是 ResolveBeeConfig 内的逐层覆盖函数，负责归一化与「非空才覆盖」。
//
// 只有 provider 与 model 都非空时才继承：单有 provider 时直接留空，让 Manager 的
// DefaultBeeSource / 全局默认接管，避免启动一个没有模型的子会话。
// 这里不碰推理强度：默认档位的 Effort 仍按原规则单独应用。
func inheritLeadBeeModel(apply func(provider, model, effort string), leadProvider, leadModel string) {
	provider := strings.TrimSpace(leadProvider)
	model := strings.TrimSpace(leadModel)
	if provider == "" || model == "" {
		return
	}
	apply(provider, model, "")
}
