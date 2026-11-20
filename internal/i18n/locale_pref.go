package i18n

import (
	"encoding/json"
	"os"
	"path/filepath"

	"pigo/internal/datadir"
)

// preferenceFile 是语言偏好在数据目录下的文件名。
const preferenceFile = "locale.json"

// preference 是语言偏好文件的结构；第一次启动时文件不存在，使用系统语言。
type preference struct {
	Language string `json:"language"`
}

// preferencePath 返回语言偏好文件的绝对路径。
func preferencePath() string {
	return filepath.Join(datadir.Resolve("", false), preferenceFile)
}

// readPreference 读取保存的语言；文件不存在或内容非法时返回 false。
// 只在启动或 BuildAppMenu 时调用，渲染期不会访问文件系统。
func readPreference() (string, bool) {
	b, err := os.ReadFile(preferencePath())
	if err != nil {
		return "", false
	}
	var pref preference
	if err := json.Unmarshal(b, &pref); err != nil {
		return "", false
	}
	return pref.Language, pref.Language != ""
}

// SaveLanguage 把选中的语种写入数据目录，下次启动沿用。
func SaveLanguage(tag string) error {
	if !supported(tag) {
		return nil
	}
	dir := datadir.Resolve("", false)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(preference{Language: tag})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, preferenceFile), b, 0o600)
}
