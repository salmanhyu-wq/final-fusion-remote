package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// Exact Go port of TrackpadGestures + TrackpadPinch from TrackpadGestures.swift,
// driven by raw Linux evdev multi-touch touchpad contacts (Apple bcm5974, etc.).

type TouchPoint struct {
	X float64
	Y float64
}

type touchSample struct {
	count  int
	cx, cy float64
	radius float64
}

func newTouchSample(pts []TouchPoint, aspect float64) touchSample {
	n := len(pts)
	var sx, sy float64
	for _, p := range pts {
		sx += p.X
		sy += p.Y
	}
	cx := sx / float64(n)
	cy := sy / float64(n)
	var sumSq float64
	for _, p := range pts {
		dx := p.X - cx
		dy := (p.Y - cy) * aspect
		sumSq += dx*dx + dy*dy
	}
	return touchSample{count: n, cx: cx, cy: cy, radius: math.Sqrt(sumSq / float64(n))}
}

type TrackpadGestureRecognizer struct {
	hasStart       bool
	start          touchSample
	peak           int
	hasBegan       bool
	began          float64
	moved          bool
	hasPairCenter  bool
	pairCenter     TouchPoint
	hasLastPairTap bool
	lastPairPos    TouchPoint
	lastPairTime   float64
	consumed       bool
}

func (g *TrackpadGestureRecognizer) Reset() {
	*g = TrackpadGestureRecognizer{}
}

func (g *TrackpadGestureRecognizer) Cancel() {
	g.consumed = true
	g.hasLastPairTap = false
}

// Update mirrors TrackpadGestures.update in TrackpadGestures.swift.
// Coordinates are normalized [0,1] with Y increasing upward (matching AppKit/macOS).
func (g *TrackpadGestureRecognizer) Update(pts []TouchPoint, nowSec, aspect float64, allowLookup, allowSmartZoom bool) string {
	if len(pts) == 0 {
		if !g.hasBegan {
			g.consumed = false
			return ""
		}
		dt := nowSec - g.began
		tapped := !g.consumed && !g.moved && dt >= 0 && dt <= 0.25
		lookup := allowLookup && g.peak == 3 && tapped
		var pair *TouchPoint
		if allowSmartZoom && g.peak == 2 && tapped && g.hasPairCenter {
			p := g.pairCenter
			pair = &p
		}
		hadPrior := g.hasLastPairTap
		priorPos := g.lastPairPos
		priorTime := g.lastPairTime
		*g = TrackpadGestureRecognizer{}
		if lookup {
			return "lookup"
		}
		if pair != nil {
			if hadPrior {
				gap := nowSec - priorTime
				dist := math.Hypot(pair.X-priorPos.X, pair.Y-priorPos.Y)
				if gap >= 0.07 && gap <= 0.45 && dist <= 0.09 {
					return "smartZoom"
				}
			}
			g.hasLastPairTap = true
			g.lastPairPos = *pair
			g.lastPairTime = nowSec
		}
		return ""
	}
	if g.consumed || len(pts) > 4 || aspect <= 0 || math.IsNaN(aspect) || math.IsInf(aspect, 0) {
		return ""
	}
	if !g.hasBegan {
		g.hasBegan = true
		g.began = nowSec
	}
	if len(pts) > g.peak {
		g.peak = len(pts)
	}
	cur := newTouchSample(pts, aspect)
	if cur.count == 2 {
		g.hasPairCenter = true
		g.pairCenter = TouchPoint{X: cur.cx, Y: cur.cy}
	}
	if !g.hasStart || cur.count != g.start.count {
		g.hasStart = true
		g.start = cur
		return ""
	}
	dx := cur.cx - g.start.cx
	dy := cur.cy - g.start.cy
	radial := cur.radius - g.start.radius
	if math.Max(math.Abs(dx), math.Max(math.Abs(dy), math.Abs(radial))) >= 0.035 {
		g.moved = true
	}

	var action string
	switch cur.count {
	case 4:
		minRadial := math.Max(0.045, g.start.radius*0.24)
		if math.Abs(radial) >= minRadial && math.Abs(radial) >= math.Hypot(dx, dy*aspect)*0.85 {
			if radial < 0 {
				action = "launchApps"
			} else {
				action = "showDesktop"
			}
		} else if math.Abs(radial) < math.Hypot(dx, dy*aspect)*0.70 {
			if math.Abs(dy) >= 0.075 && math.Abs(dy)*0.80 >= math.Abs(dx) {
				if dy > 0 {
					action = "missionControl"
				} else {
					action = "appWindows"
				}
			} else if math.Abs(dx) >= 0.11 && math.Abs(dx)*0.72 >= math.Abs(dy) {
				if dx < 0 {
					action = "spaceNext"
				} else {
					action = "spacePrevious"
				}
			}
		}
	case 3:
		if math.Abs(radial) < math.Hypot(dx, dy*aspect)*0.70 {
			if math.Abs(dy) >= 0.075 && math.Abs(dy)*0.80 >= math.Abs(dx) {
				if dy > 0 {
					action = "missionControl"
				} else {
					action = "appWindows"
				}
			} else if math.Abs(dx) >= 0.11 && math.Abs(dx)*0.72 >= math.Abs(dy) {
				if dx < 0 {
					action = "spaceNext"
				} else {
					action = "spacePrevious"
				}
			}
		}
	}
	if action != "" {
		g.consumed = true
	}
	return action
}

