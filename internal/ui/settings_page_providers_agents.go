package pigoui

// 本文件是「模型与供应商」页的智能体区：产品只支持 pi 一个智能体，
// 这里只展示 pi 的可执行文件路径、安装状态、版本、登录态，以及检测/重新检测入口。

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"pigo/internal/config"
	"pigo/internal/i18n"
)

// providerRowsState 保存智能体区的运行时状态：最近一次检测到的安装状态、版本、登录态与额度。
type providerRowsState struct {
	currentProvider     string
	currentProviderKind string
	loaded              bool
	loading             bool
	recheckOnFocus      bool
	available           map[string]bool
	versions            map[string]ProviderVersionInfo
	login               map[string]string
	versionErr          map[string]string
	updateBusy          map[string]bool
	updateMsg           map[string]string
	quota               map[string][]ProviderQuotaWindow
	quotaErr            map[string]string
	account             map[string]ProviderAccountInfo
	// loadErr 是最近一次检测失败的原因；失败时保留上一次的结果。
	loadErr string

	// settings 是 ProviderSettings 的结果，按 ID 索引。
	settings map[string]ProviderSetting
	cliIDs   []string
	credits  map[string]ProviderCredits
	binDraft map[string]string
	saveErr  map[string]string
	saving   map[string]bool
	savedAt  map[string]time.Time
	// visionDraft 是 pi「视觉模型」输入框草稿。
	visionDraft map[string]string

	// showUninstalled 保留字段以兼容旧快照结构。
	showUninstalled bool
}

// providerLoginStateReader 是 Provider 登录态的可选能力：Client 接口不强制要求，
// 实现方（*app.Client）提供后智能体行才展示登录态；方法会读本机配置，只能在后台 goroutine 里调用。
type providerLoginStateReader interface {
	ProviderLoginState(ctx context.Context, provider string) string
}

// Provider 登录态的取值；CLI 型 Provider 已安装时据此在摘要里追加「已登录」/「未登录」。
const (
	ProviderLoginStateLoggedIn    = "logged_in"
	ProviderLoginStateLoggedOut   = "logged_out"
	ProviderLoginStateUnknown     = "unknown"
	ProviderLoginStateNotRequired = "not_required"
)

// providerRowsLoadTimeout 是单次检测的上限：超时后放弃等待并允许重新进入页面重试。
const providerRowsLoadTimeout = 15 * time.Second

// providerDisplayName 返回 provider 的展示名；产品只支持 pi。
func providerDisplayName(id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "pi":
		return "Pi"
	case "memory":
		return "Memory"
	case "":
		return ""
	default:
		return id
	}
}

// providerRowName 返回智能体行的名称。
func providerRowName(st *SettingsState, id string) string { return providerDisplayName(id) }

// loadProviderRows 在后台检测 pi 的安装状态、版本与登录态；重复调用只保留一次检测。
func (st *SettingsState) loadProviderRows() {
	st.mu.Lock()
	if st.providerRows.loading {
		st.mu.Unlock()
		return
	}
	st.providerRows.loading = true
	st.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), providerRowsLoadTimeout)
		defer cancel()

		var client Client
		if st.chat != nil {
			client = st.chat.client
		}
		if client == nil {
			st.mu.Lock()
			st.providerRows.loading = false
			st.providerRows.loadErr = "客户端未就绪"
			st.mu.Unlock()
			st.invalidate()
			return
		}

		settings, settingsErr := client.ProviderSettings(ctx)

		installed := false
		version := ProviderVersionInfo{Provider: "pi"}
		versionErr := ""
		if info, err := client.ProviderVersion(ctx, "pi"); err != nil {
			versionErr = err.Error()
		} else {
			version = info
			installed = true
		}

		login := ""
		if reader, ok := client.(providerLoginStateReader); ok {
			login = reader.ProviderLoginState(ctx, "pi")
		}

		var quota []ProviderQuotaWindow
		quotaErr := ""
		if windows, err := client.ProviderQuota(ctx, "pi"); err != nil {
			quotaErr = err.Error()
		} else {
			quota = windows
		}

		st.mu.Lock()
		rows := &st.providerRows
		rows.loading = false
		rows.loaded = true
		rows.loadErr = ""
		if settingsErr != nil {
			rows.loadErr = settingsErr.Error()
		}
		rows.settings = make(map[string]ProviderSetting, len(settings))
		rows.cliIDs = rows.cliIDs[:0]
		for _, s := range settings {
			rows.settings[s.ID] = s
			rows.cliIDs = append(rows.cliIDs, s.ID)
		}
		sort.Strings(rows.cliIDs)
		if rows.available == nil {
			rows.available = make(map[string]bool, 1)
		}
		rows.available["pi"] = installed
		if rows.versions == nil {
			rows.versions = make(map[string]ProviderVersionInfo, 1)
		}
		rows.versions["pi"] = version
		if rows.versionErr == nil {
			rows.versionErr = make(map[string]string, 1)
		}
		if versionErr != "" {
			rows.versionErr["pi"] = versionErr
		} else {
			delete(rows.versionErr, "pi")
		}
		if rows.login == nil {
			rows.login = make(map[string]string, 1)
		}
		rows.login["pi"] = login
		if rows.quota == nil {
			rows.quota = make(map[string][]ProviderQuotaWindow, 1)
		}
		rows.quota["pi"] = quota
		if rows.quotaErr == nil {
			rows.quotaErr = make(map[string]string, 1)
		}
		if quotaErr != "" {
			rows.quotaErr["pi"] = quotaErr
		} else {
			delete(rows.quotaErr, "pi")
		}
		st.mu.Unlock()
		st.invalidate()
	}()
}

