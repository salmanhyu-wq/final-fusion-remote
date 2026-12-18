package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// SessionEvent is streamed as JSON lines from the --session child process to the GTK3 UI.
type SessionEvent struct {
	Type    string `json:"type"`              // "status", "pairing", "connected", "ended", "resolution"
	Message string `json:"message,omitempty"`
	Code    string `json:"code,omitempty"`
	Tone    string `json:"tone,omitempty"`    // "idle", "busy", "success", "attention", "error"
	Res     int    `json:"resolution,omitempty"`
}

func emitSessionEvent(ev SessionEvent) {
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	_, _ = os.Stdout.Write(append(raw, '\n'))
}

type SessionRunner struct {
	profile  Profile
	settings Settings
	key      *ecdsa.PrivateKey
	emit     func(SessionEvent)

	connMu   sync.Mutex
	writeMu  sync.Mutex
	conn     net.Conn
	connPath string

	displayMu    sync.Mutex
	primary      DisplayInfo
	hasPrimary   bool
	displays     map[uint32]DisplayInfo
	receivedByte map[uint32]uint64
	recvFrames   map[uint32]int
	subFrames    map[uint32]int
	scrollCount  map[uint32]int
	gestureCount map[uint32]int

	sessionUUID string
	inputSeq    atomic.Uint64
	rttMS       atomic.Int64
	lastPongNS  atomic.Int64
	lastSeenNS  atomic.Int64
	active      atomic.Bool

	media     *MediaWindow
	clipboard *ClipboardManager
	keys      *KeyState

	selectingShot atomic.Bool
	wantReconnect atomic.Bool
	newResolution atomic.Int32
	frameReadyCh  chan struct{}

	bgUpdateOffer *UpdateOffer
	bgUpdateBytes []byte
}

func RunViewerSession(ctx context.Context, profile Profile, settings Settings, emit func(SessionEvent)) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	dir, err := configDir()
	if err != nil {
		return err
	}
	key, err := ReceiverKey(dir, profile)
	if err != nil {
		return err
	}

	curSettings := settings
	loginDeadline := time.Time{}

	for attempt := 0; ctx.Err() == nil; attempt++ {
		if attempt > 0 {
			time.Sleep(2 * time.Second)
			if ctx.Err() != nil {
				return nil
			}
		}

		sr := &SessionRunner{
			profile:      profile,
			settings:     curSettings,
			key:          key,
			emit:         emit,
			connPath:     "relay",
			displays:     make(map[uint32]DisplayInfo),
			receivedByte: make(map[uint32]uint64),
			recvFrames:   make(map[uint32]int),
			subFrames:    make(map[uint32]int),
			scrollCount:  make(map[uint32]int),
			gestureCount: make(map[uint32]int),
			sessionUUID:  fmt.Sprintf("%x-%x-%x-%x-%x", randomBytes(4), randomBytes(2), randomBytes(2), randomBytes(2), randomBytes(6)),
			keys:         NewKeyState(curSettings.Keyboard),
			frameReadyCh: make(chan struct{}, 1),
		}
		sr.newResolution.Store(-1)
		sr.rttMS.Store(-1)

		handoffLogin, shouldRetry, runErr := sr.runOnce(ctx, !loginDeadline.IsZero())
		if handoffLogin {
			loginDeadline = time.Now().Add(90 * time.Second)
			emit(SessionEvent{Type: "status", Tone: "busy", Message: tr("로그인한 맥에 다시 연결하는 중…", "Reconnecting after Mac login…")})
			continue
		}
		if res := int(sr.newResolution.Load()); res >= ResLow && res <= ResNative {
			curSettings.Resolution = res
			saveSettings(curSettings)
			emit(SessionEvent{Type: "resolution", Res: res, Tone: "busy", Message: tr("화질을 바꾸고 다시 연결해요.", "Changing quality and reconnecting.")})
			continue
		}
		if !loginDeadline.IsZero() && time.Now().Before(loginDeadline) {
			emit(SessionEvent{Type: "status", Tone: "busy", Message: tr("보내는 맥이 켜지기를 기다리는 중…", "Waiting for host Mac after login…")})
			continue
		}
		if shouldRetry && curSettings.AutoReconnect && ctx.Err() == nil {
			if runErr != nil {
				emit(SessionEvent{Type: "status", Tone: "busy", Message: runErr.Error() + tr(" 자동으로 다시 연결해요…", " Reconnecting automatically…")})
			}
			continue
		}
		return runErr
	}
	return nil
}

