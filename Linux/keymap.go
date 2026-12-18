package main

import (
	"os"
	"strings"
	"time"
)

// macOS Carbon HIToolbox virtual key codes.
const (
	kVK_ANSI_A        = 0
	kVK_ANSI_S        = 1
	kVK_ANSI_D        = 2
	kVK_ANSI_F        = 3
	kVK_ANSI_H        = 4
	kVK_ANSI_G        = 5
	kVK_ANSI_Z        = 6
	kVK_ANSI_X        = 7
	kVK_ANSI_C        = 8
	kVK_ANSI_V        = 9
	kVK_ISO_Section   = 10
	kVK_ANSI_B        = 11
	kVK_ANSI_Q        = 12
	kVK_ANSI_W        = 13
	kVK_ANSI_E        = 14
	kVK_ANSI_R        = 15
	kVK_ANSI_Y        = 16
	kVK_ANSI_T        = 17
	kVK_ANSI_1        = 18
	kVK_ANSI_2        = 19
	kVK_ANSI_3        = 20
	kVK_ANSI_4        = 21
	kVK_ANSI_5        = 23
	kVK_ANSI_6        = 22
	kVK_ANSI_Equal    = 24
	kVK_ANSI_9        = 25
	kVK_ANSI_7        = 26
	kVK_ANSI_Minus    = 27
	kVK_ANSI_8        = 28
	kVK_ANSI_0        = 29
	kVK_ANSI_RBracket = 30
	kVK_ANSI_O        = 31
	kVK_ANSI_U        = 32
	kVK_ANSI_LBracket = 33
	kVK_ANSI_I        = 34
	kVK_ANSI_P        = 35
	kVK_Return        = 36
	kVK_ANSI_L        = 37
	kVK_ANSI_J        = 38
	kVK_ANSI_Quote    = 39
	kVK_ANSI_K        = 40
	kVK_ANSI_Semi     = 41
	kVK_ANSI_Backsl   = 42
	kVK_ANSI_Comma    = 43
	kVK_ANSI_Slash    = 44
	kVK_ANSI_N        = 45
	kVK_ANSI_M        = 46
	kVK_ANSI_Period   = 47
	kVK_Tab           = 48
	kVK_Space         = 49
	kVK_ANSI_Grave    = 50
	kVK_Delete        = 51
	kVK_Escape        = 53
	kVK_RightCommand  = 54
	kVK_Command       = 55
	kVK_Shift         = 56
	kVK_CapsLock      = 57
	kVK_Option        = 58
	kVK_Control       = 59
	kVK_RightShift    = 60
	kVK_RightOption   = 61
	kVK_RightControl  = 62
	kVK_F17           = 64
	kVK_KeypadDecimal = 65
	kVK_KeypadMult    = 67
	kVK_KeypadPlus    = 69
	kVK_KeypadClear   = 71
	kVK_VolumeUp      = 72
	kVK_VolumeDown    = 73
	kVK_Mute          = 74
	kVK_KeypadDivide  = 75
	kVK_KeypadEnter   = 76
	kVK_KeypadMinus   = 78
	kVK_F18           = 79
	kVK_F19           = 80
	kVK_KeypadEquals  = 81
	kVK_Keypad0       = 82
	kVK_Keypad1       = 83
	kVK_Keypad2       = 84
	kVK_Keypad3       = 85
	kVK_Keypad4       = 86
	kVK_Keypad5       = 87
	kVK_Keypad6       = 88
	kVK_Keypad7       = 89
	kVK_F20           = 90
	kVK_Keypad8       = 91
	kVK_Keypad9       = 92
	kVK_JIS_Yen       = 93
	kVK_JIS_Under     = 94
	kVK_F5            = 96
	kVK_F6            = 97
	kVK_F7            = 98
	kVK_F3            = 99
	kVK_F8            = 100
	kVK_F9            = 101
	kVK_F11           = 103
	kVK_F13           = 105
	kVK_F16           = 106
	kVK_F14           = 107
	kVK_F10           = 109
	kVK_F12           = 111
	kVK_F15           = 113
	kVK_Help          = 114
	kVK_Home          = 115
	kVK_PageUp        = 116
	kVK_ForwardDelete = 117
	kVK_F4            = 118
	kVK_End           = 119
	kVK_F2            = 120
	kVK_PageDown      = 121
	kVK_F1            = 122
	kVK_LeftArrow     = 123
	kVK_RightArrow    = 124
	kVK_DownArrow     = 125
	kVK_UpArrow       = 126
)

