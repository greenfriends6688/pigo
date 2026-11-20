package main

import (
	"fmt"
	"net"
	"os"
	"strconv"

	"pigo/internal/config"
)

type flagValues struct {
	Provider string
	Mode     string
	PiBin    string
	Listen   string
	Port     int
}

type settings struct {
	Provider   string
	Mode       string
	PiBin      string
	ListenAddr string
	ExtraHosts []string
}

// validateProvider 校验启动用的智能体：服务端只支持 pi，memory 仅供测试与回显。
func validateProvider(provider string, cfg config.Config, secrets config.SecretStore) error {
	switch provider {
	case "memory", "pi", "":
		return nil
	}
	return fmt.Errorf("unsupported provider %q: 服务端只支持 pi", provider)
}

func resolveSettings(cfg config.Config, setFlags map[string]bool, flags flagValues) settings {
	s := settings{
		Provider:   cfg.Models.Provider,
		Mode:       cfg.Permissions.Mode,
		PiBin:      cfg.Providers.Pi.Bin,
		ListenAddr: cfg.Remote.Listen,
		ExtraHosts: cfg.Remote.ExtraHosts,
	}

	if setFlags != nil {
		if setFlags["provider"] {
			s.Provider = flags.Provider
		}
		if setFlags["mode"] {
			s.Mode = flags.Mode
		}
		if setFlags["pi-bin"] {
			s.PiBin = flags.PiBin
		}
		if setFlags["listen"] {
			s.ListenAddr = flags.Listen
		}
	}

	// 产品只支持 pi：配置里遗留的其他智能体一律按 pi 启动。
	if s.Provider != "memory" {
		s.Provider = "pi"
	}

	if s.ListenAddr == "" {
		s.ListenAddr = config.DefaultRemoteListen
	}

	// 如果指定了 port 参数，覆盖 listen 的端口
	if flags.Port > 0 {
		host, _, err := net.SplitHostPort(s.ListenAddr)
		if err != nil {
			host = "127.0.0.1"
		}
		s.ListenAddr = net.JoinHostPort(host, strconv.Itoa(flags.Port))
	}

	if s.PiBin == "" {
		s.PiBin = "pi"
	}

	return s
}

func loadSettings(dataDir string, setFlags map[string]bool, flags flagValues) (config.Config, settings, error) {
	cfg, err := config.Load(dataDir)
	if err != nil {
		return config.Config{}, settings{}, fmt.Errorf("load config from %s: %w", config.ConfigPath(dataDir), err)
	}
	config.ApplyEnv(&cfg, os.LookupEnv)
	if err := config.Validate(cfg); err != nil {
		return config.Config{}, settings{}, fmt.Errorf("validate config: %w", err)
	}
	return cfg, resolveSettings(cfg, setFlags, flags), nil
}
