package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/coder/websocket"
)

const (
	configTrailer            = "SR04CONF"
	directProtocol           = "studio-direct-1"
	nativePixelsProtocol     = "studio-direct-2"
	loginWindowProtocol      = "studio-mac-login-3"
	legacyLoginWindowProto   = "studio-mac-login-2"
	devicePublicKeyBytes     = 65
	deviceSignatureBytes     = 64
	directProtocolBit    byte = 0x80
)

var relayHostPattern = regexp.MustCompile(`^[A-Za-z0-9]+(?:[A-Za-z0-9-]*[A-Za-z0-9])?(?:\.[A-Za-z0-9]+(?:[A-Za-z0-9-]*[A-Za-z0-9])?)+$`)

type Profile struct {
	Relay         string `json:"relay"`
	Room          string `json:"room"`
	Pin           string `json:"pin"`
	Invitation    string `json:"invitation"`
	MacPin        string `json:"macPin,omitempty"`
	InteractionV1 *bool  `json:"interactionV1,omitempty"`
}

func validHex(s string, byteCount int) bool {
	if len(s) != byteCount*2 {
		return false
	}
	b, err := hex.DecodeString(s)
	return err == nil && len(b) == byteCount
}

func relayOrigin(value string) (*url.URL, error) {
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || !relayHostPattern.MatchString(u.Host) ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New(tr("https://로 시작하는 연결 서버 주소를 확인하세요.", "Check the connection server address. It must start with https://."))
	}
	u.Path = ""
	return u, nil
}

func (p Profile) Valid() bool {
	if _, err := relayOrigin(p.Relay); err != nil {
		return false
	}
	if !validHex(p.Room, 32) || !validHex(p.Pin, 32) || !validHex(p.Invitation, 16) {
		return false
	}
	if p.MacPin != "" && !validHex(p.MacPin, 32) {
		return false
	}
	return true
}

func (p Profile) InteractiveEnabled() bool {
	return p.InteractionV1 == nil || *p.InteractionV1
}

func LoadProfile(execPath, explicitPath string) (Profile, error) {
	if explicitPath != "" {
		return readProfileJSON(explicitPath)
	}
	if p, err := readAttachedProfile(execPath); err == nil {
		return p, nil
	}
	if execPath != "" {
		if p, err := readProfileJSON(filepath.Join(filepath.Dir(execPath), "Receiver.json")); err == nil {
			return p, nil
		}
	}
	if dir, err := configDir(); err == nil {
		if p, err := readProfileJSON(filepath.Join(dir, "Receiver.json")); err == nil {
			return p, nil
		}
	}
	return Profile{}, errors.New(tr(
		"이 파일에는 보내는 맥의 연결 정보가 없어요. 보내는 맥에서 리눅스 받는 앱을 다시 만들어 주세요.",
		"This file doesn't contain the host Mac's connection details. Export the Linux viewer again on the host Mac.",
	))
}

func readProfileJSON(path string) (Profile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Profile{}, err
	}
	if len(raw) < 20 || len(raw) > 8192 {
		return Profile{}, errors.New(tr("연결 설정 파일 크기가 올바르지 않아요.", "Invalid connection settings file size."))
	}
	var p Profile
	if err := json.Unmarshal(raw, &p); err != nil || !p.Valid() {
		return Profile{}, errors.New(tr("연결 설정이 올바르지 않아요.", "The connection settings are invalid."))
	}
	return p, nil
}

func readAttachedProfile(path string) (Profile, error) {
	var p Profile
	f, err := os.Open(path)
	if err != nil {
		return p, err
	}
	defer f.Close()
	tail := make([]byte, len(configTrailer)+4)
	if _, err = f.Seek(-int64(len(tail)), io.SeekEnd); err != nil {
		return p, err
	}
	if _, err = io.ReadFull(f, tail); err != nil || string(tail[4:]) != configTrailer {
		return p, errors.New("no attached profile trailer")
	}
	n := binary.BigEndian.Uint32(tail[:4])
	if n < 20 || n > 8192 {
		return p, errors.New(tr("연결 설정을 읽을 수 없어요.", "Couldn't read the connection settings."))
	}
	if _, err = f.Seek(-int64(len(tail))-int64(n), io.SeekEnd); err != nil {
		return p, err
	}
	data := make([]byte, n)
	if _, err = io.ReadFull(f, data); err != nil {
		return p, err
	}
	if json.Unmarshal(data, &p) != nil || !p.Valid() {
		return Profile{}, errors.New(tr("연결 설정이 올바르지 않아요.", "The connection settings are invalid."))
	}
	return p, nil
}

