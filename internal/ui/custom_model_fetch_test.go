package pigoui

import (
	"testing"
)

func TestUpstreamModelsURL(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"https://api.deepseek.com", "https://api.deepseek.com/v1/models"},
		{"https://api.deepseek.com/", "https://api.deepseek.com/v1/models"},
		{" https://example.com/api ", "https://example.com/api/v1/models"},
		{"https://api.openai.com/v1", "https://api.openai.com/v1/models"},
		{"https://api.openai.com/v1/", "https://api.openai.com/v1/models"},
		{"", ""},
		{"   ", ""},
	}
	for _, c := range cases {
		if got := upstreamModelsURL(c.in); got != c.want {
			t.Errorf("upstreamModelsURL(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestCustomFetchBaseURL(t *testing.T) {
	// 弹窗填写值优先。
	if got := customFetchBaseURL(" https://relay.example.com ", "deepseek"); got != "https://relay.example.com" {
		t.Fatalf("base = %q, want dialog value", got)
	}
	// 目录里有 deepseek：取目录 Base URL。
	if got := customFetchBaseURL("", "deepseek"); got != "https://api.deepseek.com" {
		t.Fatalf("base = %q, want catalog value", got)
	}
	// 目录里没有且未填写：空串。
	if got := customFetchBaseURL("", "no-such-provider"); got != "" {
		t.Fatalf("base = %q, want empty", got)
	}
}

func TestParseUpstreamModelIDs(t *testing.T) {
	// OpenAI 形状：{"data":[{"id":…}]}
	ids, err := parseUpstreamModelIDs([]byte(`{"object":"list","data":[{"id":"deepseek-chat"},{"id":"deepseek-reasoner"}]}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(ids) != 2 || ids[0] != "deepseek-chat" || ids[1] != "deepseek-reasoner" {
		t.Fatalf("ids = %v", ids)
	}

	// 另一种形状：{"models":[{"name":…}]}，id 缺失退回 name。
	ids, err = parseUpstreamModelIDs([]byte(`{"models":[{"name":"model-a"},{"id":"model-b"},{"id":""}]}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(ids) != 2 || ids[0] != "model-a" || ids[1] != "model-b" {
		t.Fatalf("ids = %v", ids)
	}

	// 两种形状同时出现时去重。
	ids, err = parseUpstreamModelIDs([]byte(`{"data":[{"id":"dup"},{"id":"only-data"}],"models":[{"id":"dup"},{"id":"only-models"}]}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(ids) != 3 || ids[0] != "dup" || ids[1] != "only-data" || ids[2] != "only-models" {
		t.Fatalf("ids = %v", ids)
	}

	// 非法 JSON 报错。
	if _, err = parseUpstreamModelIDs([]byte("not json")); err == nil {
		t.Fatal("want error for invalid json")
	}
}

func TestMergeUpstreamModelItems(t *testing.T) {
	items := []searchListItem{
		{ID: "deepseek-chat", Title: "DeepSeek Chat"},
	}
	upstream := []string{"deepseek-chat", "upstream-a", "  ", "Upstream-A"}
	merged := mergeUpstreamModelItems(items, upstream)
	if len(merged) != 2 {
		t.Fatalf("merged = %+v, want catalog + 1 upstream", merged)
	}
	if merged[1].ID != "upstream-a" || merged[1].Title != "upstream-a" || merged[1].Trailing != "上游" {
		t.Fatalf("upstream item = %+v", merged[1])
	}
	// 上游为空时原样返回。
	again := mergeUpstreamModelItems(items, nil)
	if len(again) != 1 {
		t.Fatalf("merged = %+v, want unchanged", again)
	}
}
