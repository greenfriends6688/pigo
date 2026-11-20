package piagent

// 本文件应答 pi 扩展发来的交互请求（extension_ui_request）：工具门禁、选择、确认、输入。
// 随包内嵌的 mcode-gate.ts 每次把工具调用以标题 "mcode-gate {…}" 的 select 发回来，
// 用户自己的 -e 扩展也可能发来同类请求；这里按与 TS 引擎相同的规则映射到
// turn.Approver / turn.Interactor，没有审批方时一律拒绝，避免请求悬在管道里卡死当轮。

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"pigo/internal/harness"
	"pigo/internal/piagent/wire"
)

// gateTitlePrefix 是 pi 扩展在 select 标题里标记工具门禁的前缀。
const gateTitlePrefix = "mcode-gate "

// confirmMethod 是 pi 扩展的确认类提问，应答走 confirmed 字段而不是 value。
const confirmMethod = "confirm"

// gatePayload 是 mcode-gate 门禁标题中携带的工具调用信息。
type gatePayload struct {
	Kind       string          `json:"kind"`
	ToolName   string          `json:"toolName"`
	Input      json.RawMessage `json:"input"`
	ToolCallID string          `json:"toolCallId"`
	Sensitive  string          `json:"sensitive,omitempty"`
}

// readOnlyGateTools 是门禁扩展直接放行的工具（与 mcode-gate.ts 的 readOnly 表一致）。
var readOnlyGateTools = map[string]bool{
	"read": true, "grep": true, "find": true, "ls": true,
	"mcode_mcp_list": true, "ask_user_question": true, "todo_write": true, "vision": true,
}

// builtinMCPToolPrefix 是 mcode 自带 MCP 工具的名字前缀（见 mcp_bridge.ts）；
// 它们的权限由 MCP 服务端自己校验，计划模式下不算写操作（与 mcode-gate.ts 一致）。
const builtinMCPToolPrefix = "mcp__mcode__"

// planBlocksTool 判断计划模式下这次调用是否直接拒绝：计划模式只读，只放行只读工具与
// mcode 自带 MCP 工具。只读 shell 命令由门禁扩展直接放行，不会进到这里。
func planBlocksTool(turn harness.Turn, toolName string) bool {
	if turn.InteractionMode != "plan" {
		return false
	}
	return !readOnlyGateTools[toolName] && !strings.HasPrefix(toolName, builtinMCPToolPrefix)
}

// parseGatePayload 从 select 标题解析门禁载荷；非门禁标题返回 ok=false。
func parseGatePayload(title string) (*gatePayload, bool) {
	if !strings.HasPrefix(title, gateTitlePrefix) {
		return nil, false
	}
	var gate gatePayload
	if err := json.Unmarshal([]byte(strings.TrimPrefix(title, gateTitlePrefix)), &gate); err != nil {
		return nil, false
	}
	if gate.Kind == "" {
		gate.Kind = "tool"
	}
	return &gate, true
}

// approvalFromGate 把门禁载荷翻译为审批请求。
func approvalFromGate(gate *gatePayload) harness.ApprovalRequest {
	kind := harness.RequestKindTool
	switch gate.Kind {
	case "command":
		kind = harness.RequestKindCommand
	case "fileChange":
		kind = harness.RequestKindFileChange
	}
	name := gate.ToolName
	if name == "" {
		name = "tool"
	}
	req := harness.ApprovalRequest{
		ToolID:    gate.ToolCallID,
		ToolName:  name,
		Input:     gate.Input,
		Kind:      kind,
		Sensitive: gate.Sensitive,
	}
	// 摘要取行内标题：命令取 command，文件变更取 path，只读工具优先取路径或模式。
	switch kind {
	case harness.RequestKindCommand:
		req.Summary = inputString(gate.Input, "command")
	case harness.RequestKindFileChange:
		req.Summary = inputString(gate.Input, "path")
	default:
		for _, key := range []string{"path", "pattern", "glob"} {
			if s := inputString(gate.Input, key); s != "" {
				req.Summary = s
				break
			}
		}
	}
	return req
}

// gateValue 把审批答复映射为 pi 扩展期望的选项文本（Allow / Allow for session / Deny）。
// DecisionAsk 在这里等同于拒绝：适配器没有向用户二次确认的通道。
func gateValue(resp harness.ApprovalResponse) string {
	for _, answers := range resp.Answers {
		for _, answer := range answers {
			if strings.EqualFold(answer, "allow for session") {
				return "Allow for session"
			}
		}
	}
	if resp.Decision == harness.DecisionAllow {
		return "Allow"
	}
	return "Deny"
}

// questionRequest 把 pi 扩展的提问包装为 harness 审批请求（Kind 为 question）。
func questionRequest(id, prompt string, options []string) harness.ApprovalRequest {
	question := harness.Question{
		ID:          id,
		Header:      "Pi",
		Prompt:      prompt,
		AllowsOther: len(options) == 0,
	}
	for _, option := range options {
		question.Choices = append(question.Choices, harness.QuestionChoice{Label: option})
	}
	return harness.ApprovalRequest{
		Kind:      harness.RequestKindQuestion,
		ToolName:  "question",
		Summary:   prompt,
		Questions: []harness.Question{question},
	}
}