// recheckProvider 立即重新检测 pi 的安装状态与登录态。
func (st *SettingsState) recheckProvider() {
	st.mu.Lock()
	if st.providerRows.loading {
		st.mu.Unlock()
		return
	}
	st.providerRows.loaded = false
	st.mu.Unlock()
	st.loadProviderRows()
}

// renderProvidersCard 渲染智能体区：单个 Pi 卡片，含路径、版本、安装状态与登录态。
func renderProvidersCard(c *ui.Context, st *SettingsState, lib *modelsLibraryView) {
	st.mu.Lock()
	loaded := st.providerRows.loaded
	loading := st.providerRows.loading
	loadErr := st.providerRows.loadErr
	st.mu.Unlock()
	if !loaded && !loading {
		st.loadProviderRows()
	}

	// 开关与路径等配置行交给设置框架统一渲染，保持与其它页一致的交互与落盘方式。
	renderSettingsTreeSetting(c, st, setting{
		ID:      "row-pi-enabled",
		Title:   "Pi",
		Aliases: []string{"pi", "智能体", i18n.T("agentsCodemodeOn")},
		Control: toggle(val(func(cfg *config.Config) *bool { return &cfg.Providers.Pi.Enabled }, true)),
	})
	renderSettingsDivider(c, "div-provider-pi-bin")
	renderSettingsTreeSetting(c, st, setting{
		ID:      "row-pi-bin",
		Title:   "可执行文件路径",
		Aliases: []string{"bin", i18n.T("skillsScopePath"), "pi 路径"},
		Control: text(val(func(cfg *config.Config) *string { return &cfg.Providers.Pi.Bin }, ""), "pi"),
	})
	renderSettingsDivider(c, "div-provider-pi-status")
	renderPiStatusRow(c, st)
	renderSettingsDivider(c, "div-provider-pi-login")
	renderPiLoginRow(c, st)
	renderSettingsDivider(c, "div-provider-pi-cache")
	renderSettingsTreeSetting(c, st, setting{
		ID:      "row-pi-cache-long",
		Title:   "长缓存",
		Aliases: []string{"cache", "缓存", "长缓存"},
		Control: toggle(val(func(cfg *config.Config) *bool { return &cfg.Providers.Pi.PiCacheLong }, false)),
	})
	renderSettingsDivider(c, "div-provider-pi-vision")
	renderSettingsTreeSetting(c, st, setting{
		ID:      "row-pi-vision",
		Title:   "视觉模型",
		Aliases: []string{"vision", "图像", "视觉"},
		Control: text(val(func(cfg *config.Config) *string { return &cfg.Providers.Pi.PiVisionModel }, ""), "provider/model"),
	})

	if loadErr != "" {
		ui.Text(c, loadErr).FontSize(uiFont(TypeFootnote)).TextColor(ThemeDanger(c)).Margin(Space2, settingsRowPadX)
	}
}

// renderPiStatusRow 画安装状态与版本，并提供「检测」按钮。
func renderPiStatusRow(c *ui.Context, st *SettingsState) {
	st.mu.Lock()
	available := st.providerRows.available["pi"]
	version := st.providerRows.versions["pi"]
	versionErr := st.providerRows.versionErr["pi"]
	loading := st.providerRows.loading
	st.mu.Unlock()

	renderStackedSettingRow(c, "row-pi-status", "安装状态", func() {
		ui.Column(c.Key("pi-status-body")).Gap(Space1).Children(func() {
			if loading && version.Installed == "" {
				settingStatus(c, "pi-status-loading", "检测中")
			} else if available && version.Installed != "" {
				settingStatus(c, "pi-status-version", "已安装 · "+version.Installed)
			} else if available {
				settingStatus(c, "pi-status-installed", i18n.T("i18nInstalled"))
			} else {
				settingStatus(c, "pi-status-missing", i18n.T("onboarding.notInstalled"))
			}
			if version.ExecutablePath != "" {
				settingStatus(c, "pi-status-path", version.ExecutablePath)
			} else if versionErr != "" {
				settingStatus(c, "pi-status-err", versionErr)
			}
			renderPiRecheckButton(c, st, "btn-pi-recheck", "检测")
		})
	})
}