type TrackpadPinchRecognizer struct {
	hasInit   bool
	initDist  float64
	initCX    float64
	initCY    float64
	lastStep  float64
	hasStep   bool
}

func (p *TrackpadPinchRecognizer) Reset() {
	*p = TrackpadPinchRecognizer{}
}

func (p *TrackpadPinchRecognizer) Update(pts []TouchPoint) string {
	if len(pts) != 2 {
		p.Reset()
		return ""
	}
	dx := pts[1].X - pts[0].X
	dy := pts[1].Y - pts[0].Y
	dist := math.Hypot(dx, dy)
	if dist < 0.025 || math.IsNaN(dist) || math.IsInf(dist, 0) {
		return ""
	}
	cx := (pts[0].X + pts[1].X) / 2
	cy := (pts[0].Y + pts[1].Y) / 2
	if !p.hasInit {
		p.hasInit = true
		p.initDist = dist
		p.initCX = cx
		p.initCY = cy
		return ""
	}
	// If fingers translated significantly together, it's a two-finger scroll, not pinch.
	if math.Hypot(cx-p.initCX, cy-p.initCY) > 0.08 && !p.hasStep {
		return ""
	}
	ref := p.initDist
	if p.hasStep {
		ref = p.lastStep
	}
	ratio := dist / ref
	if ratio >= 1.18 {
		p.lastStep = dist
		p.hasStep = true
		return "zoomIn"
	}
	if ratio <= 0.85 {
		p.lastStep = dist
		p.hasStep = true
		return "zoomOut"
	}
	return ""
}

// Linux evdev constants for multi-touch touchpad reading.
const (
	evSyn              = 0x00
	evAbs              = 0x03
	absMTSlot          = 0x2f
	absMTPositionX     = 0x35
	absMTPositionY     = 0x36
	absMTTrackingID    = 0x39
	eviocgnameBase     = 0x80004506
	eviocgabsBase      = 0x80184540
)

type evdevAbsInfo struct {
	Value      int32
	Minimum    int32
	Maximum    int32
	Fuzz       int32
	Flat       int32
	Resolution int32
}

type linuxInputEvent struct {
	Sec   int64
	Usec  int64
	Type  uint16
	Code  uint16
	Value int32
}

func evdevIoctl(fd uintptr, req uintptr, ptr unsafe.Pointer) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(ptr))
	if errno != 0 {
		return errno
	}
	return nil
}

func getEvdevAbsInfo(fd uintptr, code uint32) (evdevAbsInfo, bool) {
	var info evdevAbsInfo
	if err := evdevIoctl(fd, uintptr(eviocgabsBase+code), unsafe.Pointer(&info)); err != nil {
		return info, false
	}
	if info.Maximum <= info.Minimum {
		return info, false
	}
	return info, true
}

func getEvdevName(fd uintptr) string {
	var buf [128]byte
	req := uintptr(eviocgnameBase | (uint32(len(buf)) << 16))
	if err := evdevIoctl(fd, req, unsafe.Pointer(&buf[0])); err != nil {
		return ""
	}
	n := 0
	for n < len(buf) && buf[n] != 0 {
		n++
	}
	return string(buf[:n])
}

