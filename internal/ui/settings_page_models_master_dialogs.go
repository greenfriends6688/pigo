package pigoui

// 模型与供应商主从面板的三个弹层：添加 Provider 目录、provider 的模型列表、
// 新增/编辑模型表单。都直接读写 pi 的 models.json。

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"pigo/internal/models"
)

// renderPiCatalogDialog 从 pi 内置目录添加 Provider。
func renderPiCatalogDialog(c *ui.Context, ps *modelsPageState, m *piModelsMaster) {
	if !m.catalogOpen {
		return
	}
	Sheet(c, SheetProps{Key: "pi-provider-catalog", Label: "添加 Provider", Width: 760, Height: 560,
		Open: &m.catalogOpen}, func() {
		ui.Column(c.Key("pi-provider-catalog-body")).FillWidth().FillHeight().Gap(Space3).Padding(Space5).Children(func() {
			ui.Text(c, "添加 Provider").FontSize(uiFont(TypeTitle)).FontWeight(600).TextColor(ThemePrimaryText(c))
			ui.Text(c, "pi 内置的提供商目录。添加后填入 API Key；订阅类用终端里的 pi login 登录。").
				FontSize(uiFont(TypeFootnote)).TextColor(ThemeSecondaryText(c))
			SearchField(c.Key("pi-provider-catalog-search"), TextFieldProps{
				Value: &m.catalogQuery, Placeholder: "搜索 Provider…", Label: "搜索 Provider",
				Clearable: true, FillWidth: true, AutoFocus: true,
			})
			ui.Scroll(c.Key("pi-provider-catalog-scroll")).Grow(1).MinHeight(0).Children(func() {
				query := strings.ToLower(strings.TrimSpace(m.catalogQuery))
				configured := map[string]bool{}
				for _, p := range m.providers {
					configured[p.ID] = true
				}
				var oauth, apiKey []models.BuiltinProvider
				for _, p := range models.BuiltinProviders {
					if p.OAuth {
						oauth = append(oauth, p)
					} else {
						apiKey = append(apiKey, p)
					}
				}
				shown := 0
				add := func(title string, list []models.BuiltinProvider) {
					var kept []models.BuiltinProvider
					for _, p := range list {
						if query == "" || strings.Contains(strings.ToLower(p.ID), query) ||
							strings.Contains(strings.ToLower(p.Name), query) {
							kept = append(kept, p)
						}
					}
					if len(kept) == 0 {
						return
					}
					shown += len(kept)
					ui.Text(c, title).FontSize(uiFont(TypeCaption)).FontWeight(600).
						TextColor(ThemeSecondaryText(c)).Padding(Space2, Space1, Space0, Space1)
					ui.Row(c.Key("pi-catalog-grid-" + title)).Gap(Space2).Wrap().Children(func() {
						for _, p := range kept {
							renderPiCatalogCard(c, ps, m, p, configured[p.ID])
						}
					})
				}
				add("订阅服务", oauth)
				add("API KEY", apiKey)
				if shown == 0 {
					ui.Text(c, "目录里没有匹配的 Provider").FontSize(uiFont(TypeFootnote)).
						TextColor(ThemeSecondaryText(c)).Padding(Space4, Space1)
				}
			})
			ui.Row(c.Key("pi-catalog-actions")).Gap(Space2).Justify(ui.End).Children(func() {
				Button(c, ButtonOpts{Key: "pi-catalog-close", Text: "关闭", Size: ControlXS, Variant: ButtonGhost,
					OnClick: func() { m.catalogOpen = false; invalidateMaster(ps) }})
			})
		})
	})
}

