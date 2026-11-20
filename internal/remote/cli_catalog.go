package remote

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"pigo/internal/providers/loginenv"
	"pigo/internal/providers/pi"
	"pigo/internal/remote/wire"
	"pigo/internal/startuptrace"
)

const (
	// cliCatalogFreshness 是 CLI 目录成功拉取后多久重新读取。
	cliCatalogFreshness = 6 * time.Hour
	// cliCatalogRetry 是拉取失败（找不到 CLI、未登录、超时）后再次尝试的间隔。
	cliCatalogRetry = 10 * time.Minute
)

// cliCatalog 缓存某个 CLI provider 的账号模型目录：读取时立即返回已缓存的目录，
// 缺失或过期时起一次后台探测；探测期间沿用旧目录，一行旧目录都没有时返回空，
// 由调用方给占位行，等目录落地后由上层再取一次。
type cliCatalog struct {
	mu        sync.Mutex
	models    []wire.ProviderModel
	fetchedAt time.Time
	failedAt  time.Time
	fetching  bool
	fetchGen  uint64
	// gen 是失效代数：invalidate 时加一，正在拉取的协程发现代数变了就丢弃这批结果
	// 重新拉取，避免“作废前发出的请求”把新目录顶掉、导致又要等一整个新鲜期。
	gen uint64
}

func (c *cliCatalog) get(fetch func(context.Context) ([]wire.ProviderModel, error)) []wire.ProviderModel {
	c.mu.Lock()
	stale := len(c.models) == 0 || time.Since(c.fetchedAt) >= cliCatalogFreshness
	retryOK := c.failedAt.IsZero() || time.Since(c.failedAt) >= cliCatalogRetry
	if stale && retryOK && !c.fetching {
		c.fetching = true
		c.fetchGen = c.gen
		go c.refresh(fetch, c.gen)
	}
	models := append([]wire.ProviderModel(nil), c.models...)
	c.mu.Unlock()
	return models
}

func (c *cliCatalog) snapshot() []wire.ProviderModel {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]wire.ProviderModel(nil), c.models...)
}

func (c *cliCatalog) refresh(fetch func(context.Context) ([]wire.ProviderModel, error), gen uint64) {
	models, err := safeCatalogFetch(context.Background(), fetch)
	c.mu.Lock()
	if c.gen != gen {
		// 拉取期间目录被作废：这批结果来自旧配置，直接作废并立刻按当前代数重拉一次。
		start := c.fetchGen != c.gen
		if start {
			c.fetching, c.fetchGen = true, c.gen
		}
		next := c.gen
		c.mu.Unlock()
		if start {
			go c.refresh(fetch, next)
		}
		return
	}
	c.fetching = false
	if err != nil || len(models) == 0 {
		c.failedAt = time.Now()
	} else {
		c.models, c.fetchedAt, c.failedAt = models, time.Now(), time.Time{}
	}
	c.mu.Unlock()
}

func safeCatalogFetch(ctx context.Context, fetch func(context.Context) ([]wire.ProviderModel, error)) (models []wire.ProviderModel, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("获取模型目录 panic：%v", r)
			log.Print(err)
		}
	}()
	return fetch(ctx)
}

// invalidate 让下一次读取重新拉取：清掉时间戳、作废在途结果，并立即起一次后台拉取，
// 使新目录尽快落地（调用方之后的读取就能拿到）。fetch 由调用方给出，便于测试替换。
func (c *cliCatalog) invalidate(fetch func(context.Context) ([]wire.ProviderModel, error)) {
	c.mu.Lock()
	c.gen++
	c.fetchedAt = time.Time{}
	c.failedAt = time.Time{}
	start := !c.fetching
	if start {
		c.fetching = true
		c.fetchGen = c.gen
	}
	gen := c.gen
	c.mu.Unlock()
	if start {
		go c.refresh(fetch, gen)
	}
}

// reload 强制重拉目录，期间旧的后台请求不能覆盖结果。
func (c *cliCatalog) reload(ctx context.Context, fetch func(context.Context) ([]wire.ProviderModel, error)) error {
	c.mu.Lock()
	c.gen++
	gen := c.gen
	c.fetching, c.fetchGen = true, gen
	c.mu.Unlock()
	models, err := safeCatalogFetch(ctx, fetch)
	if err == nil {
		err = ctx.Err()
	}
	if err == nil && len(models) == 0 {
		err = errors.New("模型目录为空")
	}
	c.mu.Lock()
	if c.gen != gen {
		start := c.fetchGen != c.gen
		if start {
			c.fetching, c.fetchGen = true, c.gen
		}
		next := c.gen
		c.mu.Unlock()
		if start {
			go c.refresh(fetch, next)
		}
		return errors.New("刷新期间模型目录已变更")
	}
	c.fetching = false
	if err != nil {
		c.failedAt = time.Now()
	} else {
		c.models, c.fetchedAt, c.failedAt = models, time.Now(), time.Time{}
	}
	c.mu.Unlock()
	return err
}

var piCatalog cliCatalog

// InvalidatePiCatalog 作废 pi 模型目录并立即后台重拉（用户在设置里改了 pi 的配置后调用）：
// 下一次读取就能拿到新目录，不用再等一次冷启动。
func InvalidatePiCatalog() {
	piCatalog.invalidate(fetchPiModels)
}

// cliCatalogModels 返回 pi 的账号模型目录；尚未取到时返回 nil。
func cliCatalogModels(provider string) []wire.ProviderModel {
	if provider == "pi" {
		return piCatalog.get(fetchPiModels)
	}
	return nil
}

func fetchPiModels(ctx context.Context) ([]wire.ProviderModel, error) {
	return fetchPiModelsWithBinary(ctx, "")
}

func fetchPiModelsWithBinary(ctx context.Context, binary string) ([]wire.ProviderModel, error) {
	if binary == "" {
		binary = pi.DefaultBinary
	}
	bin, err := loginenv.LookPath(binary)
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	for _, kv := range loginenv.Environ() {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	models, err := pi.ListModels(ctx, bin, env, loginenv.HomeDirectory())
	if err != nil {
		return nil, err
	}
	rows := withDefaultRow(piModelRows(models))
	startuptrace.Mark("providers: pi models ready")
	return rows, nil
}

// piModelRows 把 pi 的模型目录转成协议行：档位原样带过去（Efforts），
// 默认档位只在 pi 给出非空值时下发，供界面渲染推理强度卡片；
// 上下文窗口已知时带上，界面据此画上下文占用圆环。
func piModelRows(models []pi.Model) []wire.ProviderModel {
	out := make([]wire.ProviderModel, 0, len(models))
	for _, m := range models {
		row := wire.ProviderModel{ID: m.ID, Name: m.Name, Detail: optionalString(m.Provider), Efforts: m.ThinkingLevels, IsDefault: m.IsDefault}
		if m.ContextWindow > 0 {
			row.ContextLimit = m.ContextWindow
		}
		if m.DefaultThinking != "" {
			row.DefaultEffort = stringPtr(m.DefaultThinking)
		}
		out = append(out, row)
	}
	return out
}

// withDefaultRow 保证目录里有且只有一行默认：CLI 没标出当前模型时，在最前面补“默认”占位行
// （选它不传 --model，由 CLI 用自己的默认模型）。
func withDefaultRow(models []wire.ProviderModel) []wire.ProviderModel {
	for _, m := range models {
		if m.IsDefault {
			return models
		}
	}
	return append([]wire.ProviderModel{placeholderModel()}, models...)
}
