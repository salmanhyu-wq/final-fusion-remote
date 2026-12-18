package main

/*
#cgo pkg-config: gtk+-3.0
#include <stdlib.h>
#include "ui_gtk.h"
*/
import "C"
import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"sync"
	"time"
	"unsafe"
)

func bytesReader(b []byte) *bytes.Reader { return bytes.NewReader(b) }

type gtkController struct {
	mu          sync.Mutex
	profilePath string
	child       *exec.Cmd
}

var uiCtrl = &gtkController{}

func settingsToC(s Settings) C.FFUISettings {
	kb := 0
	if s.Keyboard == "mac" {
		kb = 1
	} else if s.Keyboard == "pc" {
		kb = 2
	}
	b2i := func(v bool) C.int {
		if v {
			return 1
		}
		return 0
	}
	return C.FFUISettings{
		resolution:        C.int(s.Resolution),
		screen_border:     b2i(s.ScreenBorder),
		keyboard_idx:      C.int(kb),
		plays_audio:       b2i(s.PlaysAudio),
		shares_clipboard:  b2i(s.SharesClipboard),
		grab_shortcuts:    b2i(s.GrabShortcuts),
		trackpad_gestures: b2i(s.TrackpadGestures),
		diagnostics:       b2i(s.Diagnostics),
		remote_tuning:     b2i(s.RemoteTuning),
		fullscreen:        b2i(s.Fullscreen),
		auto_reconnect:    b2i(s.AutoReconnect),
	}
}

func settingsFromC(c C.FFUISettings) Settings {
	kb := "auto"
	if c.keyboard_idx == 1 {
		kb = "mac"
	} else if c.keyboard_idx == 2 {
		kb = "pc"
	}
	return Settings{
		SettingsVersion:  2,
		Resolution:       int(c.resolution),
		ScreenBorder:     c.screen_border != 0,
		Keyboard:         kb,
		PlaysAudio:       c.plays_audio != 0,
		SharesClipboard:  c.shares_clipboard != 0,
		GrabShortcuts:    c.grab_shortcuts != 0,
		TrackpadGestures: c.trackpad_gestures != 0,
		Diagnostics:      c.diagnostics != 0,
		RemoteTuning:     c.remote_tuning != 0,
		Fullscreen:       c.fullscreen != 0,
		AutoReconnect:    c.auto_reconnect != 0,
	}
}

func gtkSetStatus(msg, tone string) {
	cMsg := C.CString(msg)
	cTone := C.CString(tone)
	defer C.free(unsafe.Pointer(cMsg))
	defer C.free(unsafe.Pointer(cTone))
	C.ff_gtk_set_status(cMsg, cTone)
}

func gtkSetPairingCode(code string) {
	cCode := C.CString(code)
	defer C.free(unsafe.Pointer(cCode))
	C.ff_gtk_set_pairing_code(cCode)
}

func gtkSetActive(active bool) {
	v := C.int(0)
	if active {
		v = 1
	}
	C.ff_gtk_set_connected_state(v)
}

func gtkSetResolution(res int) {
	C.ff_gtk_set_resolution(C.int(res))
}

//export goOnSettingsChanged
func goOnSettingsChanged(cs C.FFUISettings) {
	saveSettings(settingsFromC(cs))
}

//export goOnConnectClicked
func goOnConnectClicked(cs C.FFUISettings) {
	s := settingsFromC(cs)
	saveSettings(s)
	go uiCtrl.startSession(s)
}

//export goOnDisconnectClicked
func goOnDisconnectClicked() {
	go uiCtrl.stopSession()
}

//export goOnCheckUpdateClicked
func goOnCheckUpdateClicked() {
	go uiCtrl.checkUpdate()
}

//export goOnCopyHelpClicked
func goOnCopyHelpClicked() {
	go func() {
		lw, lh, pw, ph := QueryScreenSize()
		s := loadSettings()
		report := map[string]any{
			"platform":     "linux-x86_64",
			"version":      releaseVersion,
			"keyboard":     DetectHardwareKeyboard(),
			"logicalSize":  []int{lw, lh},
			"physicalSize": []int{pw, ph},
			"resolution":   s.Resolution,
			"vaDriver":     os.Getenv("LIBVA_DRIVER_NAME"),
			"sessionType":  os.Getenv("XDG_SESSION_TYPE"),
		}
		raw, _ := json.MarshalIndent(report, "", "  ")
		cmd := exec.Command("xclip", "-selection", "clipboard", "-t", "UTF8_STRING", "-i")
		cmd.Stdin = bufio.NewReader(bytesReader(raw))
		if err := cmd.Run(); err == nil {
			gtkSetStatus(tr("도움말(진단 정보)을 클립보드에 복사했어요.", "Copied diagnostics to clipboard."), "success")
		} else {
			gtkSetStatus(tr("클립보드 복사 도구(xclip)가 필요해요.", "Install xclip to copy help."), "attention")
		}
	}()
}

