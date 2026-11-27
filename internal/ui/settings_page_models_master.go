package pigoui

// 模型与供应商的「主从」面板，移植自 pigo-mygo 的 ui_models_page.go：
// 左侧是 pi 的 provider 列表，右侧是该 provider 的 API Key 与模型开关；
// 「添加 Provider」「添加模型」和编辑表单直接读写 ~/.pi/agent/models.json。

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"pigo/internal/models"
)

// piModelForm 是模型编辑弹窗的表单字段。
type piModelForm struct {
	Open, Add                                  bool
	Provider, OriginalID                       string
	ID, Name, BaseURL, API                     string
	Context, MaxTokens                         string
	Reasoning, ImageInput                      bool
	CostInput, CostOutput, CostRead, CostWrite string
	Error                                      string
}

// piModelsMaster 是主从面板的 UI 状态；除后台回调外只在 UI 线程读写。
type piModelsMaster struct {
	loaded    bool
	providers []models.Provider
	inModels  map[string]bool
	patterns  []string
	selected  string
	keyDraft  string
	err       string
	notice    string
	// 弹层
	catalogOpen   bool
	catalogQuery  string
	modelListOpen bool
	form          piModelForm
	// 由渲染帧注入，后台回调完成后请求重绘。
	st         *SettingsState
	invalidate func()
}

func newPiModelsMaster() piModelsMaster {
	return piModelsMaster{inModels: map[string]bool{}}
}

// masterSelected 返回当前选中的 provider，找不到时退回第一个。
func masterSelected(m *piModelsMaster) *models.Provider {
	if m == nil || len(m.providers) == 0 {
		return nil
	}
	for i := range m.providers {
		if m.providers[i].ID == m.selected {
			return &m.providers[i]
		}
	}
	return &m.providers[0]
}

// masterAllRefs 给 enabledModels 的收窄操作用：所有可选的 provider/model 引用。
func masterAllRefs(m *piModelsMaster) []string {
	var out []string
	if m == nil {
		return out
	}
	for _, p := range m.providers {
		for _, model := range p.Models {
			out = append(out, p.ID+"/"+model.ID)
		}
	}
	return out
}

// masterLoad 在后台读取 pi 的两份配置；providers 是 pigo 后端已解析的 pi 目录，
// 用来把 pi 登录自带但 models.json 里没有的 provider 也列出来。
func (ps *modelsPageState) masterLoad(st *SettingsState, providers []ProviderInfo) {
	if ps.master.loaded || ps.pinBusy(ModelPin{Provider: "pi-models", ModelID: piModelsMasterLoadKey}) {
		return
	}
	ps.runOperation(st, piModelsMasterLoadKey, func(ctx context.Context) func() {
		root, err := models.ReadModels()
		if err != nil {
			return func() { ps.master.err = err.Error(); ps.master.loaded = true }
		}
		settings, err := models.ReadSettings()
		if err != nil {
			return func() { ps.master.err = err.Error(); ps.master.loaded = true }
		}
		all := models.Providers(root)
		inModels := make(map[string]bool, len(all))
		for _, p := range all {
			inModels[p.ID] = true
		}
		// pi 自己的目录按上游 provider 分组补进来（read-only）。
		byID := make(map[string]int, len(all))
		for i := range all {
			byID[all[i].ID] = i
		}
		for _, p := range providers {
			if p.ID != "pi" {
				continue
			}
			for _, m := range p.Models {
				upstream := strings.TrimSpace(m.Detail)
				if upstream == "" {
					continue
				}
				idx, ok := byID[upstream]
				if !ok {
					all = append(all, models.Provider{ID: upstream, Name: upstream, HasOAuth: true})
					idx = len(all) - 1
					byID[upstream] = idx
				}
				exists := false
				for _, old := range all[idx].Models {
					if old.ID == m.ID {
						exists = true
						break
					}
				}
				if !exists {
					all[idx].Models = append(all[idx].Models, models.Model{
						ID: m.ID, Name: m.Name, ContextWindow: int(m.ContextLimit),
						Reasoning: len(m.Efforts) > 0,
					})
				}
			}
		}
		patterns := models.ReadEnabled(settings)
		return func() {
			ps.master.loaded = true
			ps.master.err = ""
			ps.master.providers = all
			ps.master.inModels = inModels
			ps.master.patterns = patterns
			if masterSelected(&ps.master) == nil {
				ps.master.selected = ""
			}
		}
	})
}