// renderPiLoginRow 画 pi 的登录态，并提供「重新检测」按钮。
func renderPiLoginRow(c *ui.Context, st *SettingsState) {
	st.mu.Lock()
	login := st.providerRows.login["pi"]
	loading := st.providerRows.loading
	st.mu.Unlock()

	renderStackedSettingRow(c, "row-pi-login", "登录状态", func() {
		ui.Column(c.Key("pi-login-body")).Gap(Space1).Children(func() {
			switch {
			case loading && login == "":
				settingStatus(c, "pi-login-loading", "检测中")
			case login == "":
				settingStatus(c, "pi-login-unknown", i18n.T("i18nUnknown"))
			default:
				settingStatus(c, "pi-login-state", login)
			}
			renderPiRecheckButton(c, st, "btn-pi-login-recheck", i18n.T("onboarding.redetect"))
		})
	})
}

// renderPiRecheckButton 画一个次要按钮，点击后重新检测 pi。
func renderPiRecheckButton(c *ui.Context, st *SettingsState, key, label string) {
	btn := ui.ButtonBase(c.Key(key)).
		Label(label).
		Radius(RadiusSM).
		Padding(settingsPillPadX, Space4).
		Background(ThemeHover(c))
	if btn.Hovered() {
		btn.Background(ThemeOverlay(c, 0.15))
	}
	if btn.Clicked() {
		st.recheckProvider()
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(uiFont(TypeBody)).TextColor(ThemeAccent(c))
	})
}

// providerStatusFor 返回智能体行的状态摘要。
func providerStatusFor(st *SettingsState, id string) providerListEntry {
	st.mu.Lock()
	loading := st.providerRows.loading
	available := st.providerRows.available[id]
	version := st.providerRows.versions[id]
	st.mu.Unlock()

	status := "检测中"
	ready := false
	if !loading {
		if available {
			status = i18n.T("i18nInstalled")
			ready = true
			if version.Installed != "" {
				status += " · " + version.Installed
			}
		} else {
			status = i18n.T("onboarding.notInstalled")
		}
	}
	return providerListEntry{Kind: "cli", ID: id, Name: providerDisplayName(id), Status: status, Enabled: available, Locked: false, CanToggle: false, ready: ready}
}

// providerListEntry 是智能体列表项。ready 只在本包内用于状态渲染。
type providerListEntry struct {
	Kind, ID, Name, Status     string
	Enabled, Locked, CanToggle bool
	Toggle                     func(enabled bool)
	ready                      bool
}

// renderProviderRowIcon 画供应商图标（次级色）。
func renderProviderRowIcon(c *ui.Context, id string, size float32) {
	renderProviderIconColor(c, id, size, ThemeSecondaryText(c))
}

// magpieModelFamily 从模型 ID 推导展示用系列名：去掉路由前缀后按开头的字母识别，
// 识别不了的归入「其他」。
func magpieModelFamily(id string) string {
	rest := strings.TrimSpace(id)
	if i := strings.Index(rest, "/"); i >= 0 {
		rest = rest[i+1:]
	}
	lower := strings.ToLower(rest)
	known := []struct {
		prefix string
		title  string
	}{
		{"claude", "Claude"},
		{"gpt", "GPT"},
		{"glm", "GLM"},
		{"gemini", "Gemini"},
		{"deepseek", "DeepSeek"},
		{"qwen", "Qwen"},
		{"mimo", "MiMo"},
		{"kimi", "Kimi"},
		{"grok", "Grok"},
	}
	for _, k := range known {
		if strings.HasPrefix(lower, k.prefix) {
			return k.title
		}
	}
	return "其他"
}

// magpieModelFamilyRank 返回系列标题的排序权重：Claude 在前，其他在最后。
func magpieModelFamilyRank(title string) int {
	switch title {
	case "Claude":
		return 0
	case "其他":
		return 2
	}
	return 1
}

// magpieAddModelPin 把模型加入「你的模型」，只保留通用行为：产品不再有 Magpie 端点。
func magpieAddModelPin(st *SettingsState, ps *modelsPageState, client Client, pin ModelPin) {
	if client == nil || ps == nil || !ps.canEdit() || !canAddModel(ps.pins, ps.limit, pin) {
		return
	}
	ps.changePin(st, client, pin, true, nil)
}

// magpieModelSource 返回模型来自哪个 Magpie 端点；产品只支持 pi，永远没有端点来源。
func magpieModelSource(st *SettingsState, agent, modelID string) (endpointID string, ok bool) {
	return "", false
}