// macOS NSEvent / IOKit modifier masks matching InputBehavior.swift.
const (
	flagShift   uint64 = 1 << 17
	flagControl uint64 = 1 << 18
	flagOption  uint64 = 1 << 19
	flagCommand uint64 = 1 << 20

	sideLShift   uint64 = 0x02
	sideRShift   uint64 = 0x04
	sideLControl uint64 = 0x01
	sideRControl uint64 = 0x2000
	sideLOption  uint64 = 0x20
	sideROption  uint64 = 0x40
	sideLCommand uint64 = 0x08
	sideRCommand uint64 = 0x10
)

// SDL2 scancode constants (USB HID Usage Page 0x07).
const (
	sdlScancodeA           = 4
	sdlScancodeB           = 5
	sdlScancodeC           = 6
	sdlScancodeD           = 7
	sdlScancodeE           = 8
	sdlScancodeF           = 9
	sdlScancodeG           = 10
	sdlScancodeH           = 11
	sdlScancodeI           = 12
	sdlScancodeJ           = 13
	sdlScancodeK           = 14
	sdlScancodeL           = 15
	sdlScancodeM           = 16
	sdlScancodeN           = 17
	sdlScancodeO           = 18
	sdlScancodeP           = 19
	sdlScancodeQ           = 20
	sdlScancodeR           = 21
	sdlScancodeS           = 22
	sdlScancodeT           = 23
	sdlScancodeU           = 24
	sdlScancodeV           = 25
	sdlScancodeW           = 26
	sdlScancodeX           = 27
	sdlScancodeY           = 28
	sdlScancodeZ           = 29
	sdlScancode1           = 30
	sdlScancode2           = 31
	sdlScancode3           = 32
	sdlScancode4           = 33
	sdlScancode5           = 34
	sdlScancode6           = 35
	sdlScancode7           = 36
	sdlScancode8           = 37
	sdlScancode9           = 38
	sdlScancode0           = 39
	sdlScancodeReturn      = 40
	sdlScancodeEscape      = 41
	sdlScancodeBackspace   = 42
	sdlScancodeTab         = 43
	sdlScancodeSpace       = 44
	sdlScancodeMinus       = 45
	sdlScancodeEquals      = 46
	sdlScancodeLBracket    = 47
	sdlScancodeRBracket    = 48
	sdlScancodeBackslash   = 49
	sdlScancodeNonUSHash   = 50
	sdlScancodeSemicolon   = 51
	sdlScancodeApostrophe  = 52
	sdlScancodeGrave       = 53
	sdlScancodeComma       = 54
	sdlScancodePeriod      = 55
	sdlScancodeSlash       = 56
	sdlScancodeCapsLock    = 57
	sdlScancodeF1          = 58
	sdlScancodeF2          = 59
	sdlScancodeF3          = 60
	sdlScancodeF4          = 61
	sdlScancodeF5          = 62
	sdlScancodeF6          = 63
	sdlScancodeF7          = 64
	sdlScancodeF8          = 65
	sdlScancodeF9          = 66
	sdlScancodeF10         = 67
	sdlScancodeF11         = 68
	sdlScancodeF12         = 69
	sdlScancodeInsert      = 73
	sdlScancodeHome        = 74
	sdlScancodePageUp      = 75
	sdlScancodeDelete      = 76
	sdlScancodeEnd         = 77
	sdlScancodePageDown    = 78
	sdlScancodeRight       = 79
	sdlScancodeLeft        = 80
	sdlScancodeDown        = 81
	sdlScancodeUp          = 82
	sdlScancodeNumLock     = 83
	sdlScancodeKPDivide    = 84
	sdlScancodeKPMult      = 85
	sdlScancodeKPMinus     = 86
	sdlScancodeKPPlus      = 87
	sdlScancodeKPEnter     = 88
	sdlScancodeKP1         = 89
	sdlScancodeKP2         = 90
	sdlScancodeKP3         = 91
	sdlScancodeKP4         = 92
	sdlScancodeKP5         = 93
	sdlScancodeKP6         = 94
	sdlScancodeKP7         = 95
	sdlScancodeKP8         = 96
	sdlScancodeKP9         = 97
	sdlScancodeKP0         = 98
	sdlScancodeKPPeriod    = 99
	sdlScancodeNonUSBacksl = 100
	sdlScancodeKPEquals    = 103
	sdlScancodeF13         = 104
	sdlScancodeF14         = 105
	sdlScancodeF15         = 106
	sdlScancodeF16         = 107
	sdlScancodeF17         = 108
	sdlScancodeF18         = 109
	sdlScancodeF19         = 110
	sdlScancodeF20         = 111
	sdlScancodeMute        = 127
	sdlScancodeVolumeUp    = 128
	sdlScancodeVolumeDown  = 129
	sdlScancodeIntl1       = 135
	sdlScancodeIntl3       = 137
	sdlScancodeLang1       = 144 // Korean Hangul key
	sdlScancodeLang2       = 145 // Hanja
	sdlScancodeLCtrl       = 224
	sdlScancodeLShift      = 225
	sdlScancodeLAlt        = 226
	sdlScancodeLGUI        = 227
	sdlScancodeRCtrl       = 228
	sdlScancodeRShift      = 229
	sdlScancodeRAlt        = 230
	sdlScancodeRGUI        = 231
)

