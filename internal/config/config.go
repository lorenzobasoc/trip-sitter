package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
)

type Config struct {
	BaseRef   string            `json:"base_ref"`   // default "HEAD"
	CopyFiles []string          `json:"copy_files"` // es. [".env"]
	Headers   map[string]string `json:"headers"`    // aggiunti a ogni richiesta
	Backend   Backend           `json:"backend"`
	Frontend  Frontend          `json:"frontend"`
	Reviewer  Reviewer          `json:"reviewer"`
}

type Reviewer struct {
	Command  string `json:"command"`  // default "claude -p --output-format json --allowedTools Read,Grep,Glob"
	Disabled bool   `json:"disabled"` // true: niente revisore AI
}

type Backend struct {
	Dir string `json:"dir"` // "backend": è anche il prefisso per lo smistamento
	// Env: variabili per reset_db, avvio e generazione; vincono sull'ambiente. Es. una sorgente dati fissa, non quella viva.
	Env         map[string]string `json:"env"`
	Start       string            `json:"start"`        // "uvicorn app.main:app --port {port}"
	ResetDB     string            `json:"reset_db"`     // "python seed.py", eseguito in Dir
	Health      string            `json:"health"`       // "/health"
	OpenAPI     string            `json:"openapi"`      // "/openapi.json"
	Port        int               `json:"port"`         // default 18080
	MaxExamples int               `json:"max_examples"` // default 5
}

type Frontend struct {
	Dir        string `json:"dir"`        // "frontend"
	Components string `json:"components"` // "src/components"
	Ports      [2]int `json:"ports"`      // default [18101, 18102]: base, head
}

// FileName è il nome del file di configurazione nella root del progetto.
const FileName = ".trip-sitter.json"

// Load legge <projectDir>/.trip-sitter.json e applica i default.
func Load(projectDir string) (Config, error) {
	cfgPath := filepath.Join(projectDir, FileName)
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return Config{}, fmt.Errorf("config %s: %w", cfgPath, err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("config %s non valida: %w", cfgPath, err)
	}
	if cfg.BaseRef == "" {
		cfg.BaseRef = "HEAD"
	}
	// "frontend/" e "./frontend" devono essere la stessa cartella per i confronti con i prefissi.
	if cfg.Backend.Dir != "" {
		cfg.Backend.Dir = path.Clean(cfg.Backend.Dir)
	}
	if cfg.Frontend.Dir != "" {
		cfg.Frontend.Dir = path.Clean(cfg.Frontend.Dir)
	}
	if cfg.Backend.Health == "" {
		cfg.Backend.Health = "/health"
	}
	if cfg.Backend.OpenAPI == "" {
		cfg.Backend.OpenAPI = "/openapi.json"
	}
	if cfg.Backend.Port == 0 {
		cfg.Backend.Port = 18080
	}
	if cfg.Backend.MaxExamples == 0 {
		cfg.Backend.MaxExamples = 5
	}
	if cfg.Frontend.Ports == [2]int{} {
		cfg.Frontend.Ports = [2]int{18101, 18102}
	}
	if cfg.Reviewer.Command == "" {
		cfg.Reviewer.Command = "claude -p --output-format json --allowedTools Read,Grep,Glob"
	}
	return cfg, nil
}