// handleExtensionUI 应答 pi 扩展发来的交互请求。
// notify / setWidget 等没有应答通道，直接忽略；setStatus 里的 Magpie 账号回传另行消费。
func (h *Harness) handleExtensionUI(ctx context.Context, turn harness.Turn, client *wire.Client, ev rpcEvent) {
	// setStatus 是无需应答的通知：Magpie 桥用它回传实际路由到的上游账号。
	if ev.Method == "setStatus" {
		return
	}
	id := ev.ID
	if id == "" {
		id = ev.RequestID
	}
	if id == "" {
		return
	}
	payload := uiPayload{Title: ev.Title, Options: ev.Options}
	if len(ev.Message) > 0 {
		var message string
		if err := json.Unmarshal(ev.Message, &message); err == nil {
			payload.Message = message
		} else if payload.Title == "" && len(payload.Options) == 0 {
			// 旧格式把整个载荷塞在 message 对象里。
			_ = json.Unmarshal(ev.Message, &payload)
		}
	}
	if len(ev.Params) > 0 {
		_ = json.Unmarshal(ev.Params, &payload)
	}

	switch ev.Method {
	case "select":
		title := strings.TrimSpace(payload.Title)
		if title == "" && len(payload.Options) == 0 {
			// 没有标题也没有选项：问也问不出东西，直接取消，别弹空白提问。
			h.sendUI(client, wire.CancelResponse(id))
			return
		}
		if gate, ok := parseGatePayload(title); ok {
			h.answerGate(ctx, turn, client, id, gate)
			return
		}
		h.answerQuestion(ctx, turn, client, id, "", title, payload.Options)
	case confirmMethod:
		prompt := strings.TrimSpace(payload.Title)
		if message := strings.TrimSpace(payload.Message); message != "" {
			prompt = prompt + "\n" + message
		}
		h.answerQuestion(ctx, turn, client, id, confirmMethod, prompt, []string{"Yes", "No"})
	case "input", "editor":
		h.answerQuestion(ctx, turn, client, id, "", strings.TrimSpace(payload.Title), nil)
	default:
		// 其余方法不需要应答。
	}
}

// uiPayload 是 extension_ui_request 的标题/正文/选项载荷。
type uiPayload struct {
	Title   string   `json:"title"`
	Message string   `json:"message"`
	Options []string `json:"options"`
}

// answerGate 应答一次工具门禁：计划模式只读，能改东西的调用直接拒绝，其余交 turn.Approver 裁决。
func (h *Harness) answerGate(ctx context.Context, turn harness.Turn, client *wire.Client, id string, gate *gatePayload) {
	req := approvalFromGate(gate)
	resp := harness.ApprovalResponse{Decision: harness.DecisionDeny}
	if !planBlocksTool(turn, req.ToolName) {
		if interactor, ok := turn.Approver.(harness.Interactor); ok && interactor != nil {
			if answer, err := interactor.Interact(ctx, req); err == nil {
				resp = answer
			}
		} else if turn.Approver != nil {
			if decision, err := turn.Approver.Approve(ctx, req); err == nil {
				resp.Decision = decision
			}
		}
	}
	val := gateValue(resp)
	if gate.Sensitive != "" && val == "Allow for session" {
		val = "Allow"
	}
	err := client.Send(wire.ValueResponse(id, val))
	harness.AckDelivery(turn.Approver, req, err)
}

// answerQuestion 应答选择/确认/输入请求；没有可用的交互方时按取消应答，等价于用户放弃。
func (h *Harness) answerQuestion(ctx context.Context, turn harness.Turn, client *wire.Client, id, method, prompt string, options []string) {
	req := questionRequest(id, prompt, options)
	var resp harness.ApprovalResponse
	if interactor, ok := turn.Approver.(harness.Interactor); ok && interactor != nil {
		if answer, err := interactor.Interact(ctx, req); err == nil {
			resp = answer
		}
	} else if turn.Approver != nil {
		if decision, err := turn.Approver.Approve(ctx, req); err == nil && decision == harness.DecisionAllow {
			resp = harness.ApprovalResponse{Decision: decision, Answers: map[string][]string{id: {"Yes"}}}
		}
	}

	answers := answersFor(resp, id)
	var cmd wire.Command
	switch {
	case len(answers) == 0:
		cmd = wire.CancelResponse(id)
	case method == confirmMethod:
		cmd = wire.ConfirmResponse(id, strings.EqualFold(answers[0], "yes"))
	default:
		cmd = wire.ValueResponse(id, answers[0])
	}
	err := client.Send(cmd)
	harness.AckDelivery(turn.Approver, req, err)
}

// sendUI 写回一条无需审批的扩展应答（例如取消空提问）。
func (h *Harness) sendUI(client *wire.Client, cmd wire.Command) {
	_ = client.Send(cmd)
}

// answersFor 取某道题的答案；答案缺失时按题目 ID 排序展平全部答案兜底。
func answersFor(resp harness.ApprovalResponse, id string) []string {
	if answers := resp.Answers[id]; len(answers) > 0 {
		return answers
	}
	keys := make([]string, 0, len(resp.Answers))
	for key := range resp.Answers {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var flat []string
	for _, key := range keys {
		flat = append(flat, resp.Answers[key]...)
	}
	return flat
}