var sdlToMacKey = map[int]int{
	sdlScancodeA: kVK_ANSI_A, sdlScancodeS: kVK_ANSI_S, sdlScancodeD: kVK_ANSI_D,
	sdlScancodeF: kVK_ANSI_F, sdlScancodeH: kVK_ANSI_H, sdlScancodeG: kVK_ANSI_G,
	sdlScancodeZ: kVK_ANSI_Z, sdlScancodeX: kVK_ANSI_X, sdlScancodeC: kVK_ANSI_C,
	sdlScancodeV: kVK_ANSI_V, sdlScancodeB: kVK_ANSI_B, sdlScancodeQ: kVK_ANSI_Q,
	sdlScancodeW: kVK_ANSI_W, sdlScancodeE: kVK_ANSI_E, sdlScancodeR: kVK_ANSI_R,
	sdlScancodeY: kVK_ANSI_Y, sdlScancodeT: kVK_ANSI_T,
	sdlScancode1: kVK_ANSI_1, sdlScancode2: kVK_ANSI_2, sdlScancode3: kVK_ANSI_3,
	sdlScancode4: kVK_ANSI_4, sdlScancode6: kVK_ANSI_6, sdlScancode5: kVK_ANSI_5,
	sdlScancodeEquals: kVK_ANSI_Equal, sdlScancode9: kVK_ANSI_9, sdlScancode7: kVK_ANSI_7,
	sdlScancodeMinus: kVK_ANSI_Minus, sdlScancode8: kVK_ANSI_8, sdlScancode0: kVK_ANSI_0,
	sdlScancodeRBracket: kVK_ANSI_RBracket, sdlScancodeO: kVK_ANSI_O, sdlScancodeU: kVK_ANSI_U,
	sdlScancodeLBracket: kVK_ANSI_LBracket, sdlScancodeI: kVK_ANSI_I, sdlScancodeP: kVK_ANSI_P,
	sdlScancodeReturn: kVK_Return, sdlScancodeL: kVK_ANSI_L, sdlScancodeJ: kVK_ANSI_J,
	sdlScancodeApostrophe: kVK_ANSI_Quote, sdlScancodeK: kVK_ANSI_K, sdlScancodeSemicolon: kVK_ANSI_Semi,
	sdlScancodeBackslash: kVK_ANSI_Backsl, sdlScancodeNonUSHash: kVK_ANSI_Backsl,
	sdlScancodeComma: kVK_ANSI_Comma, sdlScancodeSlash: kVK_ANSI_Slash,
	sdlScancodeN: kVK_ANSI_N, sdlScancodeM: kVK_ANSI_M, sdlScancodePeriod: kVK_ANSI_Period,
	sdlScancodeTab: kVK_Tab, sdlScancodeSpace: kVK_Space, sdlScancodeGrave: kVK_ANSI_Grave,
	sdlScancodeBackspace: kVK_Delete, sdlScancodeEscape: kVK_Escape,
	sdlScancodeF1: kVK_F1, sdlScancodeF2: kVK_F2, sdlScancodeF3: kVK_F3, sdlScancodeF4: kVK_F4,
	sdlScancodeF5: kVK_F5, sdlScancodeF6: kVK_F6, sdlScancodeF7: kVK_F7, sdlScancodeF8: kVK_F8,
	sdlScancodeF9: kVK_F9, sdlScancodeF10: kVK_F10, sdlScancodeF11: kVK_F11, sdlScancodeF12: kVK_F12,
	sdlScancodeF13: kVK_F13, sdlScancodeF14: kVK_F14, sdlScancodeF15: kVK_F15, sdlScancodeF16: kVK_F16,
	sdlScancodeF17: kVK_F17, sdlScancodeF18: kVK_F18, sdlScancodeF19: kVK_F19, sdlScancodeF20: kVK_F20,
	sdlScancodeDelete: kVK_ForwardDelete, sdlScancodeHome: kVK_Home, sdlScancodeEnd: kVK_End,
	sdlScancodePageUp: kVK_PageUp, sdlScancodePageDown: kVK_PageDown, sdlScancodeInsert: kVK_Help,
	sdlScancodeLeft: kVK_LeftArrow, sdlScancodeRight: kVK_RightArrow,
	sdlScancodeDown: kVK_DownArrow, sdlScancodeUp: kVK_UpArrow,
	sdlScancodeNonUSBacksl: kVK_ISO_Section, sdlScancodeIntl1: kVK_JIS_Under, sdlScancodeIntl3: kVK_JIS_Yen,
	sdlScancodeKP0: kVK_Keypad0, sdlScancodeKP1: kVK_Keypad1, sdlScancodeKP2: kVK_Keypad2,
	sdlScancodeKP3: kVK_Keypad3, sdlScancodeKP4: kVK_Keypad4, sdlScancodeKP5: kVK_Keypad5,
	sdlScancodeKP6: kVK_Keypad6, sdlScancodeKP7: kVK_Keypad7, sdlScancodeKP8: kVK_Keypad8,
	sdlScancodeKP9: kVK_Keypad9, sdlScancodeKPPeriod: kVK_KeypadDecimal, sdlScancodeKPMult: kVK_KeypadMult,
	sdlScancodeKPPlus: kVK_KeypadPlus, sdlScancodeNumLock: kVK_KeypadClear, sdlScancodeKPDivide: kVK_KeypadDivide,
	sdlScancodeKPEnter: kVK_KeypadEnter, sdlScancodeKPMinus: kVK_KeypadMinus, sdlScancodeKPEquals: kVK_KeypadEquals,
	sdlScancodeVolumeUp: kVK_VolumeUp, sdlScancodeVolumeDown: kVK_VolumeDown, sdlScancodeMute: kVK_Mute,
}

