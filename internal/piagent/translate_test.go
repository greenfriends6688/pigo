package piagent

// 这里只验证「协议帧 → harness 事件」的映射，不 spawn pi；真实进程链路由 smoke_test.go 覆盖。

import (
	"encoding/json"
	"testing"

	"pigo/internal/harness"
	"pigo/internal/piagent/wire"
)

func mustFrame(t *testing.T, line string) wire.Frame {
	t.Helper()
	f, err := wire.ParseFrame([]byte(line))
	if err != nil {
		t.Fatalf("parse frame: %v", err)
	}
	return f
}

func TestTranslateStreamsTextAndTools(t *testing.T) {
	var events []harness.Event
	emit := func(e harness.Event) { events = append(events, e) }
	state := newStreamState()

	frames := []string{
		`{"type":"message_start","message":{"role":"assistant"}}`,
		`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"你好"}}`,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"你好"}],"usage":{"input":10,"output":2,"totalTokens":12}}}`,
		`{"type":"tool_execution_start","toolCallId":"t1","toolName":"read","args":{"path":"a.go"}}`,
		`{"type":"tool_execution_update","toolCallId":"t1","partialResult":{"content":[{"type":"text","text":"line1\n"}]}}`,
		`{"type":"tool_execution_update","toolCallId":"t1","partialResult":{"content":[{"type":"text","text":"line1\nline2\n"}]}}`,
		`{"type":"tool_execution_end","toolCallId":"t1","toolName":"read","result":{"content":[{"type":"text","text":"line1\nline2\n"}]}}`,
		`{"type":"agent_end","willRetry":false}`,
	}
	for _, line := range frames {
		ev, ok := decodeEvent(mustFrame(t, line))
		if !ok {
			t.Fatalf("decode %s", line)
		}
		state.translate(ev, emit)
	}

	want := []harness.EventType{
		harness.EventText,
		harness.EventUsage,
		harness.EventToolStart,
		harness.EventToolOutput,
		harness.EventToolOutput,
		harness.EventToolEnd,
		harness.EventDone,
	}
	if len(events) != len(want) {
		t.Fatalf("events = %d (%v), want %d", len(events), events, len(want))
	}
	for i, typ := range want {
		if events[i].Type != typ {
			t.Fatalf("event %d = %s, want %s", i, events[i].Type, typ)
		}
	}
	if events[3].Text != "line1\n" || events[4].Text != "line2\n" {
		t.Fatalf("partial tool output not incremental: %q, %q", events[3].Text, events[4].Text)
	}
	if events[6].StopReason != "completed" {
		t.Fatalf("done stop reason = %q", events[6].StopReason)
	}
}

func TestApprovalFromGate(t *testing.T) {
	gate, ok := parseGatePayload(`mcode-gate {"kind":"command","toolName":"bash","input":{"command":"rm -rf /"},"toolCallId":"t9"}`)
	if !ok {
		t.Fatal("gate payload not parsed")
	}
	req := approvalFromGate(gate)
	if req.Kind != harness.RequestKindCommand || req.ToolID != "t9" || req.Summary != "rm -rf /" {
		t.Fatalf("approval request = %+v", req)
	}
	if got := gateValue(harness.ApprovalResponse{Decision: harness.DecisionAllow}); got != "Allow" {
		t.Fatalf("gate value = %q", got)
	}
	if got := gateValue(harness.ApprovalResponse{Decision: harness.DecisionDeny}); got != "Deny" {
		t.Fatalf("gate value = %q", got)
	}

	// 计划模式只放行只读工具。
	planTurn := harness.Turn{InteractionMode: "plan"}
	if !planBlocksTool(planTurn, "bash") {
		t.Fatal("plan mode should block bash")
	}
	if planBlocksTool(planTurn, "read") {
		t.Fatal("plan mode should allow read")
	}

	// 审批请求的 Input 必须原样保留，界面才能展示命令正文。
	var input map[string]string
	if err := json.Unmarshal(req.Input, &input); err != nil || input["command"] != "rm -rf /" {
		t.Fatalf("approval input = %s", string(req.Input))
	}
}
