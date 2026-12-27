// ==============================================================================
// sunRayPM CLI Client & Terminal Developer Tool
//
// Copyright (c) 2026 sunRayPM Contributors & Kai Ali Kutsalcan.
// All rights reserved.
//
// Licensed under the MIT License. See LICENSE file in the repository root.
//
// ARCHITECTURAL REMARKS:
// This application is a thin, open-source client-side interface designed
// for interacting with the sunRayPM REST API using Unix/Linux standard paradigms.
// All scheduling leveling calculations, database states, and sensitive tenant
// workflows remain securely isolated on remote sunRayPM server environments.
// ==============================================================================

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

const AppVersion = "v0.4.0"

// Config holds CLI configuration persisted in ~/.sunraypm/config.json
type Config struct {
	BaseURL   string `json:"base_url"`
	Token     string `json:"token"`
	SpaceID   string `json:"space_id"`
	UserEmail string `json:"user_email,omitempty"`
}

// PathContext tracks virtual filesystem breadcrumbs
type PathContext struct {
	ActiveSpace  *SpaceInfo
	ActiveParent *Task
}

func (p *PathContext) Breadcrumb() string {
	if p.ActiveSpace == nil {
		return "/"
	}
	org := p.ActiveSpace.TenantName
	if org == "" {
		org = "Workspace"
	}
	path := fmt.Sprintf("/%s/%s", org, p.ActiveSpace.Name)
	if p.ActiveParent != nil {
		path += fmt.Sprintf("/%s", p.ActiveParent.DisplayTitle())
	}
	return path
}

func (p *PathContext) Prompt() string {
	if p.ActiveSpace == nil {
		return fmt.Sprintf("%ssunray%s %s(/)%s❯ ", colorGold, colorReset, colorGray, colorCyan)
	}
	scope := shorten(p.ActiveSpace.Name, 16)
	if p.ActiveParent != nil {
		scope += ":" + shorten(p.ActiveParent.DisplayTitle(), 12)
	}
	return fmt.Sprintf("%ssunray%s %s[%s]%s%s❯%s ", colorGold, colorReset, colorCyan, scope, colorReset, colorGold, colorReset)
}

func getConfigFile() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	dir := filepath.Join(home, ".sunraypm")
	_ = os.MkdirAll(dir, 0700)

	newFile := filepath.Join(dir, "config.json")

	// Automatically migrate legacy ~/.sunray/config.json if existing
	legacyFile := filepath.Join(home, ".sunray", "config.json")
	if _, err := os.Stat(newFile); os.IsNotExist(err) {
		if legData, err := os.ReadFile(legacyFile); err == nil {
			_ = os.WriteFile(newFile, legData, 0600)
		}
	}

	return newFile
}

func loadStoredConfig() Config {
	cfg := Config{
		BaseURL: "https://api.sunraypm.com",
	}
	file := getConfigFile()
	data, err := os.ReadFile(file)
	if err == nil {
		_ = json.Unmarshal(data, &cfg)
	}
	if cfg.BaseURL == "" || cfg.BaseURL == "http://localhost:8080" || cfg.BaseURL == "https://sunraypm.com" {
		cfg.BaseURL = "https://api.sunraypm.com"
	}
	return cfg
}

func saveConfig(cfg Config) error {
	file := getConfigFile()
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(file, data, 0600)
}

func getConfig() Config {
	cfg := loadStoredConfig()
	if envURL := os.Getenv("SUNRAYPM_API_URL"); envURL != "" {
		cfg.BaseURL = envURL
	} else if envURL := os.Getenv("SUNRAY_API_URL"); envURL != "" {
		cfg.BaseURL = envURL
	}

	if envToken := os.Getenv("SUNRAYPM_TOKEN"); envToken != "" {
		cfg.Token = envToken
	} else if envToken := os.Getenv("SUNRAY_TOKEN"); envToken != "" {
		cfg.Token = envToken
	}

	if envSpace := os.Getenv("SUNRAYPM_SPACE_ID"); envSpace != "" {
		cfg.SpaceID = envSpace
	} else if envSpace := os.Getenv("SUNRAY_SPACE_ID"); envSpace != "" {
		cfg.SpaceID = envSpace
	}
	return cfg
}

// saveSpace remembers the workspace for the next start. Nothing else is saved, so that a token or
// server from the environment does not end up in the file.
func saveSpace(cfg *Config, spaceID string) {
	cfg.SpaceID = spaceID
	stored := loadStoredConfig()
	stored.SpaceID = spaceID
	if err := saveConfig(stored); err != nil {
		fail("Remembering the workspace: %v", err)
	}
}

// enterStoredSpace goes to the workspace that was used last, if it still exists.
func enterStoredSpace(cfg Config, pctx *PathContext) error {
	*pctx = PathContext{}
	if cfg.SpaceID == "" {
		return nil
	}
	spaces, err := fetchAllSpaces(cfg)
	for _, space := range spaces {
		if space.ID == cfg.SpaceID {
			pctx.ActiveSpace = &space
		}
	}
	return err
}

func main() {
	setUpColors()
	cfg, pctx := getConfig(), &PathContext{}
	args := os.Args[1:]
	if len(args) == 0 {
		startShell(&cfg)
		return
	}
	if command := findCommand(args[0]); command == nil || !command.isLocal {
		if err := enterStoredSpace(cfg, pctx); err != nil {
			fail("%v", err)
			os.Exit(exitCode)
		}
	}
	runCommand(&cfg, pctx, args)
	os.Exit(exitCode)
}