func DetectHardwareKeyboard() string {
	for _, path := range []string{
		"/sys/class/dmi/id/sys_vendor",
		"/sys/class/dmi/id/board_vendor",
		"/sys/class/dmi/id/product_name",
	} {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		lower := strings.ToLower(strings.TrimSpace(string(raw)))
		if strings.Contains(lower, "apple") || strings.Contains(lower, "macbook") || strings.Contains(lower, "imac") {
			return "mac"
		}
	}
	return "pc"
}

type KeyState struct {
	macLayout    bool
	held         map[int]bool // mac virtual keycode -> down
	swallowed    map[int]bool
	lastCapsTime time.Time
}

func NewKeyState(layout string) *KeyState {
	resolved := layout
	if resolved == "auto" {
		resolved = DetectHardwareKeyboard()
	}
	return &KeyState{
		macLayout: resolved == "mac",
		held:      make(map[int]bool),
		swallowed: make(map[int]bool),
	}
}

func (k *KeyState) Clear() {
	clear(k.held)
	clear(k.swallowed)
}

func (k *KeyState) mapModifier(scancode int) (macKey int, isMod bool) {
	switch scancode {
	case sdlScancodeLShift:
		return kVK_Shift, true
	case sdlScancodeRShift:
		return kVK_RightShift, true
	case sdlScancodeLCtrl:
		return kVK_Control, true
	case sdlScancodeRCtrl:
		return kVK_RightControl, true
	case sdlScancodeLAlt:
		if k.macLayout {
			return kVK_Option, true
		}
		return kVK_Command, true
	case sdlScancodeRAlt:
		if k.macLayout {
			return kVK_RightOption, true
		}
		return kVK_RightCommand, true
	case sdlScancodeLGUI:
		if k.macLayout {
			return kVK_Command, true
		}
		return kVK_Option, true
	case sdlScancodeRGUI:
		if k.macLayout {
			return kVK_RightCommand, true
		}
		return kVK_RightOption, true
	}
	return 0, false
}