const piModelsMasterLoadKey = "pi-models-master-load"

// masterWrite 把一次配置写入放到后台：read 返回要写的文件与回调。
func (ps *modelsPageState) masterWrite(st *SettingsState, key string, write func() error) {
	if st == nil {
		st = ps.master.st
	}
	if st == nil {
		return
	}
	ps.runOperation(st, key, func(ctx context.Context) func() {
		err := write()
		if err != nil {
			return func() { ps.master.err = err.Error() }
		}
		root, rerr := models.ReadModels()
		settings, serr := models.ReadSettings()
		return func() {
			if rerr != nil {
				ps.master.err = rerr.Error()
				return
			}
			ps.master.err = ""
			ps.master.notice = "已保存"
			all := models.Providers(root)
			inModels := map[string]bool{}
			for _, p := range all {
				inModels[p.ID] = true
			}
			// 保留 pi 登录自带的 provider：重新读盘后它们不在 models.json 里。
			for _, old := range ps.master.providers {
				if inModels[old.ID] {
					continue
				}
				all = append(all, old)
			}
			ps.master.providers = all
			ps.master.inModels = inModels
			if serr == nil {
				ps.master.patterns = models.ReadEnabled(settings)
			}
		}
	})
}

// renderPiModelsMaster 画「模型与供应商」的主从面板。
func renderPiModelsMaster(c *ui.Context, st *SettingsState, ps *modelsPageState, providers []ProviderInfo) {
	ps.masterLoad(st, providers)
	m := &ps.master
	m.st, m.invalidate = st, st.invalidate
	ui.Column(c.Key("pi-models-master")).FillWidth().Gap(Space3).Children(func() {
		ui.Text(c, "提供商与模型").
			FontSize(uiFont(TypeFootnote)).FontWeight(600).
			TextColor(ThemeSecondaryText(c))
		if m.err != "" {
			ui.Text(c, "错误："+m.err).FontSize(uiFont(TypeFootnote)).TextColor(ThemeDanger(c))
		}
		if !m.loaded {
			ui.Text(c, "正在读取 pi 的模型配置…").FontSize(uiFont(TypeFootnote)).TextColor(ThemeSecondaryText(c))
			return
		}

		panel := ui.Row(c.Key("pi-models-master-row")).
			Height(430).MinWidth(0).Radius(RadiusMD).
			Border(Hairline, ThemeBorder(c)).Clip().
			AlignItems(ui.Stretch)
		panel.Children(func() {
			renderPiProviderList(c, st, ps, m)
			ui.Box(c.Key("pi-models-divider")).Width(1).FillHeight().Background(ThemeBorder(c))
			ui.Box(c.Key("pi-models-detail")).Grow(1).Shrink(1).MinWidth(0).MinHeight(0).Children(func() {
				renderPiProviderDetail(c, st, ps, m)
			})
		})

		ui.Row(c.Key("pi-models-data")).Gap(Space2).AlignItems(ui.Center).Children(func() {
			Button(c, ButtonOpts{Key: "pi-models-open-dir", Text: "打开数据目录", Size: ControlXS, Variant: ButtonGhost,
				OnClick: func() { openDirectoryPath(models.AgentDir()) }})
			ui.Text(c, models.AgentDir()).FontSize(uiFont(TypeCaption)).TextColor(ThemeTertiaryText(c))
		})
	})

	renderPiCatalogDialog(c, ps, m)
	renderPiModelFormDialog(c, ps, m)
}

