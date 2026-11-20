package remote

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"

	"pigo/internal/remote/wire"
)

// RefreshProviderModels 强制更新所有可用供应商支持动态读取的模型目录。
func (b *MemoryBackend) RefreshProviderModels(ctx context.Context) error {
	b.mu.Lock()
	harnesses := make(map[string]interface{}, len(b.harnesses))
	for id, h := range b.harnesses {
		harnesses[id] = h
	}
	b.mu.Unlock()

	var wg sync.WaitGroup
	var mu sync.Mutex
	var failed []string
	for id, h := range harnesses {
		if rep, ok := h.(availabilityReporter); ok {
			if available, _ := rep.Available(); !available {
				continue
			}
		}
		binary := ""
		if source, ok := h.(interface{ CatalogBinary() string }); ok {
			binary = source.CatalogBinary()
		}
		var refresh func(context.Context) error
		switch id {
		case "pigo":
			refresh = func(context.Context) error { return nil }
		case "pi":
			refresh = func(ctx context.Context) error {
				return piCatalog.reload(ctx, func(ctx context.Context) ([]wire.ProviderModel, error) {
					return fetchPiModelsWithBinary(ctx, binary)
				})
			}
		default:
			if r, ok := h.(interface{ RefreshModels(context.Context) error }); ok {
				refresh = r.RefreshModels
			}
		}
		if refresh == nil {
			continue
		}
		name := providerDisplayName(id)
		if named, ok := h.(interface{ DisplayName() string }); ok && named.DisplayName() != "" {
			name = named.DisplayName()
		}
		wg.Add(1)
		go func(name string, refresh func(context.Context) error) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					log.Printf("供应商 %s 刷新模型 panic：%v", name, r)
					mu.Lock()
					failed = append(failed, name)
					mu.Unlock()
				}
			}()
			if err := refresh(ctx); err != nil {
				mu.Lock()
				failed = append(failed, name)
				mu.Unlock()
			}
		}(name, refresh)
	}
	wg.Wait()
	if len(failed) != 0 {
		sort.Strings(failed)
		return fmt.Errorf("以下供应商刷新失败：%s", strings.Join(failed, "、"))
	}
	return nil
}