func (k *KeyState) CurrentFlags() uint64 {
	var f uint64
	if k.held[kVK_Shift] {
		f |= flagShift | sideLShift
	}
	if k.held[kVK_RightShift] {
		f |= flagShift | sideRShift
	}
	if k.held[kVK_Control] {
		f |= flagControl | sideLControl
	}
	if k.held[kVK_RightControl] {
		f |= flagControl | sideRControl
	}
	if k.held[kVK_Option] {
		f |= flagOption | sideLOption
	}
	if k.held[kVK_RightOption] {
		f |= flagOption | sideROption
	}
	if k.held[kVK_Command] {
		f |= flagCommand | sideLCommand
	}
	if k.held[kVK_RightCommand] {
		f |= flagCommand | sideRCommand
	}
	return f
}

func (k *KeyState) hasModifierCombo(ctrl, opt, cmd, shift bool) bool {
	hasCtrl := k.held[kVK_Control] || k.held[kVK_RightControl]
	hasOpt := k.held[kVK_Option] || k.held[kVK_RightOption]
	hasCmd := k.held[kVK_Command] || k.held[kVK_RightCommand]
	hasShift := k.held[kVK_Shift] || k.held[kVK_RightShift]
	return hasCtrl == ctrl && hasOpt == opt && hasCmd == cmd && hasShift == shift
}

type KeyOutcome struct {
	ExitViewer        bool
	ToggleFullscreen  bool
	ScreenshotAction  string // "screenshotFull", "screenshotArea", "screenshotOptions"
	CancelScreenshot  bool
	Inputs            []Input
}

