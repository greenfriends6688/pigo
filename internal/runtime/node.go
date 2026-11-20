// Package runtime 为 pi 准备可用的 Node.js 运行时。
//
// 桌面端要求 Node.js >= 22。这里优先复用系统 Node；找不到时从 nodejs.org 下载
// 官方归档，校验 SHA-256 后解包到数据目录下的运行时目录，并把可执行文件路径
// 返回给 pi 的启动逻辑。整个流程只依赖标准库，不涉及 cgo。
package runtime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// MinMajor 是 pi 要求的最低 Node.js 主版本。
const MinMajor = 22

// 进度阶段。
const (
	StageChecking    = "checking"
	StageDownloading = "downloading"
	StageVerifying   = "verifying"
	StageExtracting  = "extracting"
	StageReady       = "ready"
	StageFailed      = "failed"
)

const (
	distBase   = "https://nodejs.org/dist"
	indexURL   = distBase + "/index.json"
	maxTarball = 120 << 20 // 120 MiB
	maxIndex   = 8 << 20
	maxShasums = 1 << 20

	// versionTimeout 限制每次 `node --version` 探测，坏掉的运行时不阻塞调用方。
	versionTimeout = 15 * time.Second
)

// httpClient 用于所有 nodejs.org 请求；总超时避免卡住的连接永久挂住启动路径，
// 调用方传入的 ctx 负责及时取消。
var httpClient = &http.Client{Timeout: 10 * time.Minute}

// Progress 描述一次 Ensure 的进度。Stage 取 Stage* 常量，Percent 为 0..100，
// Detail 是直接可显示的中文说明，Stage 为 StageFailed 时 Err 非空。
type Progress struct {
	Stage   string
	Percent int
	Detail  string
	Err     error
}

// InstallDir 返回数据目录下用来存放 Node.js 运行时的目录。
func InstallDir(dataDir string) string {
	if dataDir == "" {
		return ""
	}
	return filepath.Join(dataDir, "runtime", "node")
}

// SystemNode 查找系统 Node.js 并判断主版本是否 >= MinMajor。
//
// 先在 PATH 里找，再用 `$SHELL -lc 'command -v node'` 兜底，这样 nvm、fnm、asdf
// 之类版本管理器装出来的 Node 在 GUI 进程没继承 shell PATH 时也能找到。
// 该函数不返回错误：不可用的情况由 ok == false 表示，path/version 仍会尽量给出。
func SystemNode() (path, version string, ok bool) {
	p, err := exec.LookPath("node")
	if err != nil || p == "" {
		p = nodeFromLoginShell()
	}
	if p == "" {
		return "", "", false
	}
	if abs, absErr := filepath.Abs(p); absErr == nil {
		p = abs
	}
	v, err := Version(p)
	if err != nil {
		return p, "", false
	}
	major, _, _, err := ParseVersion(v)
	if err != nil || major < MinMajor {
		return p, v, false
	}
	return p, v, true
}

// Installed 返回 dir 下已经解包好的最新 Node.js 运行时。
func Installed(dir string) (path, version string, ok bool) {
	if dir == "" {
		return "", "", false
	}
	matches, err := filepath.Glob(filepath.Join(dir, "node-v*"))
	if err != nil {
		return "", "", false
	}
	type candidate struct {
		path                string
		version             string
		major, minor, patch int
	}
	var found []candidate
	for _, m := range matches {
		st, statErr := os.Stat(m)
		if statErr != nil || !st.IsDir() {
			continue
		}
		bin, binErr := binaryIn(m)
		if binErr != nil {
			continue
		}
		v, verr := Version(bin)
		if verr != nil {
			continue
		}
		maj, min, pat, perr := ParseVersion(v)
		if perr != nil || maj < MinMajor {
			continue
		}
		found = append(found, candidate{
			path:    bin,
			version: v,
			major:   maj,
			minor:   min,
			patch:   pat,
		})
	}
	if len(found) == 0 {
		return "", "", false
	}
	sort.Slice(found, func(i, j int) bool {
		a, b := found[i], found[j]
		if a.major != b.major {
			return a.major > b.major
		}
		if a.minor != b.minor {
			return a.minor > b.minor
		}
		return a.patch > b.patch
	})
	return found[0].path, found[0].version, true
}

