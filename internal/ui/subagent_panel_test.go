package pigoui

import (
	"strings"
	"testing"
	"time"
)

// currentSessionsSource 复用测试里的假本地来源，只额外给出子会话列表。
type currentSessionsSource struct {
	*fakeLocalPiSource
	sub []SubagentSession
}

func (f *currentSessionsSource) SubagentSessions() []SubagentSession        { return f.sub }
func (f *currentSessionsSource) SubagentMessages(string) ([]Message, error) { return nil, nil }

// 让类型显式满足 LocalPiSource（fakeLocalPiSource 的方法集已带这三个）。
var _ LocalPiSource = (*currentSessionsSource)(nil)

// TestSubagentSessionsForCurrent 固定会话隔离口径：只列当前会话名下的子会话；
// 当前选中的是子会话本身时退回它父亲的会话，其它会话的子会话一律不出现。
func TestSubagentSessionsForCurrent(t *testing.T) {
	all := []SubagentSession{
		{ID: "pi-local:sub:a1", ParentSidebarID: "pi-local:/a", Title: "A1"},
		{ID: "pi-local:sub:a2", ParentSidebarID: "pi-local:/a", Title: "A2"},
		{ID: "pi-local:sub:b1", ParentSidebarID: "pi-local:/b", Title: "B1"},
		{ID: "wb-sub:1", ParentSidebarID: "wb-session:p:s", Title: "WB"},
	}
	src := &currentSessionsSource{fakeLocalPiSource: &fakeLocalPiSource{}, sub: all}
	cases := []struct {
		current string
		want    []string
	}{
		{"pi-local:/a", []string{"pi-local:sub:a1", "pi-local:sub:a2"}},
		{"pi-local:sub:a1", []string{"pi-local:sub:a1", "pi-local:sub:a2"}},
		{"pi-local:/b", []string{"pi-local:sub:b1"}},
		{"other-thread", nil},
		{"", nil},
	}
	for _, tc := range cases {
		s := &chatState{selectedThreadID: tc.current, localPiSource: src}
		got := subagentSessionsForCurrent(s)
		if len(got) != len(tc.want) {
			t.Fatalf("current=%q: got %d sessions (%+v), want %d", tc.current, len(got), got, len(tc.want))
		}
		for i, id := range tc.want {
			if got[i].ID != id {
				t.Errorf("current=%q: got[%d]=%q, want %q", tc.current, i, got[i].ID, id)
			}
		}
	}
}

func TestFullHistoryHTML(t *testing.T) {
	th := Thread{ID: "th-1", Title: "test", UpdatedAt: time.Now()}
	msgs := []Message{
		{ID: "m1", Role: "user", Text: "你好", CreatedAt: time.Now().Format(time.RFC3339)},
		{ID: "m2", Role: "assistant", Text: "收到", CreatedAt: time.Now().Format(time.RFC3339)},
		{ID: "m3", Role: "tool", Text: "total 8", ToolName: "bash", ToolInput: "{}", CreatedAt: time.Now().Format(time.RFC3339)},
	}
	doc, err := buildFullHistoryHTML(th, msgs)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`data-filter="default"`, `data-filter="no-tools"`, `data-filter="user-only"`,
		`data-filter="labeled-only"`, `data-filter="all"`, `id="tree-container"`,
		`id="session-data"`, `id="messages"`, `filter-btn`,
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("missing %q in HTML", want)
		}
	}
	if strings.Contains(doc, "{{") {
		t.Error("unreplaced template placeholder")
	}
}
