package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

var releaseVersion = "1.0.24-linux"

var koreanUI = detectKorean()

func detectKorean() bool {
	if override := strings.ToLower(strings.TrimSpace(os.Getenv("FINAL_FUSION_LANGUAGE"))); override != "" {
		return strings.HasPrefix(override, "ko")
	}
	for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if value := os.Getenv(key); value != "" {
			return strings.HasPrefix(strings.ToLower(value), "ko")
		}
	}
	return false
}

func tr(ko, en string) string {
	if koreanUI {
		return ko
	}
	return en
}

// Settings holds user preferences persisted under ~/.config/Final Fusion/linux-settings.json.
type Settings struct {
	SettingsVersion  int    `json:"settingsVersion"`  // 2 = Mac parity defaults (60fps Medium)
	Resolution       int    `json:"resolution"`       // 0=low, 1=medium, 2=high, 3=native
	ScreenBorder     bool   `json:"screenBorder"`     // false=fill, true=small margin (matching Mac screenEdge)
	Keyboard         string `json:"keyboard"`         // "auto", "mac", "pc"
	PlaysAudio       bool   `json:"playsAudio"`       // true
	SharesClipboard  bool   `json:"sharesClipboard"`  // true
	GrabShortcuts    bool   `json:"grabShortcuts"`    // true (X11 XGrabKeyboard in fullscreen)
	TrackpadGestures bool   `json:"trackpadGestures"` // true (evdev multitouch)
	Diagnostics      bool   `json:"diagnostics"`      // true
	RemoteTuning     bool   `json:"remoteTuning"`     // false
	Fullscreen       bool   `json:"fullscreen"`       // true
	AutoReconnect    bool   `json:"autoReconnect"`    // true
}

func defaultSettings() Settings {
	return Settings{
		SettingsVersion:  2,
		Resolution:       ResMedium, // Matches Mac Viewer.swift default (60 fps smooth)
		ScreenBorder:     false,
		Keyboard:         "auto",
		PlaysAudio:       true,
		SharesClipboard:  true,
		GrabShortcuts:    true,
		TrackpadGestures: true,
		Diagnostics:      true,
		RemoteTuning:     false,
		Fullscreen:       true,
		AutoReconnect:    true,
	}
}

func configDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		home, herr := os.UserHomeDir()
		if herr != nil {
			return "", err
		}
		base = filepath.Join(home, ".config")
	}
	dir := filepath.Join(base, "Final Fusion")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	return dir, nil
}

func loadSettings() Settings {
	s := defaultSettings()
	dir, err := configDir()
	if err != nil {
		return s
	}
	raw, err := os.ReadFile(filepath.Join(dir, "linux-settings.json"))
	if err != nil {
		return s
	}
	s.SettingsVersion = 0
	_ = json.Unmarshal(raw, &s)
	if s.SettingsVersion < 2 {
		// Upgrade v1 (which defaulted to 30fps Native) to Mac-matching 60fps Medium default.
		s.Resolution = ResMedium
		s.SettingsVersion = 2
	}
	if s.Resolution < ResLow || s.Resolution > ResNative {
		s.Resolution = ResMedium
	}
	if s.Keyboard != "auto" && s.Keyboard != "mac" && s.Keyboard != "pc" {
		s.Keyboard = "auto"
	}
	return s
}

func saveSettings(s Settings) {
	dir, err := configDir()
	if err != nil {
		return
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return
	}
	path := filepath.Join(dir, "linux-settings.json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0600); err == nil {
		_ = os.Rename(tmp, path)
	}
}