// Node 返回 pi 可以使用的 Node.js 可执行文件路径。
//
// 这是给 pi 启动逻辑接线的入口：dataDir 为空时退回用户缓存目录。查找顺序与
// Ensure 一致：系统 Node → 已下载的内置运行时 → 现场下载。
func Node(ctx context.Context, dataDir string, onProgress func(Progress)) (string, error) {
	return Ensure(ctx, InstallDir(dataDir), onProgress)
}

// Ensure 返回主版本 >= MinMajor 的 Node.js 可执行文件路径。
//
// 查找顺序：
//  1. SystemNode 找到的系统 Node；
//  2. dir 下已经解包好的 node-v*/bin/node；
//  3. 从 nodejs.org 下载最新的 Node.js 22 发行版并解包。
//
// dir 不存在时自动创建；onProgress 可以为 nil；取消 ctx 会中止下载并清理临时文件。
func Ensure(ctx context.Context, dir string, onProgress func(Progress)) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if dir == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			return "", fmt.Errorf("runtime: 解析缓存目录: %w", err)
		}
		dir = filepath.Join(cache, "pigo", "node")
	}

	last := 0
	send := func(stage string, percent int, detail string) {
		percent = max(0, min(100, percent))
		last = percent
		if onProgress != nil {
			onProgress(Progress{Stage: stage, Percent: percent, Detail: detail})
		}
	}
	failed := func(err error) (string, error) {
		if onProgress != nil {
			onProgress(Progress{Stage: StageFailed, Percent: last, Detail: err.Error(), Err: err})
		}
		return "", err
	}

	send(StageChecking, 0, "正在查找系统 Node.js（需要 "+strconv.Itoa(MinMajor)+"+）")
	if p, v, ok := SystemNode(); ok {
		send(StageReady, 100, "使用系统 Node.js "+v)
		return p, nil
	}

	if p, v, ok := Installed(dir); ok {
		send(StageReady, 100, "使用已下载的 Node.js "+v)
		return p, nil
	}

	if _, ext, err := releaseTarget(goruntime.GOOS, goruntime.GOARCH); err != nil {
		return failed(err)
	} else if ext != ".tar.gz" {
		return failed(fmt.Errorf("runtime: %s/%s 的归档格式 %q 暂不支持", goruntime.GOOS, goruntime.GOARCH, ext))
	}

	send(StageChecking, 2, "正在获取 Node.js 发行版索引")
	index, err := httpGet(ctx, indexURL, maxIndex, nil)
	if err != nil {
		return failed(err)
	}

	tarURL, filename, version, err := LatestReleaseURL(index, goruntime.GOOS, goruntime.GOARCH)
	if err != nil {
		return failed(err)
	}

	send(StageDownloading, 5, "正在下载 "+filename)
	tarball, err := httpGet(ctx, tarURL, maxTarball, func(p int) {
		send(StageDownloading, 5+p*67/100, "正在下载 "+filename)
	})
	if err != nil {
		return failed(err)
	}

	send(StageVerifying, 78, "正在校验 "+filename)
	shasums, err := httpGet(ctx, distBase+"/"+version+"/SHASUMS256.txt", maxShasums, nil)
	if err != nil {
		return failed(err)
	}
	if err := VerifySHA256(tarball, string(shasums), filename); err != nil {
		return failed(err)
	}

	send(StageExtracting, 88, "正在解包 "+filename)
	nodePath, err := installArchive(dir, filename, tarball)
	if err != nil {
		return failed(err)
	}

	v, err := Version(nodePath)
	if err != nil {
		return failed(fmt.Errorf("runtime: 校验新装 Node.js 失败: %w", err))
	}
	major, _, _, err := ParseVersion(v)
	if err != nil || major < MinMajor {
		return failed(fmt.Errorf("runtime: 新装 Node.js %q 低于 %d", v, MinMajor))
	}

	send(StageExtracting, 98, "已安装 Node.js "+v)
	if err := ctx.Err(); err != nil {
		return failed(fmt.Errorf("runtime: 已取消: %w", err))
	}
	send(StageReady, 100, "使用内置 Node.js "+v)
	return nodePath, nil
}

