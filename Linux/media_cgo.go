package main

/*
#cgo pkg-config: sdl2 libavcodec libavutil libswscale opus x11 libpng pangocairo
#cgo LDFLAGS: -lm -lpthread
#include <stdlib.h>
#include "media.h"
*/
import "C"
import (
	"errors"
	"unsafe"
)

type MediaEvent struct {
	Type     int
	Scancode int
	Down     bool
	Repeat   bool
	Button   int
	Clicks   int
	X, Y     float64
	X2, Y2   float64
	Inside   bool
	Precise  bool
}

const (
	EvNone           = int(C.FF_EV_NONE)
	EvQuit           = int(C.FF_EV_QUIT)
	EvKey            = int(C.FF_EV_KEY)
	EvMouseMove      = int(C.FF_EV_MOUSE_MOVE)
	EvMouseButton    = int(C.FF_EV_MOUSE_BUTTON)
	EvMouseWheel     = int(C.FF_EV_MOUSE_WHEEL)
	EvFocusLost      = int(C.FF_EV_FOCUS_LOST)
	EvScreenshotArea = int(C.FF_EV_SCREENSHOT_AREA)
)

type MediaWindow struct {
	ptr *C.FFMedia
}

func QueryScreenSize() (logicalW, logicalH, physicalW, physicalH int) {
	var lw, lh, pw, ph C.int
	C.ff_media_query_screen(&lw, &lh, &pw, &ph)
	return int(lw), int(lh), int(pw), int(ph)
}

func CreateMediaWindow(title string, fullscreen, grabShortcuts, enableAudio bool, screenMargin float64) (*MediaWindow, error) {
	cTitle := C.CString(title)
	defer C.free(unsafe.Pointer(cTitle))
	fs := C.int(0)
	if fullscreen {
		fs = 1
	}
	gs := C.int(0)
	if grabShortcuts {
		gs = 1
	}
	ea := C.int(0)
	if enableAudio {
		ea = 1
	}
	ptr := C.ff_media_create(cTitle, fs, gs, ea, C.double(screenMargin))
	if ptr == nil {
		return nil, errors.New(tr("리눅스 화면 창(SDL2)을 열지 못했어요. 그래픽 환경을 확인해 주세요.", "Couldn't open the Linux display window (SDL2)."))
	}
	return &MediaWindow{ptr: ptr}, nil
}

func (w *MediaWindow) Destroy() {
	if w != nil && w.ptr != nil {
		C.ff_media_destroy(w.ptr)
		w.ptr = nil
	}
}

func (w *MediaWindow) SetFormat(data []byte) bool {
	if w == nil || w.ptr == nil || len(data) == 0 {
		return false
	}
	return C.ff_media_set_format(w.ptr, (*C.uint8_t)(unsafe.Pointer(&data[0])), C.int(len(data))) == 0
}

func (w *MediaWindow) DecodeVideo(data []byte) (gotFrame bool, needsKeyframe bool) {
	if w == nil || w.ptr == nil || len(data) == 0 {
		return false, false
	}
	var need C.int
	res := C.ff_media_decode_video(w.ptr, (*C.uint8_t)(unsafe.Pointer(&data[0])), C.int(len(data)), &need)
	return res > 0, need != 0
}

func (w *MediaWindow) Present(force bool) {
	if w != nil && w.ptr != nil {
		f := C.int(0)
		if force {
			f = 1
		}
		C.ff_media_present(w.ptr, f)
	}
}

func (w *MediaWindow) NeedsPresent() bool {
	return w != nil && w.ptr != nil && C.ff_media_needs_present(w.ptr) != 0
}

func (w *MediaWindow) DecodeAudio(seq uint32, data []byte) {
	if w == nil || w.ptr == nil || len(data) == 0 {
		return
	}
	C.ff_media_decode_audio(w.ptr, C.uint32_t(seq), (*C.uint8_t)(unsafe.Pointer(&data[0])), C.int(len(data)))
}

func (w *MediaWindow) StopAudio() {
	if w != nil && w.ptr != nil {
		C.ff_media_stop_audio(w.ptr)
	}
}

func (w *MediaWindow) SetCursor(c CursorShape) {
	if w == nil || w.ptr == nil || len(c.PNG) == 0 {
		return
	}
	C.ff_media_set_cursor(w.ptr, C.int(c.Scale), C.int(c.HotX), C.int(c.HotY),
		(*C.uint8_t)(unsafe.Pointer(&c.PNG[0])), C.int(len(c.PNG)))
}

func (w *MediaWindow) SetLocalCursorVisible(visible bool) {
	if w == nil || w.ptr == nil {
		return
	}
	v := C.int(0)
	if visible {
		v = 1
	}
	C.ff_media_set_local_cursor_visible(w.ptr, v)
}

func (w *MediaWindow) ToggleFullscreen() {
	if w != nil && w.ptr != nil {
		C.ff_media_toggle_fullscreen(w.ptr)
	}
}

func (w *MediaWindow) SetSelectingScreenshot(selecting bool) {
	if w == nil || w.ptr == nil {
		return
	}
	v := C.int(0)
	if selecting {
		v = 1
	}
	C.ff_media_set_selecting_screenshot(w.ptr, v)
}

func (w *MediaWindow) FlashCapture() {
	if w != nil && w.ptr != nil {
		C.ff_media_flash_capture(w.ptr)
	}
}

func (w *MediaWindow) ShowToast(text string, durationMS int) {
	if w == nil || w.ptr == nil {
		return
	}
	cText := C.CString(text)
	defer C.free(unsafe.Pointer(cText))
	C.ff_media_show_toast(w.ptr, cText, C.int(durationMS))
}

func (w *MediaWindow) SetDelayed(delayed bool) {
	if w == nil || w.ptr == nil {
		return
	}
	v := C.int(0)
	if delayed {
		v = 1
	}
	C.ff_media_set_delayed(w.ptr, v)
}

func (w *MediaWindow) Geometry() (localW, localH, visW, visH int, fills, grabbed, hwAccel bool) {
	if w == nil || w.ptr == nil {
		return
	}
	var lw, lh, vw, vh, fs, gr, hw C.int
	C.ff_media_get_geometry(w.ptr, &lw, &lh, &vw, &vh, &fs, &gr, &hw)
	return int(lw), int(lh), int(vw), int(vh), fs != 0, gr != 0, hw != 0
}

func (w *MediaWindow) PollEvent() (MediaEvent, bool) {
	if w == nil || w.ptr == nil {
		return MediaEvent{}, false
	}
	var ev C.FFEvent
	if C.ff_media_poll_event(w.ptr, &ev) == 0 {
		return MediaEvent{}, false
	}
	return MediaEvent{
		Type:     int(ev._type),
		Scancode: int(ev.scancode),
		Down:     ev.down != 0,
		Repeat:   ev.repeat != 0,
		Button:   int(ev.button),
		Clicks:   int(ev.clicks),
		X:        float64(ev.x),
		Y:        float64(ev.y),
		X2:       float64(ev.x2),
		Y2:       float64(ev.y2),
		Inside:   ev.inside != 0,
		Precise:  ev.precise != 0,
	}, true
}

func MediaSelfTest() error {
	var buf [256]C.char
	if C.ff_media_selftest(&buf[0], C.size_t(len(buf))) != 0 {
		return errors.New(C.GoString(&buf[0]))
	}
	return nil
}