// renderPiProviderList 左侧 provider 列表与「添加 Provider」。
func renderPiProviderList(c *ui.Context, st *SettingsState, ps *modelsPageState, m *piModelsMaster) {
	ui.Column(c.Key("pi-provider-list")).
		Width(210).Shrink(0).MinHeight(0).Padding(Space2).Gap(Space2).
		Children(func() {
			ui.Scroll(c.Key("pi-provider-scroll")).Grow(1).MinHeight(0).Children(func() {
				if len(m.providers) == 0 {
					ui.Text(c, "models.json 里还没有提供商").FontSize(uiFont(TypeFootnote)).
						TextColor(ThemeSecondaryText(c)).MaxLines(2).Padding(Space2, Space1)
					return
				}
				ui.Column(c.Key("pi-provider-rows")).Gap(Space1).Children(func() {
					for _, p := range m.providers {
						provider := p
						on := provider.ID == m.selected || (m.selected == "" && provider.ID == m.providers[0].ID)
						row := ui.Row(c.Key("pi-provider-row-"+provider.ID)).
							FillWidth().MinWidth(0).Gap(Space2).AlignItems(ui.Center).
							Padding(Space2, Space2).Radius(RadiusSM).
							Label("选择提供商 " + provider.Name)
						if on {
							row.Background(ThemeAccent(c).Alpha(0.12))
						} else if row.Hovered() {
							row.Background(ThemeHover(c))
						}
						row.OnClick(func() {
							m.selected = provider.ID
							m.keyDraft = ""
							st.invalidate()
						})
						row.Children(func() {
							ui.Icon(c, IconCpu()).Size(IconSM, IconSM).TextColor(ThemeSecondaryText(c))
							ui.Column(c.Key("pi-provider-info-" + provider.ID)).Grow(1).MinWidth(0).Gap(0).Children(func() {
								ui.Text(c, provider.Name).FontSize(uiFont(TypeBody)).
									FontWeight(600).TextColor(ThemePrimaryText(c)).MaxLines(1).SingleLine()
								subtitle := fmt.Sprintf("%d 个模型", len(provider.Models))
								if !m.inModels[provider.ID] {
									subtitle += " · pi 内置"
								}
								ui.Text(c, subtitle).FontSize(uiFont(TypeCaption)).
									TextColor(ThemeTertiaryText(c)).MaxLines(1).SingleLine()
							})
						})
					}
				})
			})
			Button(c, ButtonOpts{Key: "pi-provider-add", Text: "添加 Provider", Icon: IconPlus(),
				Size: ControlXS, Variant: ButtonSecondary,
				OnClick: func() { m.catalogOpen = true; m.catalogQuery = ""; st.invalidate() }}).FillWidth()
		})
}