// ParseVersion 解析 Node.js 风格的版本号（"v22.16.0"、"22.16.0"、
// "v22.16.0-rc.1"），返回三个数字段。
func ParseVersion(s string) (major, minor, patch int, err error) {
	orig := s
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "v"), "V")
	if i := strings.IndexAny(s, "-+"); i >= 0 {
		s = s[:i]
	}
	if s == "" {
		return 0, 0, 0, fmt.Errorf("runtime: 非法版本号 %q", orig)
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return 0, 0, 0, fmt.Errorf("runtime: 非法版本号 %q: 需要 major.minor.patch", orig)
	}
	nums := make([]int, 3)
	for i, p := range parts {
		if p == "" || !isDigits(p) {
			return 0, 0, 0, fmt.Errorf("runtime: 非法版本号 %q: 段 %q 不是数字", orig, p)
		}
		n, convErr := strconv.Atoi(p)
		if convErr != nil {
			return 0, 0, 0, fmt.Errorf("runtime: 非法版本号 %q: %w", orig, convErr)
		}
		nums[i] = n
	}
	return nums[0], nums[1], nums[2], nil
}

// LatestReleaseURL 从 nodejs.org 的 index.json 里挑出最新的稳定 Node.js 22
// 发行版，返回下载地址、文件名和版本号（例如 "v22.16.0"）。
func LatestReleaseURL(indexJSON []byte, goos, goarch string) (url, filename, version string, err error) {
	platform, ext, err := releaseTarget(goos, goarch)
	if err != nil {
		return "", "", "", err
	}
	keys, err := fileKeys(goos, goarch)
	if err != nil {
		return "", "", "", err
	}

	var entries []struct {
		Version string   `json:"version"`
		Files   []string `json:"files"`
	}
	if err := json.Unmarshal(indexJSON, &entries); err != nil {
		return "", "", "", fmt.Errorf("runtime: 解析 index.json: %w", err)
	}
	if len(entries) == 0 {
		return "", "", "", fmt.Errorf("runtime: 解析 index.json: 发行版列表为空")
	}

	bestMaj, bestMin, bestPat := -1, -1, -1
	found := false
	for _, e := range entries {
		if !hasAnyFile(e.Files, keys) {
			continue
		}
		if strings.Contains(strings.TrimPrefix(e.Version, "v"), "-") {
			continue // 跳过 v22.0.0-rc.1 之类的预发布版
		}
		maj, min, pat, perr := ParseVersion(e.Version)
		if perr != nil || maj != MinMajor {
			continue
		}
		if !found || min > bestMin || (min == bestMin && pat > bestPat) {
			bestMaj, bestMin, bestPat, found = maj, min, pat, true
		}
	}
	if !found {
		return "", "", "", fmt.Errorf("runtime: index.json 里没有 %s/%s 的 Node.js %d 发行版", goos, goarch, MinMajor)
	}

	version = fmt.Sprintf("v%d.%d.%d", bestMaj, bestMin, bestPat)
	filename = "node-" + version + "-" + platform + ext
	return distBase + "/" + version + "/" + filename, filename, version, nil
}

// VerifySHA256 用 SHASUMS256.txt 风格的清单校验归档：每行是
// "<十六进制摘要>  <文件名>"。
func VerifySHA256(tarball []byte, shasums, filename string) error {
	want := ""
	for _, line := range strings.Split(shasums, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		name := strings.TrimPrefix(fields[1], "*")
		if name == filename {
			want = strings.ToLower(fields[0])
			break
		}
	}
	if want == "" {
		return fmt.Errorf("runtime: SHASUMS256.txt 里没有 %q 的摘要", filename)
	}
	if len(want) != sha256.Size*2 {
		return fmt.Errorf("runtime: %q 的摘要 %q 长度不对", filename, want)
	}
	sum := sha256.Sum256(tarball)
	got := hex.EncodeToString(sum[:])
	if got != want {
		return fmt.Errorf("runtime: %q 校验失败: 得到 %s，期望 %s", filename, got, want)
	}
	return nil
}

// releaseTarget 把 Go 的 GOOS/GOARCH 映射为 nodejs.org 的平台名与归档后缀。
func releaseTarget(goos, goarch string) (platform, ext string, err error) {
	switch goos + "/" + goarch {
	case "darwin/arm64":
		return "darwin-arm64", ".tar.gz", nil
	case "darwin/amd64":
		return "darwin-x64", ".tar.gz", nil
	case "linux/amd64":
		return "linux-x64", ".tar.gz", nil
	case "linux/arm64":
		return "linux-arm64", ".tar.gz", nil
	case "windows/amd64":
		return "win-x64", ".zip", nil
	default:
		return "", "", fmt.Errorf("runtime: 不支持的平台 %s/%s", goos, goarch)
	}
}