func renderPiCatalogCard(c *ui.Context, ps *modelsPageState, m *piModelsMaster, p models.BuiltinProvider, configured bool) {
	detail := fmt.Sprintf("%d 个模型", len(p.Models))
	if configured {
		detail = "已添加 · " + detail
	} else if p.OAuth {
		detail += " · 订阅"
	}
	card := ui.Row(c.Key("pi-catalog-"+p.ID)).Gap(Space2).AlignItems(ui.Center).
		Width(220).Height(52).Padding(0, Space3).Radius(RadiusSM).
		Background(ThemeHover(c)).Label("添加提供商 " + p.Name)
	card.OnClick(func() {
		if configured {
			m.selected = p.ID
			m.catalogOpen = false
		} else {
			id := p.ID
			ps.masterWrite(stOf(ps), "pi-provider-add", func() error {
				root, err := models.ReadModels()
				if err != nil {
					return err
				}
				input := models.Input{ID: id, Name: p.Name, BaseURL: p.BaseURL, API: p.API}
				for _, model := range p.Models {
					input.Models = append(input.Models, model.ID)
				}
				if err := models.Upsert(root, input); err != nil {
					return err
				}
				return models.WriteModels(root)
			})
			m.selected = id
			m.catalogOpen = false
		}
		invalidateMaster(ps)
	})
	card.Children(func() {
		ui.Column(c.Key("pi-catalog-info-" + p.ID)).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, p.Name).FontSize(uiFont(TypeBody)).FontWeight(600).
				TextColor(ThemePrimaryText(c)).MaxLines(1).SingleLine()
			ui.Text(c, detail).FontSize(uiFont(TypeCaption)).TextColor(ThemeSecondaryText(c)).MaxLines(1).SingleLine()
		})
		if !configured {
			ui.Icon(c, IconPlus()).Size(IconSM, IconSM).TextColor(ThemeAccent(c))
		}
	})
}

// renderPiModelListDialog 列出某个 provider 的模型，可添加/编辑/删除。
func renderPiModelListDialog(c *ui.Context, ps *modelsPageState, m *piModelsMaster) {
	if !m.modelListOpen {
		return
	}
	provider := masterSelected(m)
	if provider == nil {
		m.modelListOpen = false
		return
	}
	p := *provider
	Sheet(c, SheetProps{Key: "pi-model-list", Label: "模型列表", Width: 620, Height: 560,
		Open: &m.modelListOpen}, func() {
		ui.Column(c.Key("pi-model-list-body")).FillWidth().FillHeight().Gap(Space3).Padding(Space5).Children(func() {
			ui.Text(c, p.Name+" · 模型").FontSize(uiFont(TypeTitle)).FontWeight(600).TextColor(ThemePrimaryText(c))
			ui.Text(c, "写入 ~/.pi/agent/models.json，保存前自动备份。").FontSize(uiFont(TypeFootnote)).
				TextColor(ThemeSecondaryText(c))
			ui.Scroll(c.Key("pi-model-list-scroll")).Grow(1).MinHeight(0).Children(func() {
				if len(p.Models) == 0 {
					ui.Text(c, "还没有模型，点「添加模型」填入 id、上下文窗口与成本。").
						FontSize(uiFont(TypeFootnote)).TextColor(ThemeSecondaryText(c)).Padding(Space3, Space1)
				}
				ui.Column(c.Key("pi-model-list-rows")).Gap(Space1).Children(func() {
					for _, model := range p.Models {
						mi := model
						meta := []string{}
						if mi.ContextWindow > 0 {
							meta = append(meta, "上下文 "+strconv.Itoa(mi.ContextWindow))
						}
						if mi.Reasoning {
							meta = append(meta, "推理")
						}
						if mi.ImageInput {
							meta = append(meta, "图片")
						}
						row := ui.Row(c.Key("pi-model-list-row-"+mi.ID)).FillWidth().MinWidth(0).
							Gap(Space2).AlignItems(ui.Center).Padding(Space2, Space1)
						row.Children(func() {
							ui.Column(c.Key("pi-model-list-info-" + mi.ID)).Grow(1).MinWidth(0).Children(func() {
								ui.Text(c, mi.Name+" · "+mi.ID).FontSize(uiFont(TypeBody)).
									TextColor(ThemePrimaryText(c)).MaxLines(1).SingleLine()
								ui.Text(c, strings.Join(meta, " · ")).FontSize(uiFont(TypeCaption)).
									TextColor(ThemeTertiaryText(c)).MaxLines(1).SingleLine()
							})
							Button(c, ButtonOpts{Key: "pi-model-list-edit-" + mi.ID, Text: "编辑", Size: ControlXS, Variant: ButtonGhost,
								OnClick: func() { m.beginForm(p.ID, &mi); invalidateMaster(ps) }})
							Button(c, ButtonOpts{Key: "pi-model-list-delete-" + mi.ID, Text: "删除", Size: ControlXS, Variant: ButtonGhost,
								OnClick: func() {
									id, pid := mi.ID, p.ID
									ps.masterWrite(stOf(ps), "pi-model-delete", func() error {
										root, err := models.ReadModels()
										if err != nil {
											return err
										}
										models.DeleteModel(root, pid, id)
										return models.WriteModels(root)
									})
								}})
						})
					}
				})
			})
			ui.Row(c.Key("pi-model-list-actions")).Gap(Space2).Justify(ui.End).Children(func() {
				Button(c, ButtonOpts{Key: "pi-model-list-add", Text: "添加模型", Size: ControlXS, Variant: ButtonPrimary,
					OnClick: func() { m.beginForm(p.ID, nil); invalidateMaster(ps) }})
				Button(c, ButtonOpts{Key: "pi-model-list-close", Text: "关闭", Size: ControlXS, Variant: ButtonGhost,
					OnClick: func() { m.modelListOpen = false; invalidateMaster(ps) }})
			})
		})
	})
}

