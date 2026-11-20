package runtime

import (
	"strings"
	"testing"
)

func TestParseVersion(t *testing.T) {
	cases := []struct {
		in                  string
		major, minor, patch int
		wantErr             bool
	}{
		{"v22.16.0", 22, 16, 0, false},
		{"22.1.3", 22, 1, 3, false},
		{"v22.16.0-rc.1", 22, 16, 0, false},
		{" v23.0.0 ", 23, 0, 0, false},
		{"v22.16", 0, 0, 0, true},
		{"v22.x.0", 0, 0, 0, true},
		{"", 0, 0, 0, true},
	}
	for _, c := range cases {
		major, minor, patch, err := ParseVersion(c.in)
		if c.wantErr {
			if err == nil {
				t.Errorf("ParseVersion(%q) 期望报错，实际得到 %d.%d.%d", c.in, major, minor, patch)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseVersion(%q) 返回错误: %v", c.in, err)
			continue
		}
		if major != c.major || minor != c.minor || patch != c.patch {
			t.Errorf("ParseVersion(%q) = %d.%d.%d，期望 %d.%d.%d", c.in, major, minor, patch, c.major, c.minor, c.patch)
		}
	}
}

func TestLatestReleaseURL(t *testing.T) {
	index := []byte(`[
		{"version":"v23.1.0","files":["darwin-arm64-tar"]},
		{"version":"v22.9.0","files":["darwin-arm64-tar"]},
		{"version":"v22.16.0","files":["darwin-arm64-tar","linux-x64-tar"]},
		{"version":"v22.17.0-rc.1","files":["darwin-arm64-tar"]},
		{"version":"v22.18.0","files":["linux-x64-tar"]}
	]`)

	url, filename, version, err := LatestReleaseURL(index, "darwin", "arm64")
	if err != nil {
		t.Fatalf("LatestReleaseURL 返回错误: %v", err)
	}
	if version != "v22.16.0" {
		t.Errorf("version = %q，期望 v22.16.0", version)
	}
	if filename != "node-v22.16.0-darwin-arm64.tar.gz" {
		t.Errorf("filename = %q", filename)
	}
	if !strings.HasSuffix(url, "/v22.16.0/"+filename) {
		t.Errorf("url = %q", url)
	}

	if _, _, _, err := LatestReleaseURL([]byte(`[{"version":"v23.0.0","files":["darwin-arm64-tar"]}]`), "darwin", "arm64"); err == nil {
		t.Error("没有 Node.js 22 时应当报错")
	}
}

func TestSafeJoin(t *testing.T) {
	root := t.TempDir()
	ok, err := safeJoin(root, "node-v22.16.0-darwin-arm64/bin/node")
	if err != nil {
		t.Fatalf("safeJoin 合法路径返回错误: %v", err)
	}
	if !strings.HasPrefix(ok, root) {
		t.Errorf("safeJoin 结果 %q 不在 %q 内", ok, root)
	}
	for _, name := range []string{"../escape", "/etc/passwd", "a/../../b", ""} {
		if _, err := safeJoin(root, name); err == nil {
			t.Errorf("safeJoin(%q) 应当报错", name)
		}
	}
}