// renderPiProviderDetail 右侧详情：API Key、模型开关与操作。
func renderPiProviderDetail(c *ui.Context, st *SettingsState, ps *modelsPageState, m *piModelsMaster) {
	p := masterSelected(m)
	if p == nil {
		EmptyState(c, EmptyStateProps{Title: "还没有提供商", Description: "点「添加 Provider」从 pi 的目录里选一个。", Compact: true}).Padding(Space4, Space4)
		return
	}
	provider := *p
	ui.Column(c.Key("pi-provider-detail-"+provider.ID)).FillWidth().FillHeight().MinHeight(0).Gap(Space3).Padding(Space3, Space4).Children(func() {
		ui.Row(c.Key("pi-provider-head")).Gap(Space2).AlignItems(ui.Center).Children(func() {
			ui.Column(c.Key("pi-provider-title")).Grow(1).MinWidth(0).Children(func() {
				ui.Text(c, provider.Name).FontSize(uiFont(TypeTitle)).FontWeight(600).
					TextColor(ThemePrimaryText(c)).MaxLines(1).SingleLine()
				parts := make([]string, 0, 2)
				if provider.BaseURL != "" {
					parts = append(parts, provider.BaseURL)
				}
				if provider.API != "" {
					parts = append(parts, provider.API)
				}
				subtitle := strings.Join(parts, " · ")
				if subtitle == "" {
					subtitle = "没有 baseUrl"
				}
				ui.Text(c, subtitle).FontSize(uiFont(TypeCaption)).
					TextColor(ThemeSecondaryText(c)).MaxLines(2)
			})
			if m.inModels[provider.ID] {
				Button(c, ButtonOpts{Key: "pi-provider-remove", Text: "删除", Size: ControlXS, Variant: ButtonGhost,
					OnClick: func() {
						id := provider.ID
						ps.masterWrite(st, "pi-provider-remove", func() error {
							root, err := models.ReadModels()
							if err != nil {
								return err
							}
							models.Delete(root, id)
							return models.WriteModels(root)
						})
						m.selected = ""
					}})
			}
		})

		if !m.inModels[provider.ID] {
			ui.Text(c, "由 pi 的登录提供 · 这里只展示它的模型").FontSize(uiFont(TypeFootnote)).
				TextColor(ThemeSecondaryText(c))
		} else {
			configured := strings.TrimSpace(provider.APIKey) != "" || provider.HasOAuth
			state, color := "未配置", ThemeSecondaryText(c)
			if configured {
				state, color = "已配置", ThemeSuccess(c)
			}
			ui.Row(c.Key("pi-provider-key-head")).Gap(Space2).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "API KEY").FontSize(uiFont(TypeCaption)).FontWeight(600).TextColor(ThemeSecondaryText(c))
				ui.Icon(c, IconCheck()).Size(6, 6).TextColor(color)
				ui.Text(c, state).FontSize(uiFont(TypeCaption)).TextColor(color)
				ui.Box(c.Key("pi-provider-key-spacer")).Grow(1)
				Button(c, ButtonOpts{Key: "pi-provider-key-clear", Text: "清除", Size: ControlXS, Variant: ButtonGhost,
					OnClick: func() {
						id := provider.ID
						ps.masterWrite(st, "pi-provider-key-clear", func() error {
							root, err := models.ReadModels()
							if err != nil {
								return err
							}
							models.DeleteAPIKey(root, id)
							return models.WriteModels(root)
						})
					}})
			})
			ui.Row(c.Key("pi-provider-key-row")).Gap(Space2).AlignItems(ui.Center).Children(func() {
				TextField(c, TextFieldProps{Key: "pi-provider-key", Value: &m.keyDraft,
					Placeholder: "输入新的 API Key 以替换…", Label: "API Key", Password: true, Grow: true})
				Button(c, ButtonOpts{Key: "pi-provider-key-save", Text: "保存", Size: ControlXS, Variant: ButtonPrimary,
					OnClick: func() {
						id, key := provider.ID, strings.TrimSpace(m.keyDraft)
						if key == "" {
							m.err = "先填入一个 Key 再保存"
							st.invalidate()
							return
						}
						ps.masterWrite(st, "pi-provider-key-save", func() error {
							root, err := models.ReadModels()
							if err != nil {
								return err
							}
							if err := models.Upsert(root, models.Input{ID: id, APIKey: key}); err != nil {
								return err
							}
							if err := models.WriteModels(root); err != nil {
								return err
							}
							m.keyDraft = ""
							return nil
						})
					}})
			})
		}

		// 可用模型
		ids := make([]string, 0, len(provider.Models))
		for _, model := range provider.Models {
			ids = append(ids, model.ID)
		}
		cover := models.ProviderCovered(m.patterns, provider.ID, ids)
		ui.Row(c.Key("pi-models-head")).Gap(Space2).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "可用模型").FontSize(uiFont(TypeCaption)).FontWeight(600).TextColor(ThemeSecondaryText(c)).Grow(1)
			ui.Text(c, fmt.Sprintf("%d / %d", cover, len(provider.Models))).FontSize(uiFont(TypeCaption)).TextColor(ThemeTertiaryText(c))
			Button(c, ButtonOpts{Key: "pi-models-reload", Text: "刷新", Icon: IconRefreshCw(), Size: ControlXS, Variant: ButtonGhost,
				OnClick: func() { m.loaded = false; st.invalidate() }})
		})
		ui.Row(c.Key("pi-models-actions")).Gap(Space2).Wrap().Children(func() {
			Button(c, ButtonOpts{Key: "pi-models-all-on", Text: "全部开启", Size: ControlXS, Variant: ButtonGhost,
				OnClick: func() { m.setEnabled(st, ps, provider.ID, ids, true) }})
			Button(c, ButtonOpts{Key: "pi-models-all-off", Text: "全部关闭", Size: ControlXS, Variant: ButtonGhost,
				OnClick: func() { m.setEnabled(st, ps, provider.ID, ids, false) }})
			if m.inModels[provider.ID] {
				Button(c, ButtonOpts{Key: "pi-models-add", Text: "添加模型", Size: ControlXS, Variant: ButtonGhost,
					OnClick: func() { m.beginForm(provider.ID, nil); st.invalidate() }})
			}
		})

		ui.Scroll(c.Key("pi-model-rows-scroll")).Grow(1).MinHeight(0).Children(func() {
			if len(provider.Models) == 0 {
				ui.Text(c, "还没有模型，点「添加模型」填入 id、上下文窗口与成本。").
					FontSize(uiFont(TypeFootnote)).TextColor(ThemeSecondaryText(c)).Padding(Space3, Space1)
				return
			}
			ui.Column(c.Key("pi-model-rows")).Gap(Space1).Children(func() {
				for _, model := range provider.Models {
					mi := model
					on := models.EnabledFor(m.patterns, provider.ID, mi.ID)
					row := ui.Row(c.Key("pi-model-row-"+provider.ID+"-"+mi.ID)).
						FillWidth().MinWidth(0).Gap(Space2).AlignItems(ui.Center).Padding(Space1, Space1)
					row.Children(func() {
						ui.Column(c.Key("pi-model-info-" + mi.ID)).Grow(1).MinWidth(0).Children(func() {
							ui.Text(c, mi.Name).FontSize(uiFont(TypeBody)).TextColor(ThemePrimaryText(c)).MaxLines(1).SingleLine()
							meta := mi.ID
							if mi.Reasoning {
								meta += " · 推理"
							}
							ui.Text(c, meta).FontSize(uiFont(TypeCaption)).TextColor(ThemeTertiaryText(c)).MaxLines(1).SingleLine()
						})
						if m.inModels[provider.ID] {
							Button(c, ButtonOpts{Key: "pi-model-edit-" + mi.ID, Text: "编辑", Size: ControlXS, Variant: ButtonGhost,
								OnClick: func() { m.beginForm(provider.ID, &mi); st.invalidate() }})
						}
						Switch(c, "pi-model-enabled-"+provider.ID+"-"+mi.ID, &on, "启用 "+provider.ID+" "+mi.ID, func(next bool) {
							m.setEnabled(st, ps, provider.ID, []string{mi.ID}, next)
						})
					})
				}
			})
		})
	})
}

