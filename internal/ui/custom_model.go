package pigoui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"pigo/internal/config"
	"pigo/internal/models"
	"pigo/internal/modelsdev"
)

// customFetchTimeout 是单次上游模型拉取的上限。
const customFetchTimeout = 10 * time.Second

// customModelSaveKey 是自定义模型保存操作的去重键：新增与编辑共用，避免并发写配置。
const customModelSaveKey = "custom-model-save"

// customModelFetchKey 是「拉取模型」后台请求的去重键：同一时间只允许一次拉取。
const customModelFetchKey = "custom-model-fetch"

// customModelDialogState 是「添加/编辑自定义模型」弹窗的本地状态。
// 全部字段只在 UI 线程读写；后台保存/拉取使用前会先拷贝快照。
type customModelDialogState struct {
	Open           bool
	EditingKey     string // 非空表示编辑，值为原 pin.Key()
	ModelID        string
	DisplayName    string
	CatalogName    string // 目录里的原名；用户改显示名时仍保留
	Provider       string
	ContextLimit   string
	MaxTokens      string
	Reasoning      bool
	ImageInput     bool
	BaseURL        string
	API            string
	APIKey         string // 仅保存在本机配置里；空表示沿用已存储的值
	CostInput      string
	CostOutput     string
	CostCacheRead  string
	CostCacheWrite string
	Efforts        []string
	Filled         string // 目录填充反馈，空表示未填充或用户已手动改动
	Error          string

	// UpstreamModels 是「拉取模型」拉到的上游模型 ID；Fetching 表示请求进行中，
	// FetchError/FetchInfo 是拉取的失败提示与成功反馈，三者都只在 UI 线程写。
	UpstreamModels []string
	Fetching       bool
	FetchError     string
	FetchInfo      string

	providerListOpen bool
	modelListOpen    bool
	providerPicker   *searchListState
	modelPicker      *searchListState
	providerItems    []searchListItem
	modelItems       []searchListItem
	modelItemsFor    string
}

// beginAdd 重置为新增状态。
func (d *customModelDialogState) beginAdd() {
	*d = customModelDialogState{
		Open:           true,
		providerPicker: &searchListState{},
		modelPicker:    &searchListState{},
	}
}

// beginEdit 用已有 pin 的全部快照字段填充编辑状态；apiKey 是该 provider 已存储的
// API Key（可能为空），回填进输入框供用户查看与替换。
func (d *customModelDialogState) beginEdit(pin ModelPin, apiKey string) {
	*d = customModelDialogState{
		Open:           true,
		EditingKey:     pin.Key(),
		ModelID:        pin.ModelID,
		DisplayName:    pin.DisplayName,
		CatalogName:    pin.Name,
		Provider:       pin.Provider,
		ContextLimit:   formatCustomInt(pin.ContextLimit),
		MaxTokens:      formatCustomInt(pin.MaxTokens),
		Reasoning:      pin.Reasoning,
		ImageInput:     pin.ImageInput,
		BaseURL:        pin.BaseURL,
		API:            pin.API,
		APIKey:         apiKey,
		Efforts:        append([]string(nil), pin.Efforts...),
		providerPicker: &searchListState{},
		modelPicker:    &searchListState{},
	}
	if d.DisplayName == "" {
		d.DisplayName = pin.Name
	}
	if pin.Cost != nil {
		d.CostInput = formatCustomFloat(pin.Cost.Input)
		d.CostOutput = formatCustomFloat(pin.Cost.Output)
		d.CostCacheRead = formatCustomFloat(pin.Cost.CacheRead)
		d.CostCacheWrite = formatCustomFloat(pin.Cost.CacheWrite)
	}
}

func formatCustomInt(n int64) string {
	if n <= 0 {
		return ""
	}
	return strconv.FormatInt(n, 10)
}

func formatCustomFloat(v float64) string {
	if v <= 0 {
		return ""
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func parseCustomInt(text string) (int64, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, true
	}
	n, err := strconv.ParseInt(text, 10, 64)
	return n, err == nil && n >= 0
}

func parseCustomCost(text string) (float64, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, true
	}
	v, err := strconv.ParseFloat(text, 64)
	return v, err == nil && v >= 0
}

