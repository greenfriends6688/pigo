package piagent

// 本文件负责把一轮的启动参数固定下来：哪些东西只能在进程启动时指定（工作目录、模型类别、
// 额外参数），哪些可以之后再改（qualified 模型走 set_model，思考档位走
// set_thinking_level）。这些固定项参与复用键，键不同的进程不能互相顶替。

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"strings"

	"pigo/internal/harness"
	"pigo/internal/piagent/wire"
)

// excludedDelegateTools 与 TS 版保持一致：mcode 会话里不再暴露 billion-context 的委派三件套。
const excludedDelegateTools = "acp_delegate,acp_delegate_wait,acp_delegate_cancel"

// launchSpec 是启动 pi 所需、且不能靠 RPC 改动的信息。
type launchSpec struct {
	binary string
	// args 是除 `--mode rpc` 之外的启动参数（wire 层会补上 --mode rpc）。
	args []string
	// env 是追加给子进程的环境变量（transport 负责与宿主环境合并）。
	env   []string
	key   string
	model string
}

// planLaunch 汇总本轮的启动参数与复用键。
func (h *Harness) planLaunch(turn harness.Turn) launchSpec {
	binary := strings.TrimSpace(h.opts.Binary)
	if binary == "" {
		binary = "pi"
	}
	// GUI 进程的 PATH 里通常没有 node 全局 bin，pi 又是需要 node 的脚本：
	// 裸名字一律解析成绝对路径；解析失败保留原值，让启动错误照常暴露。
	if !strings.Contains(binary, "/") {
		if resolved := wire.FindExecutable(binary); resolved != "" {
			binary = resolved
		}
	}

	args := buildArgs(turn, h.opts.ExtraArgs)
	env := []string{"PI_SKIP_VERSION_CHECK=1", "PI_TELEMETRY=0"}
	env = append(env, h.opts.Env...)
	env = append(env, turn.Env...)

	spec := launchSpec{
		binary: binary,
		args:   args,
		env:    env,
		model:  turn.Model,
	}
	spec.key = launchKey(spec, turn, h.opts)
	return spec
}

// buildArgs 组装 `pi --mode rpc` 的追加启动参数。
// 固定传 --no-approve：忽略项目里不受信任的文件（这是 pi 的信任开关，不是工具审批开关）。
// 工具审批走扩展的 extension_ui_request，由适配器应答。
func buildArgs(turn harness.Turn, extra []string) []string {
	args := []string{"--no-approve"}
	// pi 默认只开 read / bash / edit / write，计划模式下只剩 read，模型只能猜路径。
	// 用 +name 形式补上只读检索工具，既保留默认集合，也不会变成白名单把扩展工具挡在外面。
	args = append(args, "--tools", "+grep,+find,+ls")
	// 委派只留两条路：改代码靠 bee，只读调查靠 subagent。
	args = append(args, "-xt", excludedDelegateTools)

	// "default" 是模型目录的占位行，交给 pi 自己的默认模型解析，不传 --model。
	if turn.Model != "" && turn.Model != "default" {
		if provider, modelID, qualified := splitModelRef(turn.Model); qualified {
			args = append(args, "--provider", provider, "--model", modelID)
		} else {
			args = append(args, "--model", modelID)
		}
	}
	if turn.Effort != "" {
		args = append(args, "--thinking", turn.Effort)
	}
	if turn.SessionID != "" {
		args = append(args, "--session", turn.SessionID)
	}
	return append(args, extra...)
}

// splitModelRef 拆分 pi 的 "provider/model" 形式；不含斜杠时只返回模型名。
func splitModelRef(model string) (provider, modelID string, qualified bool) {
	if index := strings.Index(model, "/"); index > 0 && index < len(model)-1 {
		return model[:index], model[index+1:], true
	}
	return "", model, false
}

// modelClass 把 turn.Model 归为三类：交给 pi 默认解析的 "default"、可以用 set_model
// 就地切换的 "qualified"（provider/model 形式），以及只能靠启动参数指定的裸模型 id。
func modelClass(model string) string {
	if model == "" || model == "default" {
		return "default"
	}
	if _, _, qualified := splitModelRef(model); qualified {
		return "qualified"
	}
	return "model:" + model
}

// launchKey 是进程复用键：启动后无法再改的东西都进来（模型与思考档位只记类别）。
// 取哈希是为了不在内存里多留一份拼好的端点令牌与 API key。
// 会话文件不进来：新会话的路径要等 get_state 回报，复用与否由 session.sessionID 单独比较。
func launchKey(spec launchSpec, turn harness.Turn, opts Options) string {
	parts := []string{
		spec.binary,
		turn.WorkDir,
		modelClass(turn.Model),
		strconv.FormatBool(turn.Effort != ""),
		strings.Join(spec.env, "\x01"),
		strings.Join(opts.ExtraArgs, "\x01"),
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

// wireOptions 把一轮的启动信息翻译成 wire 子进程参数。
func (h *Harness) wireOptions(turn harness.Turn, spec launchSpec) wire.Options {
	return wire.Options{
		PiPath: spec.binary,
		Cwd:    turn.WorkDir,
		// 空目录让 transport 走 PI_CODING_AGENT_DIR / ~/.pi/agent 的默认解析。
		AgentDir:  strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")),
		LogPath:   h.opts.LogPath,
		ExtraArgs: append([]string(nil), spec.args...),
	}
}

// imagePayload 是 prompt 请求中携带的一张图片，字段与 pi 的 ImageContent 一致。
type imagePayload struct {
	Type     string `json:"type"`
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
}

// imagePayloads 读取本地图片并编码为 prompt 请求携带的图片载荷。
// 不是图片的附件跳过：它们的路径已由上层写进 Prompt，agent 可以用文件工具读取。
func imagePayloads(paths []string) ([]imagePayload, error) {
	var images []imagePayload
	for _, path := range paths {
		mimeType, ok := harness.ImageMediaType(path)
		if !ok {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("piagent: 读取图片 %s: %w", path, err)
		}
		images = append(images, imagePayload{
			Type:     "image",
			Data:     base64.StdEncoding.EncodeToString(data),
			MimeType: mimeType,
		})
	}
	return images, nil
}
