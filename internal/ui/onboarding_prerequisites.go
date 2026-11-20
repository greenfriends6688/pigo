package pigoui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"pigo/internal/datadir"
	"pigo/internal/providers/loginenv"
	piruntime "pigo/internal/runtime"
)

// 新手引导的「准备运行环境」步骤：检查 Node.js 与 pi，缺什么补什么。
// 这里的所有探测与下载都必须在 goroutine 里完成，渲染函数只读状态。

const (
	piInstallCommand = "npm install -g @earendil-works/pi-coding-agent"
	piDocsURL        = "https://github.com/earendil-works/pi"
)

var onboardingLookPath = loginenv.LookPath

func probeOnboardingPrerequisites() (nodeOK, npmOK bool) {
	_, nodeErr := onboardingLookPath("node")
	_, npmErr := onboardingLookPath("npm")
	return nodeErr == nil, npmErr == nil
}

func onboardingNeedsNode(providerID string) bool {
	switch providerID {
	case "claude", "codex", "pi":
		return true
	case "pigo":
		return false
	default:
		return false
	}
}

// prereqPhase 是前置检查的当前阶段。
type prereqPhase int

const (
	prereqIdle prereqPhase = iota
	prereqChecking
	prereqInstalling
	prereqReady
	prereqFailed
)

// prereqState 保存前置检查步骤的状态；用 gen 丢弃过期的探测结果。
type prereqState struct {
	mu          sync.Mutex
	gen         uint64
	phase       prereqPhase
	nodePath    string
	nodeVersion string
	nodeSource  string
	piPath      string
	piVersion   string
	bundled     string
	useBundled  bool
	percent     int
	detail      string
	cancel      context.CancelFunc
}

var prereqStates = struct {
	sync.Mutex
	states map[*chatState]*prereqState
}{states: make(map[*chatState]*prereqState)}

// prerequisites 返回该窗口的前置检查状态，没有时创建。
func prerequisites(s *chatState) *prereqState {
	prereqStates.Lock()
	defer prereqStates.Unlock()
	if prereqStates.states[s] == nil {
		prereqStates.states[s] = &prereqState{}
	}
	return prereqStates.states[s]
}

// prerequisitesDataDir 返回运行时安装所用的数据目录；只在后台调用。
func prerequisitesDataDir() string {
	return datadir.Resolve("", false)
}

// prerequisitesRefresh 在后台重新检查 Node.js、pi 与内置运行时。
func prerequisitesRefresh(s *chatState) {
	if s == nil {
		return
	}
	st := prerequisites(s)
	st.mu.Lock()
	if st.phase == prereqInstalling {
		// 下载过程中不重新探测，避免和正在解包的目录互相覆盖。
		st.mu.Unlock()
		return
	}
	st.gen++
	gen := st.gen
	st.phase = prereqChecking
	st.percent = 0
	st.detail = ""
	st.mu.Unlock()
	s.invalidate()
	go func() {
		installDir := piruntime.InstallDir(prerequisitesDataDir())
		nodePath, nodeVersion, nodeSource := "", "", ""
		if p, v, ok := piruntime.SystemNode(); ok {
			nodePath, nodeVersion, nodeSource = p, v, "系统"
		} else if p, v, ok := piruntime.Installed(installDir); ok {
			nodePath, nodeVersion, nodeSource = p, v, "内置"
		}
		piPath, piVersion := probePiBinary()
		bundled := bundledPiEntry()
		st.mu.Lock()
		if st.gen == gen {
			st.nodePath, st.nodeVersion, st.nodeSource = nodePath, nodeVersion, nodeSource
			st.piPath, st.piVersion = piPath, piVersion
			st.bundled = bundled
			if st.useBundled && bundled == "" {
				st.useBundled = false
			}
			st.phase = prereqReady
		}
		st.mu.Unlock()
		s.invalidate()
	}()
}

