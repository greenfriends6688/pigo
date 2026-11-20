package pigoui

import (
	"context"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"pigo/internal/config"
)

// customModelSaveKey 是自定义模型保存操作的去重键：新增与编辑共用，避免并发写配置。
const customModelSaveKey = "custom-model-save"

// customModelDialogState 是「添加/编辑自定义模型」弹窗的本地状态。
// 全部字段只在 UI 线程读写；后台保存使用前会先拷贝快照。
type customModelDialogState struct {
	Open         bool
	EditingKey   string // 非空表示编辑，值为原 pin.Key()
	ModelID      string
	DisplayName  string
	Provider     string
	ContextLimit string
	Reasoning    bool
	Error        string
}

// beginAdd 重置为新增状态。
func (d *customModelDialogState) beginAdd() {
	*d = customModelDialogState{Open: true}
}

// beginEdit 用已有 pin 填充编辑状态。
func (d *customModelDialogState) beginEdit(pin ModelPin) {
	limit := ""
	if pin.ContextLimit > 0 {
		limit = strconv.FormatInt(pin.ContextLimit, 10)
	}
	*d = customModelDialogState{
		Open:         true,
		EditingKey:   pin.Key(),
		ModelID:      pin.ModelID,
		DisplayName:  pin.DisplayName,
		Provider:     pin.Provider,
		ContextLimit: limit,
		Reasoning:    pin.Reasoning,
	}
}

// customModelDisplayName 返回自定义模型的显示名，留空时回退到模型 ID。
func customModelDisplayName(pin ModelPin) string {
	if name := strings.TrimSpace(pin.DisplayName); name != "" {
		return name
	}
	return pin.ModelID
}

// customContextLabel 把上下文上限格式化成 200K、1M 这样的短标签。
func customContextLimitLabel(n int64) string {
	if n <= 0 {
		return ""
	}
	if n >= 1000000 {
		s := strconv.FormatFloat(float64(n)/1000000, 'f', 1, 64)
		return strings.TrimSuffix(s, ".0") + "M"
	}
	return strconv.FormatInt(n/1000, 10) + "K"
}

// customModelDetail 返回自定义模型在列表里展示的能力说明。
func customModelDetail(pin ModelPin) string {
	var parts []string
	if label := customContextLimitLabel(pin.ContextLimit); label != "" {
		parts = append(parts, label+" 上下文")
	}
	if pin.Reasoning {
		parts = append(parts, "支持推理")
	}
	if len(parts) == 0 {
		return "自定义模型"
	}
	return "自定义 · " + strings.Join(parts, " · ")
}

// customModelInfo 把自定义 pin 转成模型信息；目录里没有它，这里按需合成。
func customModelInfo(pin ModelPin) ModelInfo {
	return ModelInfo{
		ID:           pin.ModelID,
		Name:         customModelDisplayName(pin),
		Detail:       customModelDetail(pin),
		ContextLimit: pin.ContextLimit,
	}
}

// customModelProvider 合成只含该自定义模型的 provider，供选择器与推理强度卡片复用。
// Provider 字段直接取用户填写的值，piagent 启动 pi 时会原样以 --provider 传入。
func customModelProvider(pin ModelPin) ProviderInfo {
	name := providerDisplayName(pin.Provider)
	if name == "" {
		name = pin.Provider
	}
	return ProviderInfo{
		ID:        pin.Provider,
		Name:      name,
		Available: true,
		Models:    []ModelInfo{customModelInfo(pin)},
	}
}

// customModelPinFromDialog 校验弹窗输入并构造 pin；返回空串表示通过。
func customModelPinFromDialog(d customModelDialogState) (ModelPin, string) {
	modelID := strings.TrimSpace(d.ModelID)
	provider := strings.TrimSpace(d.Provider)
	if modelID == "" {
		return ModelPin{}, "请填写模型 ID"
	}
	if provider == "" {
		return ModelPin{}, "请填写 provider"
	}
	var limit int64
	if text := strings.TrimSpace(d.ContextLimit); text != "" {
		v, err := strconv.ParseInt(text, 10, 64)
		if err != nil || v < 0 {
			return ModelPin{}, "上下文上限需要是非负整数"
		}
		limit = v
	}
	return ModelPin{
		Provider:     provider,
		ModelID:      modelID,
		Custom:       true,
		DisplayName:  strings.TrimSpace(d.DisplayName),
		ContextLimit: limit,
		Reasoning:    d.Reasoning,
	}, ""
}