// customModelDisplayName 返回自定义模型的显示名，留空时回退到目录名与模型 ID。
func customModelDisplayName(pin ModelPin) string {
	if name := strings.TrimSpace(pin.DisplayName); name != "" {
		return name
	}
	if name := strings.TrimSpace(pin.Name); name != "" {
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
	if pin.MaxTokens > 0 {
		parts = append(parts, "最大输出 "+customContextLimitLabel(pin.MaxTokens))
	}
	if pin.Reasoning {
		parts = append(parts, "支持推理")
	}
	if pin.ImageInput {
		parts = append(parts, "支持图像输入")
	}
	if len(parts) == 0 {
		return "自定义模型"
	}
	return "自定义 · " + strings.Join(parts, " · ")
}

// customModelInfo 把自定义 pin 转成模型信息；目录里没有它，这里用添加时预填的快照合成。
func customModelInfo(pin ModelPin) ModelInfo {
	info := ModelInfo{
		ID:           pin.ModelID,
		Name:         customModelDisplayName(pin),
		Detail:       customModelDetail(pin),
		Efforts:      append([]string(nil), pin.Efforts...),
		ContextLimit: pin.ContextLimit,
	}
	if pin.Cost != nil {
		info.Cost = &ModelCost{
			Input: pin.Cost.Input, Output: pin.Cost.Output,
			CacheRead: pin.Cost.CacheRead, CacheWrite: pin.Cost.CacheWrite,
		}
	}
	return info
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
	limit, ok := parseCustomInt(d.ContextLimit)
	if !ok {
		return ModelPin{}, "上下文上限需要是非负整数"
	}
	maxTokens, ok := parseCustomInt(d.MaxTokens)
	if !ok {
		return ModelPin{}, "最大输出需要是非负整数"
	}
	input, ok := parseCustomCost(d.CostInput)
	if !ok {
		return ModelPin{}, "输入成本需要是非负数"
	}
	output, ok := parseCustomCost(d.CostOutput)
	if !ok {
		return ModelPin{}, "输出成本需要是非负数"
	}
	cacheRead, ok := parseCustomCost(d.CostCacheRead)
	if !ok {
		return ModelPin{}, "缓存读成本需要是非负数"
	}
	cacheWrite, ok := parseCustomCost(d.CostCacheWrite)
	if !ok {
		return ModelPin{}, "缓存写成本需要是非负数"
	}
	var cost *config.ModelCost
	if input > 0 || output > 0 || cacheRead > 0 || cacheWrite > 0 {
		cost = &config.ModelCost{Input: input, Output: output, CacheRead: cacheRead, CacheWrite: cacheWrite}
	}
	return ModelPin{
		Provider:     provider,
		ModelID:      modelID,
		Custom:       true,
		DisplayName:  strings.TrimSpace(d.DisplayName),
		Name:         strings.TrimSpace(d.CatalogName),
		ContextLimit: limit,
		MaxTokens:    maxTokens,
		Reasoning:    d.Reasoning,
		ImageInput:   d.ImageInput,
		BaseURL:      strings.TrimSpace(d.BaseURL),
		API:          strings.TrimSpace(d.API),
		Cost:         cost,
		Efforts:      append([]string(nil), d.Efforts...),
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

// customModelFetchBusy 返回「拉取模型」请求是否正在进行。
func (ps *modelsPageState) customModelFetchBusy() bool {
	ps.opMu.Lock()
	defer ps.opMu.Unlock()
	return ps.busy[customModelFetchKey]
}

// syncProviderKeySnapshot 把刚保存的 API Key 同步进 st.cfg 内存快照，让编辑预填与
// 再次拉取马上能看到新值；磁盘由 client.SaveCustomProviderKey 落盘。
// 与 syncSettings 相同的锁序（mu → cfgMu），不调 save/invalidate。
func (ps *modelsPageState) syncProviderKeySnapshot(st *SettingsState, provider, key string) {
	st.mu.Lock()
	st.cfgMu.Lock()
	st.cfg.Models.SetCustomProviderKey(provider, key)
	st.cfgMu.Unlock()
	st.mu.Unlock()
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
	// 空 key 保留已存储的值不动：编辑模型不必重填 key。
	savedKey := strings.TrimSpace(snapshot.APIKey)
	pins := append([]ModelPin(nil), ps.pins...)
	ps.runOperation(st, customModelSaveKey, func(ctx context.Context) func() {
		var err error
		if savedKey != "" {
			err = client.SaveCustomProviderKey(ctx, pin.Provider, savedKey)
		}
		if err == nil {
			if snapshot.EditingKey == "" {
				_, err = client.AddModelToList(ctx, pin)
			} else {
				err = client.ReorderModelList(ctx, customModelReplace(pins, snapshot.EditingKey, pin))
			}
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
			if savedKey != "" {
				ps.syncProviderKeySnapshot(st, pin.Provider, savedKey)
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

// customFetchSpec 是一次上游模型拉取的输入快照；后台 goroutine 只读它。
type customFetchSpec struct {
	BaseURL string
	API     string
	Key     string
}

// customFetchClient 是拉取上游模型列表的 HTTP 客户端：10 秒超时，不给 UI 留悬挂请求。
var customFetchClient = &http.Client{Timeout: customFetchTimeout}

// customFetchBaseURL 解析拉取端点的 Base URL：优先弹窗里填写的值，
// 其次内置目录里该 provider 的 Base URL；都没有时返回空串。
func customFetchBaseURL(dialogBaseURL, provider string) string {
	if base := strings.TrimSpace(dialogBaseURL); base != "" {
		return base
	}
	if p, ok := models.Builtin(strings.TrimSpace(provider)); ok {
		return strings.TrimSpace(p.BaseURL)
	}
	return ""
}

// upstreamModelsURL 拼接模型列表端点；Base URL 已以 /v1 结尾时不重复追加。
func upstreamModelsURL(baseURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		return ""
	}
	if strings.HasSuffix(base, "/v1") {
		return base + "/models"
	}
	return base + "/v1/models"
}

// customUpstreamModel 是 /v1/models 响应里的一个模型条目。
type customUpstreamModel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// parseUpstreamModelIDs 解析拉取响应：兼容 {"data":[{"id":…}]} 与 {"models":[{"id"/"name":…}]}
// 两种形状，id 缺失时退回 name；结果按出现顺序去重。
func parseUpstreamModelIDs(body []byte) ([]string, error) {
	var payload struct {
		Data   []customUpstreamModel `json:"data"`
		Models []customUpstreamModel `json:"models"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return nil, fmt.Errorf("响应不是有效的模型列表 JSON：%w", err)
	}
	entries := append(append([]customUpstreamModel(nil), payload.Data...), payload.Models...)
	ids := make([]string, 0, len(entries))
	seen := make(map[string]bool, len(entries))
	for _, m := range entries {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			id = strings.TrimSpace(m.Name)
		}
		if id == "" {
			continue
		}
		if seen[strings.ToLower(id)] {
			continue
		}
		seen[strings.ToLower(id)] = true
		ids = append(ids, id)
	}
	return ids, nil
}

// fetchUpstreamModelIDs 请求 <base>/v1/models 并解析出模型 ID 列表。
// API 类型是 anthropic 系时用 x-api-key + anthropic-version 头，其余走 Bearer；
// key 为空时仍然发起（部分端点开放），鉴权失败由调用方按 HTTP 错误提示。
func fetchUpstreamModelIDs(ctx context.Context, spec customFetchSpec) ([]string, error) {
	endpoint := upstreamModelsURL(spec.BaseURL)
	if endpoint == "" {
		return nil, errors.New("Base URL 为空")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if key := strings.TrimSpace(spec.Key); key != "" {
		if strings.Contains(strings.ToLower(spec.API), "anthropic") {
			req.Header.Set("x-api-key", key)
			req.Header.Set("anthropic-version", "2023-06-01")
		} else {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}
	resp, err := customFetchClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		snippet := strings.TrimSpace(string(body))
		if len(snippet) > 160 {
			snippet = snippet[:160] + "…"
		}
		if snippet != "" {
			return nil, fmt.Errorf("HTTP %d：%s", resp.StatusCode, snippet)
		}
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return parseUpstreamModelIDs(body)
}

// mergeUpstreamModelItems 把拉取到的上游模型 ID 合并进目录条目：目录在前，
// 上游新增项去重后追加，标「上游」提示来源。
func mergeUpstreamModelItems(items []searchListItem, upstream []string) []searchListItem {
	if len(upstream) == 0 {
		return items
	}
	seen := make(map[string]bool, len(items)+len(upstream))
	for _, it := range items {
		if id := strings.TrimSpace(it.ID); id != "" {
			seen[strings.ToLower(id)] = true
		}
	}
	res := items
	for _, id := range upstream {
		id = strings.TrimSpace(id)
		if id == "" || seen[strings.ToLower(id)] {
			continue
		}
		seen[strings.ToLower(id)] = true
		res = append(res, searchListItem{ID: id, Title: id, Trailing: "上游"})
	}
	return res
}

// fetchUpstreamModels 在后台拉取 provider 的在线模型列表，结果回填弹窗状态。
// Base URL 优先取弹窗填写值，其次内置目录；key 优先取输入框，其次已存储的配置值。
func (ps *modelsPageState) fetchUpstreamModels(st *SettingsState) {
	d := &ps.customModelDialog
	baseURL := customFetchBaseURL(d.BaseURL, d.Provider)
	if baseURL == "" {
		d.FetchError = "请先填写 Base URL 或从目录选择 Provider"
		d.FetchInfo = ""
		st.invalidate()
		return
	}
	key := strings.TrimSpace(d.APIKey)
	if key == "" {
		st.mu.Lock()
		key = st.cfg.Models.CustomProviderKey(d.Provider)
		st.mu.Unlock()
	}
	spec := customFetchSpec{BaseURL: baseURL, API: strings.TrimSpace(d.API), Key: key}
	d.Fetching = true
	d.FetchError = ""
	d.FetchInfo = ""
	ps.runOperation(st, customModelFetchKey, func(ctx context.Context) func() {
		ids, err := fetchUpstreamModelIDs(ctx, spec)
		return func() {
			ps.customModelDialog.Fetching = false
			if !ps.customModelDialog.Open {
				return
			}
			if err != nil {
				ps.customModelDialog.UpstreamModels = nil
				ps.customModelDialog.FetchError = "拉取模型失败：" + err.Error()
				ps.customModelDialog.FetchInfo = ""
				return
			}
			if len(ids) == 0 {
				ps.customModelDialog.UpstreamModels = nil
				ps.customModelDialog.FetchError = "上游没有返回模型，请检查 Base URL 与 API 类型"
				ps.customModelDialog.FetchInfo = ""
				return
			}
			ps.customModelDialog.UpstreamModels = ids
			ps.customModelDialog.FetchError = ""
			ps.customModelDialog.FetchInfo = fmt.Sprintf("已拉取 %d 个模型，点「模型」查看", len(ids))
			// 强制下一帧重建模型候选列表，让拉取结果立刻出现在「模型」浮层里。
			ps.customModelDialog.modelItemsFor = ""
		}
	})
}

// customModelsDevKey 把 provider 映射到 models.dev 快照的键。
// pi 是聚合型 CLI，模型 id 自带上游前缀，快照里归在 openai 下（与 remote/models.go 一致）。
func customModelsDevKey(provider string) string {
	p := strings.ToLower(strings.TrimSpace(provider))
	if p == "pi" {
		return "openai"
	}
	return p
}

// customModelPreset 是目录里一个模型的预填快照。
type customModelPreset struct {
	Name                     string
	BaseURL, API             string
	ContextWindow, MaxTokens int64
	Reasoning, ImageInput    bool
	Cost                     *config.ModelCost
	Efforts                  []string
}

// customCatalogPreset 按 provider/model ID 在内置目录与 models.dev 快照里查预填数据。
// 先取 provider 自己的内置条目，再用快照补全价格、图像能力与推理档位；两者都没有时返回 false。
func customCatalogPreset(provider, modelID string) (customModelPreset, bool) {
	provider = strings.TrimSpace(provider)
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return customModelPreset{}, false
	}
	var preset customModelPreset
	found := false
	if p, ok := models.Builtin(provider); ok {
		preset.BaseURL, preset.API = p.BaseURL, p.API
		for _, m := range p.Models {
			if !strings.EqualFold(m.ID, modelID) {
				continue
			}
			preset.Name = m.Name
			preset.ContextWindow = int64(m.ContextWindow)
			preset.MaxTokens = int64(m.MaxTokens)
			preset.Reasoning = m.Reasoning
			found = true
			break
		}
	}
	if !found {
		// 和 pigo-mygo 一致：provider 下没找到时，再用 ID 在整个内置目录里找一次。
		for _, p := range models.BuiltinProviders {
			for _, m := range p.Models {
				if !strings.EqualFold(m.ID, modelID) {
					continue
				}
				preset.Name = m.Name
				preset.ContextWindow = int64(m.ContextWindow)
				preset.MaxTokens = int64(m.MaxTokens)
				preset.Reasoning = m.Reasoning
				found = true
				break
			}
			if found {
				break
			}
		}
	}

	dev, devOK := modelsdev.Default.Lookup(customModelsDevKey(provider), modelID)
	if !devOK {
		for _, key := range modelsdev.Providers {
			if dev, devOK = modelsdev.Default.Lookup(key, modelID); devOK {
				break
			}
		}
	}
	if devOK {
		found = true
		if preset.Name == "" {
			preset.Name = dev.Name
		}
		if preset.ContextWindow <= 0 {
			preset.ContextWindow = int64(dev.ContextLimit)
		}
		if !preset.Reasoning {
			preset.Reasoning = dev.Reasoning
		}
		for _, m := range dev.InputModalities {
			if strings.EqualFold(m, "image") {
				preset.ImageInput = true
			}
		}
		if dev.Attachment {
			preset.ImageInput = true
		}
		preset.Efforts = append([]string(nil), dev.Efforts...)
		if dev.Cost != nil {
			preset.Cost = &config.ModelCost{
				Input: dev.Cost.Input, Output: dev.Cost.Output,
				CacheRead: dev.Cost.CacheRead, CacheWrite: dev.Cost.CacheWrite,
			}
		}
	}
	return preset, found
}

// fillFromCatalog 把目录里查到的字段写进表单；和 pigo-mygo 的「从模型目录填充」一致。
func (d *customModelDialogState) fillFromCatalog() bool {
	preset, ok := customCatalogPreset(d.Provider, d.ModelID)
	if !ok {
		d.Error = "目录里没有这个模型，可手动填写"
		return false
	}
	if preset.Name != "" {
		d.DisplayName = preset.Name
		d.CatalogName = preset.Name
	}
	if preset.BaseURL != "" {
		d.BaseURL = preset.BaseURL
	}
	if preset.API != "" {
		d.API = preset.API
	}
	d.ContextLimit = formatCustomInt(preset.ContextWindow)
	d.MaxTokens = formatCustomInt(preset.MaxTokens)
	d.Reasoning = preset.Reasoning
	d.ImageInput = preset.ImageInput
	d.Efforts = preset.Efforts
	if preset.Cost != nil {
		d.CostInput = formatCustomFloat(preset.Cost.Input)
		d.CostOutput = formatCustomFloat(preset.Cost.Output)
		d.CostCacheRead = formatCustomFloat(preset.Cost.CacheRead)
		d.CostCacheWrite = formatCustomFloat(preset.Cost.CacheWrite)
	}
	d.Filled = "已从目录填充"
	d.Error = ""
	return true
}

// customModelProviderItems 是 Provider 选择器的数据源：内置目录 + models.dev 快照独有项。
func customModelProviderItems() []searchListItem {
	items := make([]searchListItem, 0, len(models.BuiltinProviders)+len(modelsdev.Providers))
	seen := make(map[string]bool, len(models.BuiltinProviders))
	for _, p := range models.BuiltinProviders {
		seen[p.ID] = true
		title := strings.TrimSpace(p.Name)
		if title == "" {
			title = p.ID
		}
		items = append(items, searchListItem{
			ID: p.ID, Title: title + " · " + p.ID, Trailing: strconv.Itoa(len(p.Models)),
		})
	}
	for _, key := range modelsdev.Providers {
		if seen[key] {
			continue
		}
		items = append(items, searchListItem{ID: key, Title: key, Trailing: strconv.Itoa(len(modelsdev.Default.Models(key)))})
	}
	return items
}

// customModelItemsFor 返回指定 provider 下可选的模型；未选 provider 时列表为空。
func customModelItemsFor(provider string) []searchListItem {
	provider = strings.TrimSpace(provider)
	if provider == "" {
		return nil
	}
	items := make([]searchListItem, 0, 256)
	seen := make(map[string]bool, 256)
	add := func(id, name, detail string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[strings.ToLower(id)] {
			return
		}
		seen[strings.ToLower(id)] = true
		if name = strings.TrimSpace(name); name == "" {
			name = id
		}
		title := name + " · " + id
		if !strings.EqualFold(name, id) && strings.Contains(strings.ToLower(id), strings.ToLower(name)) {
			title = id
		}
		items = append(items, searchListItem{ID: id, Title: title, Trailing: detail})
	}
	if p, ok := models.Builtin(provider); ok {
		for _, m := range p.Models {
			add(m.ID, m.Name, customContextLimitLabel(int64(m.ContextWindow)))
		}
	}
	for _, info := range modelsdev.Default.Models(customModelsDevKey(provider)) {
		add(info.ID, info.Name, info.Summary())
	}
	return items
}

// renderCustomModelDialog 挂载「添加/编辑自定义模型」弹窗；只在模型页列表渲染时调用一次。
func renderCustomModelDialog(c *ui.Context, st *SettingsState, ps *modelsPageState, client Client) {
	d := &ps.customModelDialog
	if !d.Open {
		return
	}
	if d.providerPicker == nil {
		d.providerPicker = &searchListState{}
	}
	if d.modelPicker == nil {
		d.modelPicker = &searchListState{}
	}
	if d.providerItems == nil {
		d.providerItems = customModelProviderItems()
	}
	if d.modelItemsFor != d.Provider {
		d.modelItemsFor = d.Provider
		d.modelItems = mergeUpstreamModelItems(customModelItemsFor(d.Provider), d.UpstreamModels)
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

			ui.Scroll(c.Key("custom-model-scroll")).FillWidth().MaxHeight(max(0, winH-modalDragPanelInset-Space8)).Children(func() {
				renderCustomModelField(c, "provider", "Provider *", func() {
					ui.Row(c.Key("custom-model-provider-row")).FillWidth().Gap(Space2).AlignItems(ui.Center).Children(func() {
						TextField(c, TextFieldProps{
							Key:         "input-custom-model-provider",
							Value:       &d.Provider,
							Label:       "Provider",
							Placeholder: "例如 openai / anthropic",
							Grow:        true,
							OnChange:    func(string) { d.markCustomModelEdited(); d.clearUpstreamModels(); d.modelItemsFor = "" },
						})
						pick := Button(c, ButtonOpts{
							Key: "custom-model-provider-catalog", Text: "目录", Variant: ButtonSecondary, Size: ControlSM,
							OnClick: func() {
								d.providerListOpen = !d.providerListOpen
								d.modelListOpen = false
							},
						})
						PopoverCard(c, pick, PopoverProps{
							Key: "custom-model-provider-popover", Open: &d.providerListOpen,
							Width: 320, MaxHeight: 380,
							OnDismiss: func() { d.providerListOpen = false; st.invalidate() },
						}, func() {
							searchList(c, searchListProps{
								Key:         "custom-model-provider-list",
								Label:       "搜索 Provider",
								Placeholder: "搜索 Provider…",
								Empty:       "无匹配 Provider",
								Items:       d.providerItems,
								State:       d.providerPicker,
								MaxHeight:   320,
								OnSelect: func(id string) {
									d.providerListOpen = false
									d.Provider = id
									if p, ok := models.Builtin(id); ok {
										d.BaseURL, d.API = p.BaseURL, p.API
									}
									// provider 变了，之前拉取的模型列表不再适用。
									d.clearUpstreamModels()
									d.modelItemsFor = ""
									if strings.TrimSpace(d.ModelID) != "" {
										d.fillFromCatalog()
									}
									st.invalidate()
								},
								OnDismiss:  func() { d.providerListOpen = false; st.invalidate() },
								Invalidate: st.invalidate,
							})
						})
					})
				})

				renderCustomModelField(c, "api-key", "API Key", func() {
					ui.Row(c.Key("custom-model-api-key-row")).FillWidth().Gap(Space2).AlignItems(ui.Center).Children(func() {
						TextField(c, TextFieldProps{
							Key:         "input-custom-model-api-key",
							Value:       &d.APIKey,
							Label:       "API Key",
							Placeholder: "sk-…（仅保存在本机）",
							Grow:        true,
							Password:    true,
							OnChange:    func(string) { d.markCustomModelEdited() },
						})
						Button(c, ButtonOpts{
							Key:      "custom-model-fetch",
							Text:     "拉取模型",
							Variant:  ButtonSecondary,
							Size:     ControlSM,
							Label:    "拉取上游模型列表",
							Tooltip:  "请求 Base URL 的 /v1/models，结果合并进「模型」候选列表",
							Loading:  ps.customModelFetchBusy(),
							Disabled: ps.customModelFetchBusy(),
							OnClick:  func() { ps.fetchUpstreamModels(st) },
						})
					})
				})
				if ps.customModelFetchBusy() {
					ui.Text(c, "拉取中…").FontSize(uiFont(TypeFootnote)).TextColor(ThemeSecondaryText(c))
				} else if d.FetchInfo != "" {
					ui.Text(c, d.FetchInfo).FontSize(uiFont(TypeFootnote)).TextColor(ThemeSuccess(c))
				}
				if d.FetchError != "" {
					ui.Text(c, d.FetchError).FontSize(uiFont(TypeFootnote)).TextColor(ThemeDanger(c))
				}

				renderCustomModelField(c, "model-id", "模型 ID *", func() {
					ui.Row(c.Key("custom-model-id-row")).FillWidth().Gap(Space2).AlignItems(ui.Center).Children(func() {
						TextField(c, TextFieldProps{
							Key:         "input-custom-model-id",
							Value:       &d.ModelID,
							Label:       "模型 ID",
							Placeholder: "例如 openai/gpt-5 或 my-model",
							Grow:        true,
							AutoFocus:   !d.providerListOpen && !d.modelListOpen,
							OnChange:    func(string) { d.markCustomModelEdited(); d.modelItemsFor = "" },
						})
						pick := Button(c, ButtonOpts{
							Key: "custom-model-id-catalog", Text: "模型", Variant: ButtonSecondary, Size: ControlSM,
							OnClick: func() {
								d.modelListOpen = !d.modelListOpen
								d.providerListOpen = false
							},
						})
						PopoverCard(c, pick, PopoverProps{
							Key: "custom-model-id-popover", Open: &d.modelListOpen,
							Width: 340, MaxHeight: 380,
							OnDismiss: func() { d.modelListOpen = false; st.invalidate() },
						}, func() {
							searchList(c, searchListProps{
								Key:         "custom-model-id-list",
								Label:       "搜索模型",
								Placeholder: "搜索模型 ID…",
								Empty:       "先选择 Provider",
								Items:       d.modelItems,
								State:       d.modelPicker,
								MaxHeight:   320,
								OnSelect: func(id string) {
									d.modelListOpen = false
									d.ModelID = id
									d.fillFromCatalog()
									st.invalidate()
								},
								OnDismiss:  func() { d.modelListOpen = false; st.invalidate() },
								Invalidate: st.invalidate,
							})
						})
						Button(c, ButtonOpts{
							Key: "custom-model-fill", Text: "从目录填充", Variant: ButtonSecondary, Size: ControlSM,
							OnClick: func() { d.fillFromCatalog(); st.invalidate() },
						})
					})
				})

				if d.Filled != "" {
					ui.Text(c, d.Filled).FontSize(uiFont(TypeFootnote)).TextColor(ThemeSuccess(c))
				}

				renderCustomModelField(c, "display-name", "显示名", func() {
					TextField(c, TextFieldProps{
						Key:         "input-custom-model-name",
						Value:       &d.DisplayName,
						Label:       "显示名",
						Placeholder: "留空则显示模型 ID",
						FillWidth:   true,
						OnChange:    func(string) { d.markCustomModelEdited() },
					})
				})

				ui.Row(c.Key("custom-model-specs")).FillWidth().Gap(Space3).Children(func() {
					renderCustomModelField(c, "context-limit", "上下文上限", func() {
						TextField(c, TextFieldProps{
							Key:         "input-custom-model-context",
							Value:       &d.ContextLimit,
							Label:       "上下文上限",
							Placeholder: "token 数，例如 200000",
							FillWidth:   true,
							OnChange:    func(string) { d.markCustomModelEdited() },
						})
					})
					renderCustomModelField(c, "max-tokens", "最大输出", func() {
						TextField(c, TextFieldProps{
							Key:         "input-custom-model-max-tokens",
							Value:       &d.MaxTokens,
							Label:       "最大输出",
							Placeholder: "token 数，例如 16384",
							FillWidth:   true,
							OnChange:    func(string) { d.markCustomModelEdited() },
						})
					})
				})

				ui.Row(c.Key("custom-model-caps")).FillWidth().Gap(Space4).Children(func() {
					ui.Column(c.Key("custom-model-reasoning")).Grow(1).Gap(Space1).Children(func() {
						Switch(c, "switch-custom-model-reasoning", &d.Reasoning, "支持推理", func(bool) { d.markCustomModelEdited() })
					})
					ui.Column(c.Key("custom-model-image")).Grow(1).Gap(Space1).Children(func() {
						Switch(c, "switch-custom-model-image", &d.ImageInput, "图像输入", func(bool) { d.markCustomModelEdited() })
					})
				})

				ui.Text(c, "每百万 tokens 成本（$）").FontSize(uiFont(TypeFootnote)).TextColor(ThemeSecondaryText(c))
				ui.Row(c.Key("custom-model-cost-io")).FillWidth().Gap(Space3).Children(func() {
					renderCustomModelField(c, "cost-input", "输入", func() {
						TextField(c, TextFieldProps{Key: "input-custom-model-cost-input", Value: &d.CostInput, Label: "输入成本", Placeholder: "3", FillWidth: true, OnChange: func(string) { d.markCustomModelEdited() }})
					})
					renderCustomModelField(c, "cost-output", "输出", func() {
						TextField(c, TextFieldProps{Key: "input-custom-model-cost-output", Value: &d.CostOutput, Label: "输出成本", Placeholder: "15", FillWidth: true, OnChange: func(string) { d.markCustomModelEdited() }})
					})
				})
				ui.Row(c.Key("custom-model-cost-cache")).FillWidth().Gap(Space3).Children(func() {
					renderCustomModelField(c, "cost-cache-read", "缓存读", func() {
						TextField(c, TextFieldProps{Key: "input-custom-model-cost-cache-read", Value: &d.CostCacheRead, Label: "缓存读成本", Placeholder: "0.3", FillWidth: true, OnChange: func(string) { d.markCustomModelEdited() }})
					})
					renderCustomModelField(c, "cost-cache-write", "缓存写", func() {
						TextField(c, TextFieldProps{Key: "input-custom-model-cost-cache-write", Value: &d.CostCacheWrite, Label: "缓存写成本", Placeholder: "3.75", FillWidth: true, OnChange: func(string) { d.markCustomModelEdited() }})
					})
				})

				ui.Row(c.Key("custom-model-endpoint")).FillWidth().Gap(Space3).Children(func() {
					renderCustomModelField(c, "base-url", "Base URL", func() {
						TextField(c, TextFieldProps{Key: "input-custom-model-base-url", Value: &d.BaseURL, Label: "Base URL", Placeholder: "留空则跟随 provider", FillWidth: true, OnChange: func(string) { d.markCustomModelEdited() }})
					})
					renderCustomModelField(c, "api", "API", func() {
						TextField(c, TextFieldProps{Key: "input-custom-model-api", Value: &d.API, Label: "API", Placeholder: "留空则跟随 provider", FillWidth: true, OnChange: func(string) { d.markCustomModelEdited() }})
					})
				})
			})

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

// markCustomModelEdited 清除上一次目录填充的提示；用户开始手改后不再声称值来自目录。
func (d *customModelDialogState) markCustomModelEdited() {
	d.Filled = ""
	d.Error = ""
}

// clearUpstreamModels 丢弃「拉取模型」的结果与反馈：provider 变了，旧列表不再适用。
func (d *customModelDialogState) clearUpstreamModels() {
	d.UpstreamModels = nil
	d.FetchError = ""
	d.FetchInfo = ""
}

// renderCustomModelField 渲染弹窗里的带标签输入项。
func renderCustomModelField(c *ui.Context, key, label string, body func()) {
	ui.Column(c.Key(key)).Gap(Space1).FillWidth().Grow(1).Children(func() {
		ui.Text(c, label).FontSize(uiFont(TypeFootnote)).TextColor(ThemeSecondaryText(c))
		body()
	})
}