func (s *SessionRunner) setConn(c net.Conn) {
	s.connMu.Lock()
	s.conn = c
	s.connMu.Unlock()
}

func (s *SessionRunner) getConn() net.Conn {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	return s.conn
}

func (s *SessionRunner) sendFrame(kind byte, screen uint32, payload []byte) bool {
	c := s.getConn()
	if c == nil {
		return false
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_ = c.SetWriteDeadline(time.Now().Add(4 * time.Second))
	err := WriteFrame(c, kind, screen, payload)
	_ = c.SetWriteDeadline(time.Time{})
	return err == nil
}

func (s *SessionRunner) sendInput(in Input, ordered bool) bool {
	if ordered {
		seq := s.inputSeq.Add(1)
		in.Sequence = &seq
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return false
	}
	return s.sendFrame(KindInput, 0, raw)
}

func (s *SessionRunner) runOnce(parent context.Context, afterLogin bool) (handoffLogin bool, retry bool, err error) {
	s.emit(SessionEvent{Type: "status", Tone: "busy", Message: tr("보내는 맥에 안전하게 연결하고 있어요…", "Connecting securely to the host Mac…")})

	logicalW, logicalH, physicalW, physicalH := QueryScreenSize()

	conn, alpn, err := ConnectRelayTLS(parent, s.profile, s.key, !afterLogin)
	if err != nil {
		return false, false, err
	}

	if alpn == loginWindowProtocol {
		defer conn.Close()
		handoff, lerr := RunLoginWindowBridge(parent, conn, s.profile, s.key, func(msg string) {
			s.emit(SessionEvent{Type: "status", Tone: "attention", Message: msg})
		})
		return handoff, false, lerr
	}
	if alpn == legacyLoginWindowProto {
		_ = conn.Close()
		return false, false, errors.New(tr(
			"보내는 맥의 부팅 도우미가 예전 버전이에요. 보내는 맥에서 부팅 도우미를 다시 설치해 주세요.",
			"The host Mac's startup helper is out of date. Reinstall it on the host Mac.",
		))
	}

	supportsDirect := alpn == directProtocol || alpn == nativePixelsProtocol
	supportsNative := alpn == nativePixelsProtocol

	hello, err := BuildHello(
		s.profile.Invitation,
		DevicePublicKey(s.key),
		s.settings.Resolution,
		logicalW, logicalH, physicalW, physicalH,
		s.profile.InteractiveEnabled(),
		supportsDirect,
		supportsNative,
	)
	if err != nil {
		_ = conn.Close()
		return false, false, err
	}

	s.setConn(conn)
	if !s.sendFrame(KindHello, 0, hello) {
		_ = conn.Close()
		return false, false, errors.New(tr("연결 인사를 보내지 못했어요.", "Failed to send greeting."))
	}

	// Handshake phase: DeviceChallenge -> DeviceProof -> Pairing / DeviceAdmitted / DirectOffer / Screens
	var displays []DisplayInfo
	waitingApproval := false
	greetingForProof := hello
	var activeConn net.Conn = conn

	for {
		timeout := 20 * time.Second
		if waitingApproval {
			timeout = 82 * time.Second
		}
		_ = activeConn.SetReadDeadline(time.Now().Add(timeout))
		kind, screen, payload, rerr := ReadFrame(activeConn)
		if rerr != nil {
			_ = activeConn.Close()
			return false, false, errors.New(tr("보내는 맥에서 응답이 없어요. 보내기 중인지 확인해 주세요.", "No response from the host Mac. Make sure it is sharing."))
		}
		switch kind {
		case KindDeviceChallenge:
			if screen != 0 || len(payload) != 32 || greetingForProof == nil {
				_ = activeConn.Close()
				return false, false, errors.New(tr("기기 확인에 실패했어요.", "Device verification failed."))
			}
			proof, perr := SignDeviceProof(s.key, payload, greetingForProof)
			if perr != nil || !s.sendFrame(KindDeviceProof, 0, proof) {
				_ = activeConn.Close()
				return false, false, errors.New(tr("기기 서명을 보내지 못했어요.", "Couldn't send device proof."))
			}
			greetingForProof = nil

		case KindPairing:
			code := string(payload)
			if len(code) != 6 {
				_ = activeConn.Close()
				return false, false, errors.New(tr("6자리 번호를 읽지 못했어요.", "Couldn't read the 6-digit code."))
			}
			waitingApproval = true
			s.emit(SessionEvent{
				Type:    "pairing",
				Code:    code,
				Tone:    "attention",
				Message: fmt.Sprintf(tr("6자리 번호 %s · 보내는 맥 ‘③ 첫 연결’에 입력하고 ‘허용’을 누르세요.", "6-digit code %s · Enter it on the host Mac and click Allow."), code),
			})

		case KindDeviceAdmitted:
			_ = activeConn.Close()
			s.emit(SessionEvent{Type: "status", Tone: "busy", Message: tr("기기를 허용했어요! 다시 연결합니다…", "Device approved! Reconnecting…")})
			return false, true, nil

		case KindDirectOffer:
			if direct := s.attemptDirect(parent, activeConn, payload); direct != nil {
				oldRelay := activeConn
				activeConn = direct
				s.setConn(activeConn)
				s.connPath = "direct"
				_ = oldRelay.Close()
			}

		case KindScreens:
			if err := json.Unmarshal(payload, &displays); err != nil || len(displays) < 1 || len(displays) > 8 {
				_ = activeConn.Close()
				return false, false, errors.New(tr("보내는 맥의 화면 정보를 읽지 못했어요.", "Couldn't read the host Mac's screen list."))
			}
			goto connected

		case KindFailure:
			_ = activeConn.Close()
			return false, false, errors.New(strings.TrimSpace(string(payload)))

		case KindKeepAlive:
			// Ignore keepalives before screens arrive.
		default:
			_ = activeConn.Close()
			return false, false, errors.New(tr("예상치 못한 연결 데이터를 받았어요.", "Unexpected protocol frame during handshake."))
		}
	}

connected:
	_ = activeConn.SetReadDeadline(time.Time{})

	primary := displays[0]
	s.displayMu.Lock()
	s.primary = primary
	s.hasPrimary = true
	for _, d := range displays {
		s.displays[d.ID] = d
	}
	s.displayMu.Unlock()

	title := fmt.Sprintf("파이널 퓨전 · %s", primary.Name)
	margin := 0.0
	if s.settings.ScreenBorder && !boolVal(primary.NativePixels) {
		margin = 0.04
	}
	media, err := CreateMediaWindow(title, s.settings.Fullscreen, s.settings.GrabShortcuts, s.settings.PlaysAudio, margin)
	if err != nil {
		_ = activeConn.Close()
		return false, false, err
	}
	s.media = media
	defer func() {
		s.active.Store(false)
		if s.clipboard != nil {
			s.clipboard.Stop()
		}
		if c := s.getConn(); c != nil {
			_ = c.SetWriteDeadline(time.Now().Add(200 * time.Millisecond))
		}
		_ = s.sendInput(Input{Action: "release"}, false)
		_ = activeConn.Close()
		media.Destroy()
	}()

	s.active.Store(true)
	nowNS := time.Now().UnixNano()
	s.lastSeenNS.Store(nowNS)
	s.lastPongNS.Store(nowNS)

	// Opt into interactive features offered by the host Mac!
	for _, d := range displays {
		if boolVal(d.VideoFeedback) {
			s.sendFrame(KindVideoFeedback, d.ID, EncodeVideoFeedback(0, false))
		}
	}
	if boolVal(primary.CursorShapes) && boolVal(primary.LocalCursor) {
		s.sendInput(Input{Action: "cursorShapes", Display: primary.ID}, true)
		media.SetLocalCursorVisible(true)
	} else if !boolVal(primary.LocalCursor) {
		media.SetLocalCursorVisible(false)
	}
	if s.settings.PlaysAudio && boolVal(primary.Audio) {
		s.sendInput(Input{Action: "audio", Display: primary.ID, B: 1}, true)
	}

	sessCtx, cancelSess := context.WithCancel(parent)
	defer cancelSess()

	if s.settings.SharesClipboard && boolVal(primary.Clipboard) {
		s.sendInput(Input{Action: "clipboard", Display: primary.ID, B: 1}, true)
		dir, _ := configDir()
		cb := NewClipboardManager(
			filepath.Join(dir, "clipboard-files"),
			func(parcelID uint32, payload []byte) bool {
				return s.sendFrame(KindParcel, parcelID, payload)
			},
			func(notice string) {
				media.ShowToast(notice, 4000)
			},
		)
		s.clipboard = cb
		cb.Start(sessCtx)
	}

	if s.settings.TrackpadGestures && boolVal(primary.AdvancedTrackpad) {
		StartTrackpadMonitor(sessCtx, func() bool {
			return s.active.Load() && !s.selectingShot.Load()
		}, func(action string) {
			s.displayMu.Lock()
			s.gestureCount[primary.ID]++
			s.displayMu.Unlock()
			s.sendInput(Input{Action: action, Display: primary.ID, Flags: s.keys.CurrentFlags()}, true)
		})
	}
	if boolVal(primary.ReceiverUpdates) {
		s.sendFrame(KindReceiverUpdate, updatePhaseVersion, []byte(currentLinuxVersionLabel()))
	}

	routeText := tr("연결 서버로 연결됨", "Connected via relay")
	if s.connPath == "direct" {
		routeText = tr("바로 연결됨", "Connected directly")
	}
	if boolVal(primary.NativePixels) {
		routeText += fmt.Sprintf(tr(" · 원본 화질 (%d×%d)", " · Native (%d×%d)"), primary.Width, primary.Height)
	}
	exitHint := tr("나가기: Ctrl+Alt+Super(⌘)+Esc 또는 Ctrl+Alt+Shift+Q", "Exit: Ctrl+Alt+Super+Esc or Ctrl+Alt+Shift+Q")
	media.ShowToast(routeText+"  |  "+exitHint, 4500)
	s.emit(SessionEvent{Type: "connected", Tone: "success", Message: routeText})

	// Reader goroutine: video, audio, cursor, clipboard, heartbeat, remote control.
	netErrCh := make(chan error, 1)
	go func() {
		netErrCh <- s.readLoop(sessCtx, activeConn, primary)
	}()

	// Heartbeat, video feedback, wake detection & diagnostics goroutine.
	go s.maintenanceLoop(sessCtx, activeConn, primary)

	// Main OS thread: SDL2 event pump + 120Hz frame present!
	lastMove := time.Time{}
	userQuit := false
	var exitErr error

mainLoop:
	for {
		select {
		case rerr := <-netErrCh:
			exitErr = rerr
			break mainLoop
		case <-sessCtx.Done():
			userQuit = true
			break mainLoop
		default:
		}

		for {
			ev, ok := media.PollEvent()
			if !ok {
				break
			}
			switch ev.Type {
			case EvQuit:
				userQuit = true
				cancelSess()
				break mainLoop

			case EvFocusLost:
				s.keys.Clear()
				s.sendInput(Input{Action: "release"}, false)

			case EvKey:
				out := s.keys.HandleKey(
					primary.ID,
					ev.Scancode,
					ev.Down,
					ev.Repeat,
					boolVal(primary.KoreanCaps),
					boolVal(primary.ClipboardScreenshots),
					s.selectingShot.Load(),
				)
				if out.ExitViewer {
					userQuit = true
					cancelSess()
					break mainLoop
				}
				if out.ToggleFullscreen {
					media.ToggleFullscreen()
					continue
				}
				if out.CancelScreenshot {
					s.selectingShot.Store(false)
					media.SetSelectingScreenshot(false)
					continue
				}
				switch out.ScreenshotAction {
				case "screenshotFull":
					s.selectingShot.Store(false)
					media.SetSelectingScreenshot(false)
					s.sendInput(Input{Action: "screenshotFull", Display: primary.ID}, true)
					media.FlashCapture()
				case "screenshotArea":
					s.selectingShot.Store(true)
					media.SetSelectingScreenshot(true)
					media.ShowToast(tr("드래그해 캡처 영역을 고르세요 (취소: Esc)", "Drag to select screenshot area (Esc to cancel)"), 3500)
				case "screenshotOptions":
					s.sendInput(Input{Action: "screenshotFull", Display: primary.ID}, true)
					media.FlashCapture()
				}
				for _, in := range out.Inputs {
					s.sendInput(in, true)
				}

			case EvScreenshotArea:
				s.selectingShot.Store(false)
				w := ev.X2 - ev.X
				h := ev.Y2 - ev.Y
				if w >= 0.004 && h >= 0.004 {
					s.sendInput(Input{
						Action:  "screenshotArea",
						Display: primary.ID,
						ScreenshotRegion: &ScreenshotRegion{
							X:      ev.X,
							Y:      ev.Y,
							Width:  w,
							Height: h,
						},
					}, true)
					media.FlashCapture()
				}

			case EvMouseMove:
				if !ev.Inside && ev.Button < 0 {
					continue
				}
				if ev.Button < 0 && time.Since(lastMove) < 8*time.Millisecond {
					continue
				}
				lastMove = time.Now()
				in := Input{
					Action:  "move",
					Display: primary.ID,
					X:       ev.X,
					Y:       ev.Y,
					A:       max(0, ev.Button),
					Flags:   s.keys.CurrentFlags(),
				}
				if ev.Button >= 0 {
					p := 1.0
					in.Pressure = &p
					s.sendInput(in, true)
				} else {
					s.sendInput(in, false)
				}

			case EvMouseButton:
				if ev.Down && !ev.Inside {
					continue
				}
				act := "up"
				if ev.Down {
					act = "down"
				}
				p := 0.0
				if ev.Down {
					p = 1.0
				}
				s.sendInput(Input{
					Action:   act,
					Display:  primary.ID,
					X:        ev.X,
					Y:        ev.Y,
					A:        ev.Button,
					B:        ev.Clicks,
					Flags:    s.keys.CurrentFlags(),
					Pressure: &p,
				}, true)

			case EvMouseWheel:
				if !ev.Inside {
					continue
				}
				s.displayMu.Lock()
				s.scrollCount[primary.ID]++
				s.displayMu.Unlock()
				mult := 12.0
				if ev.Precise {
					mult = 28.0
				}
				vx := ev.X2 * mult
				vy := ev.Y2 * mult
				motion := &ScrollMotion{
					Horizontal:         vx,
					Vertical:           vy,
					CoarseHorizontal:   ev.X2,
					CoarseVertical:     ev.Y2,
					Continuous:         ev.Precise,
					InvertedFromDevice: false,
				}
				s.sendInput(Input{
					Action:       "scroll",
					Display:      primary.ID,
					X:            ev.X,
					Y:            ev.Y,
					A:            int(vy),
					B:            int(vx),
					Flags:        s.keys.CurrentFlags(),
					ScrollMotion: motion,
				}, true)
			}
		}

		media.Present(false)
		select {
		case <-s.frameReadyCh:
			media.Present(false)
		case rerr := <-netErrCh:
			exitErr = rerr
			break mainLoop
		case <-sessCtx.Done():
			userQuit = true
			break mainLoop
		case <-time.After(3 * time.Millisecond):
		}
	}

	cancelSess()
	if userQuit {
		return false, false, nil
	}
	if s.newResolution.Load() >= 0 {
		return false, true, nil
	}
	return false, true, exitErr
}

func (s *SessionRunner) attemptDirect(ctx context.Context, relay net.Conn, data []byte) *tls.Conn {
	var offer DirectOffer
	if err := json.Unmarshal(data, &offer); err != nil || len(offer.Addresses) == 0 || offer.Port == 0 {
		s.sendFrame(KindDirectChoice, 0, []byte{0})
		return nil
	}
	ticket, err := hex.DecodeString(offer.Ticket)
	if err != nil || len(ticket) != 32 {
		s.sendFrame(KindDirectChoice, 0, []byte{0})
		return nil
	}

	trialCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	type res struct{ conn *tls.Conn }
	won := make(chan res, len(offer.Addresses))
	for _, addr := range offer.Addresses {
		addr := addr
		go func() {
			c, derr := DialDirectTLS(trialCtx, s.profile, addr, offer.Port)
			if derr != nil {
				return
			}
			_ = c.SetDeadline(time.Now().Add(2 * time.Second))
			if WriteFrame(c, KindDirectTicket, 0, ticket) != nil {
				_ = c.Close()
				return
			}
			k, sc, p, rerr := ReadFrame(c)
			if rerr != nil || k != KindDirectChoice || sc != 0 || len(p) != 1 || p[0] != 1 {
				_ = c.Close()
				return
			}
			_ = c.SetDeadline(time.Time{})
			select {
			case won <- res{c}:
			default:
				_ = c.Close()
			}
		}()
	}

	select {
	case picked := <-won:
		if s.sendFrame(KindDirectChoice, 0, []byte{1}) {
			return picked.conn
		}
		_ = picked.conn.Close()
		return nil
	case <-trialCtx.Done():
		s.sendFrame(KindDirectChoice, 0, []byte{0})
		return nil
	}
}

func (s *SessionRunner) readLoop(ctx context.Context, conn net.Conn, primary DisplayInfo) error {
	var feedbackBytes uint64
	lastFeedback := time.Now()
	lastKeyframeReq := time.Time{}

	for ctx.Err() == nil {
		_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
		kind, screen, payload, err := ReadFrame(conn)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return errors.New(tr("연결이 끊겼어요.", "The connection dropped."))
		}
		s.lastSeenNS.Store(time.Now().UnixNano())

		switch kind {
		case KindFormat:
			if screen == primary.ID {
				s.media.SetFormat(payload)
			}

		case KindVideo:
			if screen == primary.ID {
				got, needKF := s.media.DecodeVideo(payload)
				if got {
					select {
					case s.frameReadyCh <- struct{}{}:
					default:
					}
				}
				s.displayMu.Lock()
				s.recvFrames[screen]++
				if got {
					s.subFrames[screen]++
				}
				s.receivedByte[screen] += uint64(len(payload))
				feedbackBytes = s.receivedByte[screen]
				s.displayMu.Unlock()

				if boolVal(primary.VideoFeedback) {
					wantKF := needKF && time.Since(lastKeyframeReq) >= 500*time.Millisecond
					spacing := 24 * time.Millisecond
					if s.connPath == "direct" {
						spacing = 8 * time.Millisecond
					}
					if wantKF || time.Since(lastFeedback) >= spacing {
						if wantKF {
							lastKeyframeReq = time.Now()
						}
						lastFeedback = time.Now()
						s.sendFrame(KindVideoFeedback, screen, EncodeVideoFeedback(feedbackBytes, wantKF))
					}
				}
			}

		case KindAudio:
			s.media.DecodeAudio(screen, payload)

		case KindCursor:
			if cur, ok := ParseCursorShape(payload); ok {
				s.media.SetCursor(cur)
			}

		case KindParcel:
			if s.clipboard != nil {
				s.clipboard.Receive(screen, payload)
			}

		case KindKeepAlive:
			s.lastPongNS.Store(time.Now().UnixNano())
			if len(payload) == 8 {
				first := binary.BigEndian.Uint32(payload[0:4])
				if first != inputReceiptMarker {
					stamp := binary.BigEndian.Uint64(payload)
					nowMS := uint64(time.Now().UnixMilli())
					if nowMS >= stamp && nowMS-stamp <= 10000 {
						rtt := int64(nowMS - stamp)
						s.rttMS.Store(rtt)
						s.media.SetDelayed(rtt >= 600)
					}
				}
			}

		case KindReceiverControl:
			if s.settings.Diagnostics && s.settings.RemoteTuning && len(payload) <= 1024 {
				var req ReceiverResolutionRequest
				if json.Unmarshal(payload, &req) == nil &&
					strings.EqualFold(req.Session, s.sessionUUID) &&
					req.Resolution >= ResLow && req.Resolution <= ResNative &&
					req.Resolution != s.settings.Resolution {
					s.newResolution.Store(int32(req.Resolution))
					return errors.New(tr("화질을 바꾸고 다시 연결해요.", "Changing quality and reconnecting."))
				}
			}

		case KindReceiverUpdate:
			s.handleBackgroundUpdate(screen, payload)

		case KindFailure:
			return errors.New(strings.TrimSpace(string(payload)))
		}
	}
	return nil
}

