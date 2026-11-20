package frontdesk

import (
	"errors"

	"pigo/internal/agent/llm"
	"pigo/internal/apisource"
	"pigo/internal/config"
)

// ErrNoModel 表示没有可用的前台模型。
var ErrNoModel = errors.New("没有可用的前台模型")

// Sources 提供模型来源和凭据。
type Sources interface {
	Resolve() []apisource.Source
	Secrets() config.SecretStore
}

// ClientFor 根据来源创建模型客户端。
func ClientFor(src apisource.Source, secrets config.SecretStore) (llm.Client, string, error) {
	model := autoModel(src)
	if model == "" || src.Kind == "" {
		return nil, "", ErrNoModel
	}
	key := src.APIKey(secrets)
	return apisource.NewClient(src, key, model, apisource.ClientOptions{}), model, nil
}
