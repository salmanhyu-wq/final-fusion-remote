package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
)

const (
	KindHello           byte = 1
	KindScreens         byte = 2
	KindFormat          byte = 3
	KindVideo           byte = 4
	KindInput           byte = 5
	KindKeepAlive       byte = 6
	KindFailure         byte = 7
	KindPairing         byte = 8
	KindDiagnostics     byte = 9
	KindReceiverUpdate  byte = 10
	KindVideoFeedback   byte = 11
	KindReceiverControl byte = 12
	KindDirectOffer     byte = 13
	KindDirectChoice    byte = 14
	KindDirectTicket    byte = 15
	KindCursor          byte = 16
	KindAudio           byte = 17
	KindParcel          byte = 18
	KindDeviceChallenge byte = 19
	KindDeviceProof     byte = 20
	KindDeviceAdmitted  byte = 21
)

const (
	ResLow    = 0
	ResMedium = 1
	ResHigh   = 2
	ResNative = 3
)

const (
	inputReceiptMarker uint32 = 0x434C494B
	maxFramePayload    uint32 = 8 * 1024 * 1024
)

type DisplayInfo struct {
	ID                   uint32 `json:"id"`
	Name                 string `json:"name"`
	Width                int    `json:"width"`
	Height               int    `json:"height"`
	ReceiverDiagnostics  *bool  `json:"receiverDiagnostics,omitempty"`
	LocalCursor          *bool  `json:"localCursor,omitempty"`
	FollowsReceiver      *bool  `json:"followsReceiver,omitempty"`
	MacInputMatching     *bool  `json:"macInputMatching,omitempty"`
	ReceiverUpdates      *bool  `json:"receiverUpdates,omitempty"`
	KoreanCaps           *bool  `json:"koreanCaps,omitempty"`
	LogicalWidth         *int   `json:"logicalWidth,omitempty"`
	LogicalHeight        *int   `json:"logicalHeight,omitempty"`
	AdvancedTrackpad     *bool  `json:"advancedTrackpad,omitempty"`
	NotificationShortcut *bool  `json:"notificationShortcut,omitempty"`
	VideoFeedback        *bool  `json:"videoFeedback,omitempty"`
	ClipboardScreenshots *bool  `json:"clipboardScreenshots,omitempty"`
	NativePixels         *bool  `json:"nativePixels,omitempty"`
	CursorShapes         *bool  `json:"cursorShapes,omitempty"`
	Audio                *bool  `json:"audio,omitempty"`
	Clipboard            *bool  `json:"clipboard,omitempty"`
}

func boolVal(p *bool) bool { return p != nil && *p }

type ScrollMotion struct {
	Horizontal         float64 `json:"horizontal"`
	Vertical           float64 `json:"vertical"`
	CoarseHorizontal   float64 `json:"coarseHorizontal"`
	CoarseVertical     float64 `json:"coarseVertical"`
	Continuous         bool    `json:"continuous"`
	InvertedFromDevice bool    `json:"invertedFromDevice"`
}

type ScreenshotRegion struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
}

type Input struct {
	Action              string            `json:"action"`
	Display             uint32            `json:"display"`
	X                   float64           `json:"x"`
	Y                   float64           `json:"y"`
	A                   int               `json:"a"`
	B                   int               `json:"b"`
	Flags               uint64            `json:"flags"`
	RepeatKey           *bool             `json:"repeatKey,omitempty"`
	Sequence            *uint64           `json:"sequence,omitempty"`
	Pressure            *float64          `json:"pressure,omitempty"`
	ScrollPhase         *int64            `json:"scrollPhase,omitempty"`
	MomentumPhase       *int64            `json:"momentumPhase,omitempty"`
	ScrollMotion        *ScrollMotion     `json:"scrollMotion,omitempty"`
	KeyboardType        *int64            `json:"keyboardType,omitempty"`
	KeyboardInputSource *string           `json:"keyboardInputSource,omitempty"`
	ScreenshotRegion    *ScreenshotRegion `json:"screenshotRegion,omitempty"`
}

type DirectOffer struct {
	Addresses []string `json:"addresses"`
	Port      uint16   `json:"port"`
	Ticket    string   `json:"ticket"`
}

type ReceiverTuningStatus struct {
	Session    string `json:"session"`
	Resolution int    `json:"resolution"`
	Allowed    bool   `json:"allowed"`
}

type ReceiverDisplayDiagnostics struct {
	ID                  uint32         `json:"id"`
	LocalWidth          int            `json:"localWidth"`
	LocalHeight         int            `json:"localHeight"`
	FillsScreen         bool           `json:"fillsScreen"`
	LocalCursorHidden   bool           `json:"localCursorHidden"`
	ReceivedFrames      int            `json:"receivedFrames"`
	SubmittedFrames     int            `json:"submittedFrames"`
	PinchEvents         int            `json:"pinchEvents"`
	MultiTouchEvents    int            `json:"multiTouchEvents"`
	GestureShortcuts    int            `json:"gestureShortcuts"`
	NativeGestureEvents int            `json:"nativeGestureEvents"`
	NativeGestures      int            `json:"nativeGestures"`
	ScrollEvents        int            `json:"scrollEvents"`
	NaturalScrolling    *bool          `json:"naturalScrolling,omitempty"`
	VisibleWidth        int            `json:"visibleWidth,omitempty"`
	VisibleHeight       int            `json:"visibleHeight,omitempty"`
	TrackpadCommands    map[string]int `json:"trackpadCommands,omitempty"`
}