// setEnabled 修改 pi 的 enabledModels 白名单。
func (m *piModelsMaster) setEnabled(st *SettingsState, ps *modelsPageState, provider string, ids []string, on bool) {
	ps.masterWrite(st, "pi-models-enabled", func() error {
		settings, err := models.ReadSettings()
		if err != nil {
			return err
		}
		if on {
			err = models.SetProviderEnabled(settings, provider, ids, true, masterAllRefs(m)...)
		} else {
			err = models.SetProviderEnabled(settings, provider, ids, false, masterAllRefs(m)...)
		}
		if err != nil {
			return err
		}
		return models.WriteSettings(settings)
	})
}

// beginForm 打开模型表单；m 为空表示新增。
func (m *piModelsMaster) beginForm(provider string, model *models.Model) {
	f := piModelForm{Open: true, Provider: provider, Add: model == nil}
	if model != nil {
		f.OriginalID = model.ID
		f.ID = model.ID
		f.Name = model.Name
		f.BaseURL = model.BaseURL
		f.API = model.API
		f.Context = strconv.Itoa(model.ContextWindow)
		f.MaxTokens = strconv.Itoa(model.MaxTokens)
		f.Reasoning, f.ImageInput = model.Reasoning, model.ImageInput
		f.CostInput = trimFloatValue(model.Cost["input"])
		f.CostOutput = trimFloatValue(model.Cost["output"])
		f.CostRead = trimFloatValue(model.Cost["cacheRead"])
		f.CostWrite = trimFloatValue(model.Cost["cacheWrite"])
	}
	m.form = f
}

func trimFloatValue(v float64) string {
	if v == 0 {
		return ""
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// invalidateMaster 请求设置窗口重绘；渲染帧已注入回调，弹层里也能安全调用。
func invalidateMaster(ps *modelsPageState) {
	if ps != nil && ps.master.invalidate != nil {
		ps.master.invalidate()
	}
}

// stOf 返回渲染帧注入的 SettingsState，供弹层里的写操作复用。
func stOf(ps *modelsPageState) *SettingsState {
	if ps == nil {
		return nil
	}
	return ps.master.st
}