// renderPiModelFormDialog 新增/编辑模型的完整表单。
func renderPiModelFormDialog(c *ui.Context, ps *modelsPageState, m *piModelsMaster) {
	f := &m.form
	if !f.Open {
		return
	}
	Sheet(c, SheetProps{Key: "pi-model-form", Label: "模型", Width: 700, Height: 720,
		Open: &f.Open}, func() {
		ui.Column(c.Key("pi-model-form-body")).FillWidth().FillHeight().Gap(Space2).Padding(Space5).Children(func() {
			ui.Text(c, "模型").FontSize(uiFont(TypeTitle)).FontWeight(600).TextColor(ThemePrimaryText(c))
			ui.Text(c, "写入 ~/.pi/agent/models.json，保存前自动备份。").FontSize(uiFont(TypeFootnote)).
				TextColor(ThemeSecondaryText(c))
			ui.Text(c, f.Provider+" · 模型").FontSize(uiFont(TypeBody)).FontWeight(600).TextColor(ThemePrimaryText(c))
			if f.Error != "" {
				ui.Text(c, f.Error).FontSize(uiFont(TypeFootnote)).TextColor(ThemeDanger(c))
			}
			ui.Row(c.Key("pi-form-row-1")).Gap(Space3).AlignItems(ui.Center).Children(func() {
				TextField(c, TextFieldProps{Key: "pi-form-id", Value: &f.ID, Label: "ID *",
					Placeholder: "kimi-k3-solo", Grow: true})
				TextField(c, TextFieldProps{Key: "pi-form-name", Value: &f.Name, Label: "名称",
					Placeholder: "显示名称", Grow: true})
			})
			ui.Text(c, "高级（留空则跟随提供商）").FontSize(uiFont(TypeCaption)).FontWeight(600).
				TextColor(ThemeSecondaryText(c)).Padding(Space2, 0, Space0, 0)
			ui.Row(c.Key("pi-form-row-2")).Gap(Space3).AlignItems(ui.Center).Children(func() {
				TextField(c, TextFieldProps{Key: "pi-form-context", Value: &f.Context, Label: "上下文窗口",
					Placeholder: "200000", Grow: true})
				TextField(c, TextFieldProps{Key: "pi-form-max", Value: &f.MaxTokens, Label: "最大输出 tokens",
					Placeholder: "32000", Grow: true})
			})
			ui.Row(c.Key("pi-form-row-3")).Gap(Space2).AlignItems(ui.Center).Children(func() {
				ui.Text(c, "推理").FontSize(uiFont(TypeBody)).TextColor(ThemePrimaryText(c))
				Switch(c, "pi-form-reasoning", &f.Reasoning, "推理", func(bool) {})
				ui.Box(c.Key("pi-form-gap")).Width(Space4)
				ui.Text(c, "图片输入").FontSize(uiFont(TypeBody)).TextColor(ThemePrimaryText(c))
				Switch(c, "pi-form-image", &f.ImageInput, "图片输入", func(bool) {})
			})
			ui.Text(c, "每百万 tokens 成本（$）").FontSize(uiFont(TypeCaption)).FontWeight(600).
				TextColor(ThemeSecondaryText(c)).Padding(Space2, 0, Space0, 0)
			ui.Row(c.Key("pi-form-row-4")).Gap(Space2).AlignItems(ui.Center).Children(func() {
				TextField(c, TextFieldProps{Key: "pi-form-cost-in", Value: &f.CostInput, Label: "输入", Placeholder: "3", Grow: true})
				TextField(c, TextFieldProps{Key: "pi-form-cost-out", Value: &f.CostOutput, Label: "输出", Placeholder: "15", Grow: true})
				TextField(c, TextFieldProps{Key: "pi-form-cost-read", Value: &f.CostRead, Label: "缓存读", Placeholder: "0.3", Grow: true})
				TextField(c, TextFieldProps{Key: "pi-form-cost-write", Value: &f.CostWrite, Label: "缓存写", Placeholder: "3.75", Grow: true})
			})
			ui.Row(c.Key("pi-form-row-5")).Gap(Space3).AlignItems(ui.Center).Children(func() {
				TextField(c, TextFieldProps{Key: "pi-form-base", Value: &f.BaseURL, Label: "Base URL 覆盖", Grow: true})
				TextField(c, TextFieldProps{Key: "pi-form-api", Value: &f.API, Label: "API 覆盖", Grow: true})
			})
			ui.Row(c.Key("pi-form-actions")).Gap(Space2).Justify(ui.End).Children(func() {
				Button(c, ButtonOpts{Key: "pi-form-cancel", Text: "取消", Size: ControlXS, Variant: ButtonGhost,
					OnClick: func() { f.Open = false; invalidateMaster(ps) }})
				Button(c, ButtonOpts{Key: "pi-form-save", Text: "保存", Size: ControlXS, Variant: ButtonPrimary,
					OnClick: func() { savePiModelForm(ps, m) }})
			})
		})
	})
}

