package pigoui

import "testing"

// TestModelCatalogGroups 固定「全部模型」的分组口径：pi 这种聚合 CLI 的模型
// 按 Detail（上游 provider）分组，普通供应商整组显示，空目录不出现。
func TestModelCatalogGroups(t *testing.T) {
	providers := []ProviderInfo{
		{ID: "pi", Name: "Pi", Models: []ModelInfo{
			{ID: "opencode-go/hy4-flash-free", Name: "Hy4", Detail: "opencode-go"},
			{ID: "new-provider/auto", Name: "Auto", Detail: "new-provider"},
			{ID: "opencode-go/deepseek", Name: "DeepSeek", Detail: "opencode-go"},
			{ID: "default", Name: "默认"},
		}},
		{ID: "claude", Name: "Claude", Models: []ModelInfo{{ID: "claude-opus-5-5"}}},
		{ID: "codex", Name: "Codex"},
	}
	groups := modelCatalogGroups(providers)
	if len(groups) != 4 {
		t.Fatalf("want 4 groups, got %d: %+v", len(groups), groups)
	}
	wantName := []string{"opencode-go", "new-provider", "Pi", "Claude"}
	wantCount := []int{2, 1, 1, 1}
	for i, group := range groups {
		if group.Name != wantName[i] || len(group.Models) != wantCount[i] {
			t.Errorf("group %d = %q/%d, want %q/%d", i, group.Name, len(group.Models), wantName[i], wantCount[i])
		}
	}
	// 分组不能改掉收藏所需的 provider：pi 的模型仍要落在 pi 上。
	for _, group := range groups[:3] {
		if group.Provider.ID != "pi" {
			t.Errorf("group %q: provider = %q, want pi", group.Name, group.Provider.ID)
		}
	}
}