// probePiBinary 在登录 shell 的 PATH 里找 pi 并读出版本；只在后台调用。
func probePiBinary() (path, version string) {
	p, err := onboardingLookPath("pi")
	if err != nil || p == "" {
		return "", ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, p, "--version").Output()
	if err != nil {
		return p, ""
	}
	v := strings.TrimSpace(string(out))
	if i := strings.IndexByte(v, '\n'); i >= 0 {
		v = strings.TrimSpace(v[:i])
	}
	return p, v
}

// bundledPiEntry 返回打包进 app 的 pi RPC 入口；找不到时返回空串。
// 只在后台 goroutine 或点击回调里调用：会访问文件系统。
func bundledPiEntry() string {
	var dirs []string
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		dirs = append(dirs,
			filepath.Join(dir, "rpc"),
			filepath.Join(dir, "resources", "rpc"))
		if filepath.Base(dir) == "MacOS" && filepath.Base(filepath.Dir(dir)) == "Contents" {
			dirs = append(dirs, filepath.Join(filepath.Dir(dir), "Resources", "rpc"))
		}
	}
	if wd, err := os.Getwd(); err == nil {
		dirs = append(dirs, filepath.Join(wd, "resources", "rpc"))
	}
	for _, dir := range dirs {
		p := filepath.Join(dir, "rpc-entry.js")
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

// prerequisitesInstallNode 在后台下载并解包 Node.js，进度写回状态。
func prerequisitesInstallNode(s *chatState) {
	if s == nil {
		return
	}
	st := prerequisites(s)
	st.mu.Lock()
	if st.phase == prereqInstalling {
		st.mu.Unlock()
		return
	}
	st.gen++
	gen := st.gen
	st.phase = prereqInstalling
	st.percent = 0
	st.detail = "准备下载 Node.js"
	oldCancel := st.cancel
	st.mu.Unlock()
	if oldCancel != nil {
		oldCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	st.mu.Lock()
	st.cancel = cancel
	st.mu.Unlock()
	s.invalidate()

	go func() {
		defer cancel()
		path, err := piruntime.Node(ctx, prerequisitesDataDir(), func(p piruntime.Progress) {
			st.mu.Lock()
			changed := st.gen == gen && (st.percent != p.Percent || st.detail != p.Detail)
			if st.gen == gen {
				st.percent, st.detail = p.Percent, p.Detail
			}
			st.mu.Unlock()
			if changed {
				s.invalidate()
			}
		})
		st.mu.Lock()
		if st.gen == gen {
			if err != nil {
				st.phase = prereqFailed
				st.detail = err.Error()
			} else {
				st.phase = prereqReady
				st.nodePath, st.nodeSource, st.detail = path, "内置", ""
				st.nodeVersion, _ = piruntime.Version(path)
			}
		}
		st.mu.Unlock()
		s.invalidate()
	}()
}

// prerequisitesUseBundled 选中打包进 app 的 pi 运行时。
func prerequisitesUseBundled(s *chatState) {
	st := prerequisites(s)
	st.mu.Lock()
	bundled := st.bundled
	st.useBundled = bundled != ""
	st.mu.Unlock()
	if bundled == "" {
		s.setToast("没有找到内置 pi 运行时")
		return
	}
	s.setToast("已选择内置 pi 运行时")
	s.invalidate()
}

// renderOnboardingPrerequisites 渲染「准备运行环境」步骤。
func renderOnboardingPrerequisites(c *ui.Context, s *chatState) {
	st := prerequisites(s)
	st.mu.Lock()
	phase := st.phase
	nodePath, nodeVersion, nodeSource := st.nodePath, st.nodeVersion, st.nodeSource
	piPath, piVersion := st.piPath, st.piVersion
	bundled, useBundled := st.bundled, st.useBundled
	percent, detail := st.percent, st.detail
	st.mu.Unlock()

	checking := phase == prereqIdle || phase == prereqChecking
	installing := phase == prereqInstalling

	ui.Text(c, "pi 由 Node.js 运行。装好 Node.js 22+ 和 pi 就能开始，也可以使用随 app 打包的内置 pi 运行时。").
		MaxLines(3).FontSize(uiFont(TypeFootnote)).TextColor(ThemeSecondaryText(c))

	// Node.js 一行。
	ui.Column(c.Key("onboarding-prereq-node")).FillWidth().Gap(Space1).Padding(Space3).
		Radius(RadiusMD).Background(ThemeSurfaceCard(c)).Children(func() {
		ui.Row(c).FillWidth().Gap(Space3).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "Node.js").FontSize(uiFont(TypeBody)).Grow(1)
			label, tone := "未安装", ToneWarning
			if nodePath != "" {
				label, tone = "已就绪", ToneSuccess
			} else if checking {
				label, tone = "检查中", ToneNeutral
			} else if installing {
				label, tone = "安装中", ToneAccent
			}
			onboardingBadge(c, "onboarding-prereq-node-status", label, tone)
			if nodePath == "" && !checking && !installing {
				Button(c, ButtonOpts{Key: "onboarding-prereq-node-install", Text: "下载 Node 22", Variant: ButtonSecondary, Size: ControlSM, OnClick: func() { prerequisitesInstallNode(s) }})
			}
		})
		if nodePath != "" {
			ui.Text(c, nodeSource+" Node "+nodeVersion).SingleLine().
				FontSize(uiFont(TypeCaption)).TextColor(ThemeSecondaryText(c))
			ui.Text(c, nodePath).SingleLine().Font("monospace").
				FontSize(uiFont(TypeCaption)).TextColor(ThemeSecondaryText(c))
		}
		if installing {
			ui.Text(c, detail).MaxLines(2).FontSize(uiFont(TypeCaption)).TextColor(ThemeSecondaryText(c))
			ui.Text(c, strconv.Itoa(percent)+"%").FontSize(uiFont(TypeCaption)).TextColor(ThemeAccent(c))
		}
	})

	// pi 一行。
	ui.Column(c.Key("onboarding-prereq-pi")).FillWidth().Gap(Space1).Padding(Space3).
		Radius(RadiusMD).Background(ThemeSurfaceCard(c)).Children(func() {
		ui.Row(c).FillWidth().Gap(Space3).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "pi").FontSize(uiFont(TypeBody)).Grow(1)
			label, tone := "未安装", ToneWarning
			switch {
			case useBundled && bundled != "":
				label, tone = "内置运行时", ToneSuccess
			case piPath != "":
				label, tone = "已安装", ToneSuccess
			case checking:
				label, tone = "检查中", ToneNeutral
			}
			onboardingBadge(c, "onboarding-prereq-pi-status", label, tone)
		})
		if piPath != "" && !useBundled {
			text := "pi"
			if piVersion != "" {
				text += " " + piVersion
			}
			ui.Text(c, text).SingleLine().FontSize(uiFont(TypeCaption)).TextColor(ThemeSecondaryText(c))
			ui.Text(c, piPath).SingleLine().Font("monospace").
				FontSize(uiFont(TypeCaption)).TextColor(ThemeSecondaryText(c))
		}
		if useBundled && bundled != "" {
			ui.Text(c, "内置运行时："+bundled).SingleLine().Font("monospace").
				FontSize(uiFont(TypeCaption)).TextColor(ThemeSecondaryText(c))
		}
		ui.Row(c).FillWidth().Gap(Space2).Children(func() {
			Button(c, ButtonOpts{Key: "onboarding-prereq-copy", Text: "复制安装命令", Variant: ButtonSecondary, Size: ControlSM, OnClick: func() {
				c.WriteClipboard(piInstallCommand)
				s.setToast("已复制安装命令")
			}})
			Button(c, ButtonOpts{Key: "onboarding-prereq-bundled", Text: "用内置运行时", Variant: ButtonSecondary, Size: ControlSM, Disabled: bundled == "" || nodePath == "" || useBundled, OnClick: func() { prerequisitesUseBundled(s) }})
			Button(c, ButtonOpts{Key: "onboarding-prereq-docs", Text: "打开文档", Variant: ButtonGhost, Size: ControlSM, OnClick: func() { c.OpenURL(piDocsURL) }})
		})
	})

	if phase == prereqFailed && detail != "" {
		ui.Text(c, detail).MaxLines(3).FontSize(uiFont(TypeCaption)).TextColor(ThemeDanger(c))
	}
}