// customModelDuplicate 检查模型 ID 是否已存在；编辑时允许保持原键不变。
func customModelDuplicate(pins []ModelPin, d customModelDialogState, pin ModelPin) bool {
	for _, p := range pins {
		if d.EditingKey != "" && p.Key() == d.EditingKey {
			continue
		}
		if strings.EqualFold(p.Key(), pin.Key()) {
			return true
		}
	}
	return false
}

// customModelReplace 在原位置替换 pin；编辑改变 provider/model 时也能就地更新。
func customModelReplace(pins []ModelPin, oldKey string, pin ModelPin) []ModelPin {
	res := make([]ModelPin, 0, len(pins))
	replaced := false
	for _, p := range pins {
		if !replaced && p.Key() == oldKey {
			res = append(res, pin)
			replaced = true
			continue
		}
		res = append(res, p)
	}
	if !replaced {
		res = append(res, pin)
	}
	return res
}

func (ps *modelsPageState) customModelBusy() bool {
	ps.opMu.Lock()
	defer ps.opMu.Unlock()
	return ps.busy[customModelSaveKey]
}

// saveCustomModel 把弹窗里的模型写入配置。保存走 Client 的现有 pin 接口，不在渲染路径做 IO。
func saveCustomModel(st *SettingsState, ps *modelsPageState, client Client) {
	d := &ps.customModelDialog
	pin, invalid := customModelPinFromDialog(*d)
	if invalid != "" {
		d.Error = invalid
		st.invalidate()
		return
	}
	if customModelDuplicate(ps.pins, *d, pin) {
		d.Error = "该 provider 下已有相同模型 ID"
		st.invalidate()
		return
	}
	if d.EditingKey == "" {
		limit := ps.limit
		if limit <= 0 || limit > config.MaxModelListLimit {
			limit = config.MaxModelListLimit
		}
		if len(ps.pins) >= limit {
			d.Error = "收藏模型已达上限，先移除一些再添加"
			st.invalidate()
			return
		}
	}
	if client == nil {
		d.Error = "配置服务未就绪"
		st.invalidate()
		return
	}
	if !ps.canEdit() {
		d.Error = "模型列表加载中，请稍后再试"
		st.invalidate()
		return
	}

	// 后台只使用快照，避免用户继续输入时与 goroutine 抢同一份状态。
	snapshot := *d
	pins := append([]ModelPin(nil), ps.pins...)
	ps.runOperation(st, customModelSaveKey, func(ctx context.Context) func() {
		var err error
		if snapshot.EditingKey == "" {
			_, err = client.AddModelToList(ctx, pin)
		} else {
			err = client.ReorderModelList(ctx, customModelReplace(pins, snapshot.EditingKey, pin))
		}
		var fresh []ModelPin
		var limit int
		if err == nil {
			fresh, limit, err = client.ModelList(ctx)
		}
		return func() {
			if err != nil {
				ps.customModelDialog.Error = "保存自定义模型失败：" + err.Error()
				return
			}
			ps.pins = fresh
			if limit > 0 && limit < config.MaxModelListLimit {
				ps.limit = limit
			}
			// 编辑改变 provider/model 时把旧偏好迁到新键，避免配置里留下失效条目。
			if snapshot.EditingKey != "" && snapshot.EditingKey != pin.Key() {
				if pref, ok := ps.preferences[snapshot.EditingKey]; ok {
					ps.preferences[pin.Key()] = pref
					delete(ps.preferences, snapshot.EditingKey)
				}
			}
			ps.syncSettings(st)
			ps.customModelDialog = customModelDialogState{}
			ps.opErr = ""
			st.invalidate()
		}
	})
}