func (s *SessionRunner) handleBackgroundUpdate(phase uint32, data []byte) {
	switch phase {
	case updatePhaseOffer:
		var off UpdateOffer
		if json.Unmarshal(data, &off) != nil || !isNewerVersion(off.Version, releaseVersion) ||
			off.Size < 1024 || off.Size > updateMaxSize {
			s.sendFrame(KindReceiverUpdate, updatePhaseResult, []byte{0})
			s.bgUpdateOffer = nil
			s.bgUpdateBytes = nil
			return
		}
		s.bgUpdateOffer = &off
		s.bgUpdateBytes = make([]byte, 0, off.Size)
		s.media.ShowToast(fmt.Sprintf(tr("새 버전(v%s) 자동 업데이트를 받고 있어요…", "Downloading v%s update in background…"), off.Version), 3500)

	case updatePhaseChunk:
		if s.bgUpdateOffer == nil || len(data) == 0 || len(data) > updateChunkSize || len(s.bgUpdateBytes)+len(data) > s.bgUpdateOffer.Size {
			s.sendFrame(KindReceiverUpdate, updatePhaseResult, []byte{0})
			s.bgUpdateOffer = nil
			s.bgUpdateBytes = nil
			return
		}
		s.bgUpdateBytes = append(s.bgUpdateBytes, data...)

	case updatePhaseComplete:
		if s.bgUpdateOffer == nil {
			s.sendFrame(KindReceiverUpdate, updatePhaseResult, []byte{0})
			return
		}
		off := *s.bgUpdateOffer
		buf := s.bgUpdateBytes
		s.bgUpdateOffer = nil
		s.bgUpdateBytes = nil
		if err := verifyLinuxUpdatePayload(off, buf, s.profile); err != nil {
			s.sendFrame(KindReceiverUpdate, updatePhaseResult, []byte{0})
			return
		}
		if _, err := installStagedLinuxUpdate(off.Version); err != nil {
			s.sendFrame(KindReceiverUpdate, updatePhaseResult, []byte{0})
			return
		}
		s.sendFrame(KindReceiverUpdate, updatePhaseResult, []byte{1})
		s.media.ShowToast(fmt.Sprintf(tr("새 버전(v%s)을 설치했어요! 다음 연결부터 적용됩니다.", "Installed v%s! It will take effect next time you open the app."), off.Version), 5000)
	}
}