func findTouchpadEventDevice() (string, evdevAbsInfo, evdevAbsInfo) {
	matches, _ := filepath.Glob("/dev/input/event*")
	var fallbackPath string
	var fallbackX, fallbackY evdevAbsInfo
	for _, path := range matches {
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		xInfo, okX := getEvdevAbsInfo(f.Fd(), absMTPositionX)
		yInfo, okY := getEvdevAbsInfo(f.Fd(), absMTPositionY)
		name := strings.ToLower(getEvdevName(f.Fd()))
		_ = f.Close()
		if !okX || !okY {
			continue
		}
		if strings.Contains(name, "bcm5974") || strings.Contains(name, "apple") || strings.Contains(name, "trackpad") || strings.Contains(name, "touchpad") {
			return path, xInfo, yInfo
		}
		if fallbackPath == "" {
			fallbackPath = path
			fallbackX = xInfo
			fallbackY = yInfo
		}
	}
	return fallbackPath, fallbackX, fallbackY
}

// StartTrackpadMonitor listens to raw multi-touch touchpad events in the background
// and invokes onGesture(action) when a macOS gesture is recognized. Fails silently if unavailable.
func StartTrackpadMonitor(ctx context.Context, isActive func() bool, onGesture func(action string)) bool {
	path, xInfo, yInfo := findTouchpadEventDevice()
	if path == "" {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	go func() {
		defer f.Close()
		go func() {
			<-ctx.Done()
			_ = f.Close()
		}()

		type slotState struct {
			active bool
			x, y   int32
		}
		slots := make(map[int32]*slotState)
		var curSlot int32
		var gesture TrackpadGestureRecognizer
		var pinch TrackpadPinchRecognizer
		xSpan := float64(xInfo.Maximum - xInfo.Minimum)
		ySpan := float64(yInfo.Maximum - yInfo.Minimum)
		aspect := 0.72
		if xInfo.Resolution > 0 && yInfo.Resolution > 0 {
			wMM := xSpan / float64(xInfo.Resolution)
			hMM := ySpan / float64(yInfo.Resolution)
			if wMM > 10 && hMM > 10 {
				aspect = hMM / wMM
			}
		}

		raw := make([]byte, 24)
		for {
			n, err := f.Read(raw)
			if err != nil || n != 24 {
				return
			}
			ev := linuxInputEvent{
				Sec:   int64(binary.LittleEndian.Uint64(raw[0:8])),
				Usec:  int64(binary.LittleEndian.Uint64(raw[8:16])),
				Type:  binary.LittleEndian.Uint16(raw[16:18]),
				Code:  binary.LittleEndian.Uint16(raw[18:20]),
				Value: int32(binary.LittleEndian.Uint32(raw[20:24])),
			}
			if ev.Type == evAbs {
				switch ev.Code {
				case absMTSlot:
					curSlot = ev.Value
				case absMTTrackingID:
					st := slots[curSlot]
					if st == nil {
						st = &slotState{}
						slots[curSlot] = st
					}
					st.active = ev.Value >= 0
				case absMTPositionX:
					st := slots[curSlot]
					if st == nil {
						st = &slotState{}
						slots[curSlot] = st
					}
					st.x = ev.Value
				case absMTPositionY:
					st := slots[curSlot]
					if st == nil {
						st = &slotState{}
						slots[curSlot] = st
					}
					st.y = ev.Value
				}
			} else if ev.Type == evSyn && ev.Code == 0 {
				if !isActive() {
					gesture.Reset()
					pinch.Reset()
					continue
				}
				pts := make([]TouchPoint, 0, 5)
				for _, st := range slots {
					if st.active {
						nx := float64(st.x-xInfo.Minimum) / xSpan
						// Flip Y so 0 = bottom, 1 = top (matching macOS trackpad coordinate system).
						ny := 1.0 - float64(st.y-yInfo.Minimum)/ySpan
						if nx < 0 {
							nx = 0
						} else if nx > 1 {
							nx = 1
						}
						if ny < 0 {
							ny = 0
						} else if ny > 1 {
							ny = 1
						}
						pts = append(pts, TouchPoint{X: nx, Y: ny})
					}
				}
				nowSec := float64(time.Now().UnixNano()) / 1e9
				if act := gesture.Update(pts, nowSec, aspect, true, true); act != "" {
					onGesture(act)
				}
				if act := pinch.Update(pts); act != "" {
					onGesture(act)
				}
			}
		}
	}()
	_ = fmt.Sprint(path)
	return true
}