// HandleKey converts an SDL2 key press/release into Final Fusion inputs or local actions.
func (k *KeyState) HandleKey(displayID uint32, scancode int, down, repeat bool, koreanCaps, clipboardScreenshots, selectingScreenshot bool) KeyOutcome {
	// 1. Check exit shortcuts on keyDown (non-repeat):
	//    NEVER use Ctrl+Alt+F1..F12 on Linux (Xorg switches to a blank TTY console!).
	//    Use Ctrl + Option(Alt) + Command(Super) + Esc  OR  Ctrl + Option(Alt) + Shift + Q.
	if down && !repeat {
		if scancode == sdlScancodeEscape && k.hasModifierCombo(true, true, true, false) {
			return KeyOutcome{ExitViewer: true}
		}
		if scancode == sdlScancodeQ && k.hasModifierCombo(true, true, false, true) {
			return KeyOutcome{ExitViewer: true}
		}
		if scancode == sdlScancodeF && k.hasModifierCombo(true, true, false, true) {
			return KeyOutcome{ToggleFullscreen: true}
		}
	}

	// 2. Cancel area screenshot selection with Esc.
	if selectingScreenshot && scancode == sdlScancodeEscape {
		if down {
			k.swallowed[scancode] = true
			return KeyOutcome{CancelScreenshot: true}
		}
		delete(k.swallowed, scancode)
		return KeyOutcome{}
	}

	// 3. Caps Lock / Hangul key → Mac Korean/English switch!
	if scancode == sdlScancodeCapsLock || scancode == sdlScancodeLang1 {
		if koreanCaps {
			if down && !repeat && time.Since(k.lastCapsTime) > 150*time.Millisecond {
				k.lastCapsTime = time.Now()
				return KeyOutcome{
					Inputs: []Input{{Action: "koreanCaps", Display: displayID}},
				}
			}
			return KeyOutcome{}
		}
		// Fallback when host doesn't advertise koreanCaps: tap CapsLock flag.
		if down && !repeat {
			flags := k.CurrentFlags()
			return KeyOutcome{
				Inputs: []Input{
					{Action: "flags", Display: displayID, A: kVK_CapsLock, B: 1, Flags: flags | (1 << 16)},
					{Action: "flags", Display: displayID, A: kVK_CapsLock, B: 0, Flags: flags},
				},
			}
		}
		return KeyOutcome{}
	}

	// 4. Modifier keys.
	if macMod, isMod := k.mapModifier(scancode); isMod {
		if repeat {
			return KeyOutcome{}
		}
		if k.held[macMod] == down {
			return KeyOutcome{}
		}
		if down {
			k.held[macMod] = true
		} else {
			delete(k.held, macMod)
		}
		bVal := 0
		if down {
			bVal = 1
		}
		return KeyOutcome{
			Inputs: []Input{{
				Action:  "flags",
				Display: displayID,
				A:       macMod,
				B:       bVal,
				Flags:   k.CurrentFlags(),
			}},
		}
	}

	// 5. Screenshot shortcuts (⌘⇧3, ⌘⇧4, ⌘⇧5, or Ctrl+Option+Command+3/4/5).
	if !down && k.swallowed[scancode] {
		delete(k.swallowed, scancode)
		return KeyOutcome{}
	}
	if down && k.swallowed[scancode] {
		return KeyOutcome{}
	}
	if down && clipboardScreenshots {
		isCmdShift := (k.held[kVK_Command] || k.held[kVK_RightCommand]) &&
			(k.held[kVK_Shift] || k.held[kVK_RightShift]) &&
			!(k.held[kVK_Option] || k.held[kVK_RightOption])
		isCompatChord := k.hasModifierCombo(true, true, true, false)
		if isCmdShift || isCompatChord {
			var shot string
			switch scancode {
			case sdlScancode3:
				shot = "screenshotFull"
			case sdlScancode4:
				shot = "screenshotArea"
			case sdlScancode5:
				shot = "screenshotOptions"
			}
			if shot != "" {
				k.swallowed[scancode] = true
				if !repeat {
					return KeyOutcome{ScreenshotAction: shot}
				}
				return KeyOutcome{}
			}
		}
	}

	// 6. Regular keys.
	macKey, ok := sdlToMacKey[scancode]
	if !ok {
		return KeyOutcome{}
	}
	action := "keyUp"
	bVal := 0
	var rep *bool
	if down {
		action = "keyDown"
		bVal = 1
		if repeat {
			t := true
			rep = &t
		}
	}
	return KeyOutcome{
		Inputs: []Input{{
			Action:    action,
			Display:   displayID,
			A:         macKey,
			B:         bVal,
			Flags:     k.CurrentFlags(),
			RepeatKey: rep,
		}},
	}
}