// renderCustomModelDialog 挂载「添加/编辑自定义模型」弹窗；只在模型页列表渲染时调用一次。
func renderCustomModelDialog(c *ui.Context, st *SettingsState, ps *modelsPageState, client Client) {
	d := &ps.customModelDialog
	if !d.Open {
		return
	}
	open := true
	ui.DialogBase(c.Key("custom-model-dialog"), &open, func(backdrop, panel ui.Element) {
		backdrop.Background(ui.Color{}.Alpha(ScrimOpacity))
		winW, winH := c.Size()
		panel.MaxWidth(max(0, winW-modalDragPanelInset)).MaxHeight(max(0, winH-modalDragPanelInset))
		card := ui.Column(c.Key("custom-model-card")).
			Label("custom-model-card").
			Width(settingsSheetWidth).
			MaxWidth(max(0, winW-modalDragPanelInset)).
			Padding(Space6).
			Gap(Space4).
			Radius(RadiusLG).
			Background(ThemeWindowBg(c)).
			Border(Hairline, ThemeBorder(c)).
			Transition(motionDialog(c))
		applyElevation(c, card, ElevDialog).Children(func() {
			title := "添加自定义模型"
			if d.EditingKey != "" {
				title = "编辑自定义模型"
			}
			ui.Text(c, title).FontSize(uiFont(TypeTitle)).FontWeight(600).TextColor(ThemePrimaryText(c))

			renderCustomModelField(c, "model-id", "模型 ID *", func() {
				TextField(c, TextFieldProps{
					Key:         "input-custom-model-id",
					Value:       &d.ModelID,
					Label:       "模型 ID",
					Placeholder: "例如 openai/gpt-5 或 my-model",
					FillWidth:   true,
					AutoFocus:   true,
					OnChange:    func(string) { d.Error = "" },
				})
			})
			renderCustomModelField(c, "provider", "Provider *", func() {
				TextField(c, TextFieldProps{
					Key:         "input-custom-model-provider",
					Value:       &d.Provider,
					Label:       "Provider",
					Placeholder: "例如 pi / openai / anthropic",
					FillWidth:   true,
					OnChange:    func(string) { d.Error = "" },
				})
			})
			renderCustomModelField(c, "display-name", "显示名（可选）", func() {
				TextField(c, TextFieldProps{
					Key:         "input-custom-model-name",
					Value:       &d.DisplayName,
					Label:       "显示名",
					Placeholder: "留空则显示模型 ID",
					FillWidth:   true,
					OnChange:    func(string) { d.Error = "" },
				})
			})
			renderCustomModelField(c, "context-limit", "上下文上限（可选）", func() {
				TextField(c, TextFieldProps{
					Key:         "input-custom-model-context",
					Value:       &d.ContextLimit,
					Label:       "上下文上限",
					Placeholder: "token 数，例如 200000",
					FillWidth:   true,
					OnChange:    func(string) { d.Error = "" },
				})
			})

			ui.Row(c.Key("custom-model-reasoning")).
				FillWidth().
				AlignItems(ui.Center).
				Justify(ui.SpaceBetween).
				Children(func() {
					ui.Text(c, "支持推理").FontSize(uiFont(TypeBody)).TextColor(ThemePrimaryText(c))
					Switch(c, "switch-custom-model-reasoning", &d.Reasoning, "支持推理", nil)
				})

			ui.Text(c, "自定义模型不会联网拉取模型信息，只会把 provider 与模型 ID 交给 pi。"+
				"请先确认 pi 的 PI_CODING_AGENT_DIR 下 auth.json / models.json 已配置好对应 provider 的认证，否则调用会失败。").
				FontSize(uiFont(TypeFootnote)).
				TextColor(ThemeSecondaryText(c))

			if d.Error != "" {
				ui.Text(c, d.Error).FontSize(uiFont(TypeFootnote)).TextColor(ThemeDanger(c))
			}

			FormActions(c, "custom-model-actions", func() {
				Button(c, ButtonOpts{
					Key:     "custom-model-cancel",
					Text:    "取消",
					Variant: ButtonSecondary,
					OnClick: func() { d.Open = false },
				})
				Button(c, ButtonOpts{
					Key:      "custom-model-save",
					Text:     "保存",
					Variant:  ButtonPrimary,
					Disabled: client == nil || ps.customModelBusy(),
					Loading:  ps.customModelBusy(),
					OnClick:  func() { saveCustomModel(st, ps, client) },
				})
			})
		})
	})
	// DialogBase 通过遮罩/Esc 关闭时只改局部 open，这里同步回页面状态。
	if !open {
		d.Open = false
	}
}

// renderCustomModelField 渲染弹窗里的带标签输入项。
func renderCustomModelField(c *ui.Context, key, label string, body func()) {
	ui.Column(c.Key(key)).Gap(Space1).FillWidth().Children(func() {
		ui.Text(c, label).FontSize(uiFont(TypeFootnote)).TextColor(ThemeSecondaryText(c))
		body()
	})
}