func savePiModelForm(ps *modelsPageState, m *piModelsMaster) {
	f := &m.form
	id := strings.TrimSpace(f.ID)
	if id == "" {
		f.Error = "需要模型 ID"
		invalidateMaster(ps)
		return
	}
	name := strings.TrimSpace(f.Name)
	if name == "" {
		name = id
	}
	model := models.Model{
		ID: id, Name: name,
		BaseURL: strings.TrimSpace(f.BaseURL), API: strings.TrimSpace(f.API),
		ContextWindow: atoiDefault(f.Context), MaxTokens: atoiDefault(f.MaxTokens),
		Reasoning: f.Reasoning, ImageInput: f.ImageInput,
		Cost: map[string]float64{},
	}
	for key, text := range map[string]string{
		"input": f.CostInput, "output": f.CostOutput,
		"cacheRead": f.CostRead, "cacheWrite": f.CostWrite,
	} {
		if v, err := strconv.ParseFloat(strings.TrimSpace(text), 64); err == nil && v >= 0 {
			model.Cost[key] = v
		}
	}
	provider, original := f.Provider, f.OriginalID
	ps.masterWrite(stOf(ps), "pi-model-save", func() error {
		root, err := models.ReadModels()
		if err != nil {
			return err
		}
		if err := models.SaveModel(root, provider, model, original); err != nil {
			return err
		}
		return models.WriteModels(root)
	})
	f.Open = false
	m.modelListOpen = false
	invalidateMaster(ps)
}

func atoiDefault(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}
