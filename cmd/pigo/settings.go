package main

import (
	"fmt"
	"os"

	"pigo/internal/config"
)

type flagValues struct {
	Provider string
	Mode     string
	PiBin    string
}

type settings struct {
	Provider string
	Mode     string
	PiBin    string
}

func resolveSettings(cfg config.Config, setFlags map[string]bool, flags flagValues) settings {
	s := settings{
		Provider: cfg.Models.Provider,
		Mode:     cfg.Permissions.Mode,
		PiBin:    cfg.Providers.Pi.Bin,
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
	}

	// 产品只支持 pi：配置里遗留的其他智能体一律按 pi 启动。
	if s.Provider != "memory" {
		s.Provider = "pi"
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