func randomBytes(size int) []byte {
	b := make([]byte, size)
	_, _ = rand.Read(b)
	return b
}

func loadOrCreateToken(path string) ([]byte, error) {
	if data, err := os.ReadFile(path); err == nil {
		if len(data) != 32 {
			return nil, errors.New(tr("저장된 기기 정보를 읽을 수 없어요.", "Couldn't read the saved device info."))
		}
		return data, nil
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	data := randomBytes(32)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if os.IsExist(err) {
		return loadOrCreateToken(path)
	}
	if err != nil {
		return nil, err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, err
	}
	return data, f.Close()
}

func ReceiverKey(dir string, p Profile) (*ecdsa.PrivateKey, error) {
	origin, err := relayOrigin(p.Relay)
	if err != nil {
		return nil, err
	}
	scopeInput := strings.ToLower(origin.Host + ":" + p.Room + ":" + p.Pin + ":" + p.MacPin)
	scope := sha256.Sum256([]byte(scopeInput))
	keyPath := filepath.Join(dir, fmt.Sprintf("device-v2-%x.key", scope))
	seed, err := loadOrCreateToken(keyPath)
	if err != nil {
		return nil, err
	}
	return ecdsa.ParseRawPrivateKey(elliptic.P256(), seed)
}

func DevicePublicKey(key *ecdsa.PrivateKey) []byte {
	pub, _ := key.PublicKey.Bytes()
	return pub
}

func SignRawP256(key *ecdsa.PrivateKey, message []byte) ([]byte, error) {
	hash := sha256.Sum256(message)
	r, s, err := ecdsa.Sign(rand.Reader, key, hash[:])
	if err != nil {
		return nil, err
	}
	sig := make([]byte, deviceSignatureBytes)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return sig, nil
}

func SignDeviceProof(key *ecdsa.PrivateKey, nonce, greeting []byte) ([]byte, error) {
	if len(nonce) != 32 {
		return nil, errors.New("invalid device challenge nonce")
	}
	msg := bytes.Join([][]byte{[]byte("final-fusion-device-v2"), nonce, greeting}, nil)
	sig, err := SignRawP256(key, msg)
	if err != nil {
		return nil, err
	}
	pub := DevicePublicKey(key)
	out := make([]byte, 0, len(pub)+len(sig))
	out = append(out, pub...)
	out = append(out, sig...)
	return out, nil
}

func ReceiverAuthorization(room, method string, key *ecdsa.PrivateKey) (string, error) {
	stamp := fmt.Sprint(time.Now().Unix())
	nonce := hex.EncodeToString(randomBytes(16))
	message := fmt.Sprintf("final-fusion-relay-v2:%s:%s:%s:%s", method, room, stamp, nonce)
	sig, err := SignRawP256(key, []byte(message))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("FF2 %x %s %s %x", DevicePublicKey(key), stamp, nonce, sig), nil
}

func EnrollmentAuthorization(invitation string) string {
	raw, _ := hex.DecodeString(invitation)
	digest := sha256.Sum256(raw)
	return fmt.Sprintf("Bearer %x", digest)
}

func ClientTLS(p Profile, allowLoginWindow bool) *tls.Config {
	pin, _ := hex.DecodeString(p.Pin)
	var macPin []byte
	if p.MacPin != "" {
		macPin, _ = hex.DecodeString(p.MacPin)
	}
	protos := []string{nativePixelsProtocol, directProtocol}
	if allowLoginWindow {
		protos = append(protos, loginWindowProtocol, legacyLoginWindowProto)
	}
	return &tls.Config{
		MinVersion:         tls.VersionTLS13,
		NextProtos:         protos,
		InsecureSkipVerify: true, // Exact certificate pin verification below replaces system CA store.
		VerifyConnection: func(state tls.ConnectionState) error {
			if len(state.PeerCertificates) < 1 {
				return errors.New(tr("보내는 맥을 확인할 수 없어요.", "Couldn't verify the host Mac."))
			}
			cert := state.PeerCertificates[0]
			hash := sha256.Sum256(cert.Raw)
			now := time.Now()
			if now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
				return errors.New(tr("보내는 맥의 인증서 유효 기간이 지났어요. 받는 앱을 다시 만들어 주세요.", "The host Mac's certificate expired. Export the viewer app again."))
			}
			matchPin := len(pin) == 32 && subtle.ConstantTimeCompare(pin, hash[:]) == 1
			matchMac := len(macPin) == 32 && subtle.ConstantTimeCompare(macPin, hash[:]) == 1
			if !matchPin && !matchMac {
				return errors.New(tr("보내는 맥의 연결 정보가 바뀌었어요. 보내는 맥에서 받는 앱을 다시 만들어 주세요.", "The host Mac's connection info changed. Export the viewer app again on the host Mac."))
			}
			return nil
		},
	}
}

