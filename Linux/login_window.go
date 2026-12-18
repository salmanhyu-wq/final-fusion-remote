package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os/exec"
	"sync"
	"time"
)

// Implementation of studio-mac-login-3 client bridge (matching MacLoginWindow.swift).

const (
	loginFrameOpen      byte = 1
	loginFrameData      byte = 2
	loginFrameClose     byte = 3
	loginFrameKeepAlive byte = 4
	loginMaxFrame            = 32768
	loginMaxStreams          = 8
)

// RunLoginWindowBridge tunnels local Linux VNC connections over the approved login-window link.
// Returns handoff=true if the host Mac completed sign-in and closed the login link cleanly.
func RunLoginWindowBridge(ctx context.Context, remote net.Conn, profile Profile, key *ecdsa.PrivateKey, onStatus func(string)) (handoff bool, err error) {
	inv, err := hex.DecodeString(profile.Invitation)
	if err != nil || len(inv) != 16 {
		return false, errors.New(tr("연결 설정이 올바르지 않아요.", "Invalid connection settings."))
	}
	devID := sha256.Sum256(DevicePublicKey(key))
	hello := make([]byte, 49)
	copy(hello[:16], inv)
	copy(hello[16:48], devID[:])
	hello[48] = 0

	_ = remote.SetDeadline(time.Now().Add(15 * time.Second))
	if err := WriteFrame(remote, KindHello, 0, hello); err != nil {
		return false, err
	}
	kind, screen, nonce, err := ReadFrame(remote)
	if err != nil || kind != KindDeviceChallenge || screen != 0 || len(nonce) != 32 {
		return false, errors.New(tr("로그인 화면 기기 확인에 실패했어요.", "Couldn't verify device for login screen."))
	}
	proof, err := SignDeviceProof(key, nonce, hello)
	if err != nil {
		return false, err
	}
	if err := WriteFrame(remote, KindDeviceProof, 0, proof); err != nil {
		return false, err
	}

	kind, _, data, err := ReadFrame(remote)
	if err != nil {
		return false, err
	}
	if kind == KindFailure {
		return false, errors.New(string(data))
	}
	if kind != KindKeepAlive {
		return false, errors.New(tr("Mac 로그인 화면을 열지 못했어요.", "Couldn't open the Mac login screen."))
	}
	_ = remote.SetDeadline(time.Time{})

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return false, err
	}
	defer listener.Close()

	port := listener.Addr().(*net.TCPAddr).Port
	onStatus(fmt.Sprintf(
		tr("VNC 화면(127.0.0.1:%d)에서 보내는 맥의 계정 암호를 입력하세요.", "Enter the host Mac password in the VNC viewer (127.0.0.1:%d)."),
		port,
	))
	launchLocalVNC(port)

	var writeMu sync.Mutex
	writeLogin := func(frame byte, stream uint16, payload []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		var hdr [5]byte
		hdr[0] = frame
		binary.BigEndian.PutUint16(hdr[1:3], stream)
		binary.BigEndian.PutUint16(hdr[3:5], uint16(len(payload)))
		if _, err := remote.Write(hdr[:]); err != nil {
			return err
		}
		if len(payload) > 0 {
			_, err := remote.Write(payload)
			return err
		}
		return nil
	}

	var streamsMu sync.Mutex
	streams := make(map[uint16]net.Conn)
	var nextID uint16 = 1

	closeAll := func() {
		streamsMu.Lock()
		for id, c := range streams {
			_ = c.Close()
			delete(streams, id)
		}
		streamsMu.Unlock()
	}
	defer closeAll()

	bridgeCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Keepalive loop.
	go func() {
		t := time.NewTicker(10 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-bridgeCtx.Done():
				return
			case <-t.C:
				if writeLogin(loginFrameKeepAlive, 0, nil) != nil {
					cancel()
					return
				}
			}
		}
	}()

	// Accept local VNC connections.
	go func() {
		for {
			local, aerr := listener.Accept()
			if aerr != nil {
				return
			}
			streamsMu.Lock()
			if len(streams) >= loginMaxStreams {
				streamsMu.Unlock()
				_ = local.Close()
				continue
			}
			sid := nextID
			nextID++
			streams[sid] = local
			streamsMu.Unlock()

			if writeLogin(loginFrameOpen, sid, nil) != nil {
				_ = local.Close()
				return
			}
			go func(id uint16, conn net.Conn) {
				defer func() {
					_ = conn.Close()
					streamsMu.Lock()
					delete(streams, id)
					streamsMu.Unlock()
					_ = writeLogin(loginFrameClose, id, nil)
				}()
				buf := make([]byte, loginMaxFrame)
				for {
					n, rerr := conn.Read(buf)
					if n > 0 {
						if writeLogin(loginFrameData, id, buf[:n]) != nil {
							return
						}
					}
					if rerr != nil {
						return
					}
				}
			}(sid, local)
		}
	}()

	go func() {
		<-bridgeCtx.Done()
		_ = remote.Close()
		_ = listener.Close()
	}()

	var hdr [5]byte
	for {
		if _, err := io.ReadFull(remote, hdr[:]); err != nil {
			// When the user finishes Mac login, the host terminates the login-window relay cleanly.
			if bridgeCtx.Err() == nil {
				return true, nil
			}
			return false, err
		}
		fType := hdr[0]
		sid := binary.BigEndian.Uint16(hdr[1:3])
		fLen := int(binary.BigEndian.Uint16(hdr[3:5]))
		if fLen > loginMaxFrame {
			return false, errors.New("login stream frame too large")
		}
		var payload []byte
		if fLen > 0 {
			payload = make([]byte, fLen)
			if _, err := io.ReadFull(remote, payload); err != nil {
				return true, nil
			}
		}
		switch fType {
		case loginFrameData:
			streamsMu.Lock()
			local := streams[sid]
			streamsMu.Unlock()
			if local != nil && len(payload) > 0 {
				if _, werr := local.Write(payload); werr != nil {
					_ = local.Close()
				}
			}
		case loginFrameClose:
			streamsMu.Lock()
			if local := streams[sid]; local != nil {
				_ = local.Close()
				delete(streams, sid)
			}
			streamsMu.Unlock()
		case loginFrameKeepAlive:
		}
	}
}

func launchLocalVNC(port int) {
	uri := fmt.Sprintf("vnc://127.0.0.1:%d", port)
	candidates := [][]string{
		{"remmina", "-c", uri},
		{"vncviewer", fmt.Sprintf("127.0.0.1::%d", port)},
		{"xdg-open", uri},
	}
	for _, args := range candidates {
		if _, err := exec.LookPath(args[0]); err == nil {
			cmd := exec.Command(args[0], args[1:]...)
			if err := cmd.Start(); err == nil {
				go func() { _ = cmd.Wait() }()
				return
			}
		}
	}
}