// fileKeys 返回 index.json 里能证明某平台存在归档的 "files" 名称。
// nodejs.org 历史上用过 "<platform>-tar" 和裸平台名，macOS 还用过 "osx-*" 别名。
func fileKeys(goos, goarch string) ([]string, error) {
	platform, _, err := releaseTarget(goos, goarch)
	if err != nil {
		return nil, err
	}
	keys := []string{platform + "-tar", platform + "-zip", platform}
	if strings.HasPrefix(platform, "darwin-") {
		alias := "osx-" + strings.TrimPrefix(platform, "darwin-")
		keys = append(keys, alias+"-tar", alias+"-zip", alias)
	}
	return keys, nil
}

func hasAnyFile(files, keys []string) bool {
	for _, f := range files {
		for _, k := range keys {
			if f == k {
				return true
			}
		}
	}
	return false
}

// installArchive 把归档解包到 dir 下的临时目录，再把 node-vX.Y.Z-<platform>
// 整棵树移动到最终位置。
func installArchive(dir, filename string, data []byte) (string, error) {
	base, err := archiveBase(filename)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("runtime: 创建安装目录: %w", err)
	}
	tmp, err := os.MkdirTemp(dir, ".runtime-")
	if err != nil {
		return "", fmt.Errorf("runtime: 创建临时目录: %w", err)
	}
	defer os.RemoveAll(tmp)

	if err := extractTarGz(tmp, bytes.NewReader(data)); err != nil {
		return "", err
	}

	src := filepath.Join(tmp, base)
	if st, statErr := os.Stat(src); statErr != nil || !st.IsDir() {
		return "", fmt.Errorf("runtime: 归档里没有 %q", base)
	}

	dest := filepath.Join(dir, base)
	if err := os.RemoveAll(dest); err != nil {
		return "", fmt.Errorf("runtime: 替换 %q: %w", base, err)
	}
	if err := os.Rename(src, dest); err != nil {
		return "", fmt.Errorf("runtime: 移动 %q 到安装位置: %w", base, err)
	}
	return binaryIn(dest)
}

// binaryIn 在解包后的发行版里找 node 可执行文件。
func binaryIn(dir string) (string, error) {
	for _, rel := range []string{"bin/node", "node.exe"} {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", fmt.Errorf("runtime: %q 里没有 node 可执行文件", dir)
}

// Version 运行 "<bin> --version" 并返回去掉首尾空白的版本号。
func Version(bin string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), versionTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "--version").Output()
	if err != nil {
		return "", fmt.Errorf("runtime: 执行 %s --version: %w", bin, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// nodeFromLoginShell 询问用户的登录 shell node 在哪里。
func nodeFromLoginShell() string {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	ctx, cancel := context.WithTimeout(context.Background(), versionTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, shell, "-lc", "command -v node").Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if st, statErr := os.Stat(line); statErr == nil && !st.IsDir() {
			return line
		}
	}
	return ""
}

// httpGet 把 url 读进内存；服务器给了 Content-Length 时通过 onPct 回报百分比。
// 超过 max 的响应直接拒绝，避免把整包读进内存。
func httpGet(ctx context.Context, url string, max int64, onPct func(int)) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("runtime: 构造请求 %s: %w", url, err)
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("runtime: GET %s: %w", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("runtime: GET %s: 状态码 %s", url, resp.Status)
	}
	if resp.ContentLength > max {
		return nil, fmt.Errorf("runtime: GET %s: 响应过大（%d 字节）", url, resp.ContentLength)
	}

	var body io.Reader = ctxReader{ctx: ctx, r: resp.Body}
	if onPct != nil && resp.ContentLength > 0 {
		body = &progressReader{r: body, total: resp.ContentLength, fn: onPct}
	}

	var buf bytes.Buffer
	n, err := io.Copy(&buf, io.LimitReader(body, max+1))
	if err != nil {
		return nil, fmt.Errorf("runtime: GET %s: %w", url, err)
	}
	if n > max {
		return nil, fmt.Errorf("runtime: GET %s: 响应超过 %d 字节", url, max)
	}
	return buf.Bytes(), nil
}

// ctxReader 在 ctx 结束后立刻中止正在进行的读取。
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// progressReader 按总长度回报读取进度。
type progressReader struct {
	r     io.Reader
	total int64
	read  int64
	last  int
	fn    func(int)
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	p.read += int64(n)
	if p.total > 0 {
		pct := int(p.read * 100 / p.total)
		if pct > 100 {
			pct = 100
		}
		if pct != p.last {
			p.last = pct
			p.fn(pct)
		}
	}
	return n, err
}

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}
