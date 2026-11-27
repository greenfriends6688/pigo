package remote

import (
	"os"
	"path/filepath"
	"testing"
)

// TestLocalPiModelsFromConfig 固定 models.json 的兜底解析：用户自己加的模型
// 必须能被目录读出来，并且 id 要补成 pi 接受的 <provider>/<model id>。
func TestLocalPiModelsFromConfig(t *testing.T) {
	dir := t.TempDir()
	content := `{
  "providers": {
    "new-provider": {
      "api": "openai-completions",
      "models": [
        {"id": "auto", "name": "Auto", "contextWindow": 256000},
        {"id": "deepseek-v4-pro", "name": "DeepSeek V4 Pro"}
      ]
    },
    "opencode-go": {
      "models": [{"id": "hy4-flash-free", "name": "Hy4 flash Free"}]
    }
  }
}`
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	got := localPiModelsFromConfig(map[string]string{"PI_CODING_AGENT_DIR": dir}, "")
	if len(got) != 3 {
		t.Fatalf("want 3 models from models.json, got %d: %+v", len(got), got)
	}
	want := map[string]string{
		"new-provider/auto":            "new-provider",
		"new-provider/deepseek-v4-pro": "new-provider",
		"opencode-go/hy4-flash-free":   "opencode-go",
	}
	for _, model := range got {
		provider, ok := want[model.ID]
		if !ok {
			t.Fatalf("unexpected model id %q", model.ID)
		}
		if model.Provider != provider {
			t.Fatalf("model %q: provider = %q, want %q", model.ID, model.Provider, provider)
		}
		delete(want, model.ID)
	}
	if len(want) != 0 {
		t.Fatalf("missing models: %v", want)
	}
	// 已经是 <provider>/<model> 的 id 不能再补一层前缀。
	if err := os.WriteFile(filepath.Join(dir, "models.json"), []byte(`{"providers":{"p":{"models":[{"id":"p/m"}]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	got = localPiModelsFromConfig(map[string]string{"PI_CODING_AGENT_DIR": dir}, "")
	if len(got) != 1 || got[0].ID != "p/m" {
		t.Fatalf("prefixed id changed: %+v", got)
	}
}