type ReceiverDiagnostics struct {
	Seconds         int                          `json:"seconds"`
	Displays        []ReceiverDisplayDiagnostics `json:"displays"`
	RoundTripMS     *int                         `json:"roundTripMS,omitempty"`
	SystemShortcuts *bool                        `json:"systemShortcuts,omitempty"`
	ClientVersion   string                       `json:"clientVersion,omitempty"`
	Tuning          *ReceiverTuningStatus        `json:"tuning,omitempty"`
	SentInputCount  uint64                       `json:"sentInputCount,omitempty"`
	ConnectionPath  string                       `json:"connectionPath,omitempty"`
}

type ReceiverResolutionRequest struct {
	Session    string `json:"session"`
	Resolution int    `json:"resolution"`
}

type CursorShape struct {
	Scale uint8
	HotX  uint16
	HotY  uint16
	PNG   []byte
}

func ParseCursorShape(data []byte) (CursorShape, bool) {
	if len(data) <= 6 || len(data) > 32768 || data[0] != 1 || data[1] < 1 || data[1] > 4 {
		return CursorShape{}, false
	}
	return CursorShape{
		Scale: data[1],
		HotX:  binary.BigEndian.Uint16(data[2:4]),
		HotY:  binary.BigEndian.Uint16(data[4:6]),
		PNG:   data[6:],
	}, true
}

func WriteFrame(w io.Writer, kind byte, screen uint32, payload []byte) error {
	var h [9]byte
	h[0] = kind
	binary.BigEndian.PutUint32(h[1:5], screen)
	binary.BigEndian.PutUint32(h[5:9], uint32(len(payload)))
	if _, err := w.Write(h[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		_, err := w.Write(payload)
		return err
	}
	return nil
}

func ReadFrame(r io.Reader) (kind byte, screen uint32, payload []byte, err error) {
	var h [9]byte
	if _, err = io.ReadFull(r, h[:]); err != nil {
		return 0, 0, nil, err
	}
	kind = h[0]
	screen = binary.BigEndian.Uint32(h[1:5])
	length := binary.BigEndian.Uint32(h[5:9])
	if length > maxFramePayload {
		return 0, 0, nil, errors.New("frame payload exceeds safety limit")
	}
	if length > 0 {
		payload = make([]byte, length)
		if _, err = io.ReadFull(r, payload); err != nil {
			return 0, 0, nil, err
		}
	}
	return kind, screen, payload, nil
}

func EncodeVideoFeedback(receivedBytes uint64, requestKeyframe bool) []byte {
	var b [9]byte
	binary.BigEndian.PutUint64(b[:8], receivedBytes)
	if requestKeyframe {
		b[8] = 1
	}
	return b[:]
}

// ComputeDisplayOptions mirrors Wire.swift ReceiverResolution.displayOptions exactly.
func ComputeDisplayOptions(resolution, width, height int) (outW, outH int, ok bool) {
	if width < 640 || width > 8192 || height < 480 || height > 8192 {
		return 0, 0, false
	}
	divisor, rem := width, height
	for rem != 0 {
		divisor, rem = rem, divisor%rem
	}
	unitW, unitH := width/divisor, height/divisor
	scales := [4]int{16, 18, 21, 21}
	if resolution < 0 || resolution >= len(scales) {
		resolution = ResMedium
	}
	scale := scales[resolution]
	maxDim := unitW
	if unitH > maxDim {
		maxDim = unitH
	}
	mult := (divisor*scale + 8) / 16
	if limit := 8192 / maxDim; mult > limit {
		mult = limit
	}
	outW = unitW * mult
	outH = unitH * mult
	if outW < 640 || outW > 8192 || outH < 480 || outH > 8192 {
		return 0, 0, false
	}
	return outW, outH, true
}

func ValidNativePixels(w, h int) bool {
	return w >= 640 && w <= 4096 && h >= 480 && h <= 4096 &&
		w%2 == 0 && h%2 == 0 && w*h <= 4096*2160
}

// BuildHello constructs the 49, 54, or 58-byte greeting expected by StudioLink and Host.swift.
func BuildHello(invitationHex string, devicePubKey []byte, resolution int,
	logicalW, logicalH, physicalW, physicalH int,
	interactive, supportsDirect, supportsNativePixels bool) ([]byte, error) {
	inv, err := hex.DecodeString(invitationHex)
	if err != nil || len(inv) != 16 {
		return nil, errors.New(tr("받는 앱의 연결 코드가 올바르지 않아요.", "Invalid viewer invitation code."))
	}
	devID := sha256.Sum256(devicePubKey)

	var optW, optH int
	var hasOpts bool
	if interactive {
		optW, optH, hasOpts = ComputeDisplayOptions(resolution, logicalW, logicalH)
	}
	large := hasOpts && (optW > 1920 || optH > 1200)
	mode := byte(0)
	if large || resolution == ResHigh || resolution == ResNative {
		mode = 1
	}
	if supportsDirect {
		mode |= directProtocolBit
	}

	hello := make([]byte, 0, 58)
	hello = append(hello, inv...)
	hello = append(hello, devID[:]...)
	hello = append(hello, mode)
	if hasOpts {
		hello = append(hello, 3) // localCursor(1) | matchDisplay(2)
		hello = binary.BigEndian.AppendUint16(hello, uint16(optW))
		hello = binary.BigEndian.AppendUint16(hello, uint16(optH))
		if resolution == ResNative && supportsDirect && supportsNativePixels && ValidNativePixels(physicalW, physicalH) {
			hello = binary.BigEndian.AppendUint16(hello, uint16(physicalW))
			hello = binary.BigEndian.AppendUint16(hello, uint16(physicalH))
		}
	}
	return hello, nil
}