func (s *SessionRunner) maintenanceLoop(ctx context.Context, conn net.Conn, primary DisplayInfo) {
	hbTicker := time.NewTicker(2 * time.Second)
	diagTicker := time.NewTicker(6 * time.Second)
	defer hbTicker.Stop()
	defer diagTicker.Stop()

	lastWall := time.Now()
	lastDiag := time.Now()

	for {
		select {
		case <-ctx.Done():
			return

		case now := <-hbTicker.C:
			// Detect system sleep/wake jump (> 10s wall jump on a 2s ticker).
			if now.Sub(lastWall) > 10*time.Second {
				_ = conn.Close()
				return
			}
			lastWall = now

			// Heartbeat timeout (12s matching Viewer.swift 1.0.23).
			lastPong := time.Unix(0, s.lastPongNS.Load())
			if now.Sub(lastPong) > 12*time.Second {
				_ = conn.Close()
				return
			}

			var stamp [8]byte
			binary.BigEndian.PutUint64(stamp[:], uint64(now.UnixMilli()))
			if !s.sendFrame(KindKeepAlive, 0, stamp[:]) {
				s.media.SetDelayed(true)
			}

		case now := <-diagTicker.C:
			if !s.settings.Diagnostics || !boolVal(primary.ReceiverDiagnostics) {
				continue
			}
			secs := int(now.Sub(lastDiag).Seconds() + 0.5)
			lastDiag = now
			if secs < 5 || secs > 30 {
				continue
			}
			lw, lh, vw, vh, fills, grabbed, _ := s.media.Geometry()
			if lw <= 0 || lh <= 0 {
				continue
			}
			s.displayMu.Lock()
			rf := s.recvFrames[primary.ID]
			sf := s.subFrames[primary.ID]
			sc := s.scrollCount[primary.ID]
			gc := s.gestureCount[primary.ID]
			s.recvFrames[primary.ID] = 0
			s.subFrames[primary.ID] = 0
			s.scrollCount[primary.ID] = 0
			s.gestureCount[primary.ID] = 0
			s.displayMu.Unlock()

			var rttPtr *int
			if r := s.rttMS.Load(); r >= 0 {
				v := int(r)
				rttPtr = &v
			}
			grabPtr := grabbed
			report := ReceiverDiagnostics{
				Seconds: secs,
				Displays: []ReceiverDisplayDiagnostics{{
					ID:                primary.ID,
					LocalWidth:        lw,
					LocalHeight:       lh,
					FillsScreen:       fills,
					LocalCursorHidden: !boolVal(primary.LocalCursor),
					ReceivedFrames:    rf,
					SubmittedFrames:   sf,
					GestureShortcuts:  gc,
					ScrollEvents:      sc,
					VisibleWidth:      max(1, vw),
					VisibleHeight:     max(1, vh),
				}},
				RoundTripMS:     rttPtr,
				SystemShortcuts: &grabPtr,
				ClientVersion:   releaseVersion,
				Tuning: &ReceiverTuningStatus{
					Session:    s.sessionUUID,
					Resolution: s.settings.Resolution,
					Allowed:    s.settings.RemoteTuning,
				},
				SentInputCount: s.inputSeq.Load(),
				ConnectionPath: s.connPath,
			}
			if raw, err := json.Marshal(report); err == nil {
				s.sendFrame(KindDiagnostics, 0, raw)
			}
		}
	}
}