//export goOnWindowClosed
func goOnWindowClosed() {
	uiCtrl.stopSession()
}

func (c *gtkController) startSession(s Settings) {
	c.mu.Lock()
	if c.child != nil {
		c.mu.Unlock()
		return
	}
	execPath, err := os.Executable()
	if err != nil {
		c.mu.Unlock()
		gtkSetStatus(err.Error(), "error")
		return
	}
	args := []string{"--session"}
	if c.profilePath != "" {
		args = append(args, "--profile", c.profilePath)
	}
	cmd := exec.Command(execPath, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		c.mu.Unlock()
		gtkSetStatus(err.Error(), "error")
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		c.mu.Unlock()
		gtkSetStatus(err.Error(), "error")
		return
	}
	if err := cmd.Start(); err != nil {
		c.mu.Unlock()
		gtkSetStatus(err.Error(), "error")
		return
	}
	c.child = cmd
	c.mu.Unlock()

	gtkSetActive(true)
	gtkSetPairingCode("")
	gtkSetStatus(tr("연결을 시작하는 중…", "Starting session…"), "busy")

	raw, _ := json.Marshal(s)
	_, _ = stdin.Write(append(raw, '\n'))
	_ = stdin.Close()

	scanner := bufio.NewScanner(stdout)
	lastMsg := ""
	for scanner.Scan() {
		var ev SessionEvent
		if json.Unmarshal(scanner.Bytes(), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "status":
			lastMsg = ev.Message
			gtkSetStatus(ev.Message, ev.Tone)
		case "pairing":
			lastMsg = ev.Message
			gtkSetPairingCode(ev.Code)
			gtkSetStatus(ev.Message, ev.Tone)
		case "connected":
			lastMsg = ev.Message
			gtkSetPairingCode("")
			gtkSetStatus(ev.Message, ev.Tone)
		case "resolution":
			gtkSetResolution(ev.Res)
			gtkSetStatus(ev.Message, ev.Tone)
		case "ended":
			lastMsg = ev.Message
		}
	}
	_ = cmd.Wait()

	c.mu.Lock()
	if c.child == cmd {
		c.child = nil
	}
	c.mu.Unlock()

	gtkSetPairingCode("")
	gtkSetActive(false)
	if lastMsg == "" {
		lastMsg = tr("연결을 끝냈어요.", "Disconnected.")
	}
	gtkSetStatus(lastMsg, "idle")
}

func (c *gtkController) stopSession() {
	c.mu.Lock()
	cmd := c.child
	c.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Signal(os.Interrupt)
	}
}

func (c *gtkController) checkUpdate() {
	c.mu.Lock()
	if c.child != nil {
		c.mu.Unlock()
		return
	}
	profilePath := c.profilePath
	c.mu.Unlock()

	execPath, _ := os.Executable()
	profile, err := LoadProfile(execPath, profilePath)
	if err != nil {
		gtkSetStatus(err.Error(), "error")
		return
	}
	gtkSetActive(true)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	restarted, err := CheckAndApplyDIYUpdate(ctx, profile, func(msg, tone string) {
		gtkSetStatus(msg, tone)
	})
	if !restarted {
		gtkSetActive(false)
		if err != nil {
			gtkSetStatus(err.Error(), "attention")
		}
	}
}

func RunGTKUI(profilePath string, autoConnect bool) {
	uiCtrl.profilePath = profilePath
	s := loadSettings()
	cs := settingsToC(s)
	cVer := C.CString(releaseVersion)
	cKB := C.CString(DetectHardwareKeyboard())
	iconPath := ""
	if home, err := os.UserHomeDir(); err == nil {
		cand := home + "/.local/share/icons/hicolor/256x256/apps/final-fusion.png"
		if _, err := os.Stat(cand); err == nil {
			iconPath = cand
		}
	}
	cIcon := C.CString(iconPath)
	defer C.free(unsafe.Pointer(cVer))
	defer C.free(unsafe.Pointer(cKB))
	defer C.free(unsafe.Pointer(cIcon))

	ko := C.int(0)
	if koreanUI {
		ko = 1
	}
	ac := C.int(0)
	if autoConnect {
		ac = 1
	}
	C.ff_gtk_run(ko, cVer, cIcon, cKB, &cs, ac)
}