var relayHTTPClient = &http.Client{
	Timeout: 10 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func ConnectRelayTLS(ctx context.Context, p Profile, key *ecdsa.PrivateKey, allowLoginWindow bool) (*tls.Conn, string, error) {
	if !p.Valid() {
		return nil, "", errors.New(tr("연결 설정을 읽을 수 없어요.", "Couldn't read the connection settings."))
	}
	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	origin, err := relayOrigin(p.Relay)
	if err != nil {
		return nil, "", err
	}
	room := strings.ToLower(p.Room)
	path := "/v2/receiver/" + room

	probeAuth, err := ReceiverAuthorization(room, http.MethodHead, key)
	if err != nil {
		return nil, "", err
	}
	probeURL := *origin
	probeURL.Path = path
	req, err := http.NewRequestWithContext(dialCtx, http.MethodHead, probeURL.String(), nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Authorization", probeAuth)
	resp, err := relayHTTPClient.Do(req)
	if err != nil {
		return nil, "", errors.New(tr("연결 서버에 닿지 않았어요. 인터넷 연결을 확인하세요.", "Couldn't reach the connection server. Check your internet."))
	}
	_ = resp.Body.Close()

	var authHeader string
	switch resp.StatusCode {
	case http.StatusNoContent:
		authHeader, err = ReceiverAuthorization(room, http.MethodGet, key)
		if err != nil {
			return nil, "", err
		}
	case http.StatusForbidden:
		path = "/v2/enroll/" + room
		authHeader = EnrollmentAuthorization(p.Invitation)
	default:
		return nil, "", fmt.Errorf(tr("연결 서버 응답이 올바르지 않아요 (%d).", "Unexpected relay server response (%d)."), resp.StatusCode)
	}

	wsURL := *origin
	wsURL.Scheme = "wss"
	wsURL.Path = path
	socket, httpResp, err := websocket.Dial(dialCtx, wsURL.String(), &websocket.DialOptions{
		HTTPHeader:      http.Header{"Authorization": {authHeader}},
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		if httpResp != nil && httpResp.StatusCode == http.StatusConflict {
			return nil, "", errors.New(tr("다른 기기가 이미 연결 중이에요. 잠시 뒤 다시 시도하세요.", "Another device is already connected. Try again in a moment."))
		}
		return nil, "", errors.New(tr("보내는 맥에 연결하지 못했어요. 보내는 맥이 보내기 중인지 확인하세요.", "Couldn't connect to the host Mac. Make sure it is sharing."))
	}
	socket.SetReadLimit(65536)

	pipe := websocket.NetConn(context.Background(), socket, websocket.MessageBinary)
	conn := tls.Client(pipe, ClientTLS(p, allowLoginWindow))
	if err := conn.HandshakeContext(dialCtx); err != nil {
		_ = socket.CloseNow()
		return nil, "", err
	}
	alpn := conn.ConnectionState().NegotiatedProtocol
	return conn, alpn, nil
}

func DialDirectTLS(ctx context.Context, p Profile, ip string, port uint16) (*tls.Conn, error) {
	dialer := &net.Dialer{Timeout: 2 * time.Second}
	raw, err := dialer.DialContext(ctx, "tcp4", fmt.Sprintf("%s:%d", ip, port))
	if err != nil {
		return nil, err
	}
	if tcp, ok := raw.(*net.TCPConn); ok {
		_ = tcp.SetNoDelay(true)
	}
	conn := tls.Client(raw, ClientTLS(p, false))
	if err := conn.HandshakeContext(ctx); err != nil {
		_ = raw.Close()
		return nil, err
	}
	return conn, nil
}

// Keep unused x509 import satisfied if needed in tests.
var _ = x509.ParseCertificate
