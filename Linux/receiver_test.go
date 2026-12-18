package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMediaSelfTest(t *testing.T) {
	if err := MediaSelfTest(); err != nil {
		t.Fatalf("MediaSelfTest failed: %v", err)
	}
}

func TestProfileTrailerRoundTrip(t *testing.T) {
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "fake-elf")
	if err := os.WriteFile(bin, []byte("ELF-DUMMY-HEADER-DATA"), 0755); err != nil {
		t.Fatal(err)
	}
	inter := true
	orig := Profile{
		Relay:         "https://relay.example.com",
		Room:          strings.Repeat("a3", 32),
		Pin:           strings.Repeat("d1", 32),
		MacPin:        strings.Repeat("b2", 32),
		Invitation:    strings.Repeat("e2", 16),
		InteractionV1: &inter,
	}
	raw, err := json.Marshal(orig)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(bin, os.O_WRONLY|os.O_APPEND, 0755)
	if err != nil {
		t.Fatal(err)
	}
	var tail []byte
	tail = append(tail, raw...)
	tail = binary.BigEndian.AppendUint32(tail, uint32(len(raw)))
	tail = append(tail, []byte(configTrailer)...)
	if _, err := f.Write(tail); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	got, err := LoadProfile(bin, "")
	if err != nil {
		t.Fatalf("LoadProfile failed: %v", err)
	}
	if got.Relay != orig.Relay || got.Room != orig.Room || got.Pin != orig.Pin || got.MacPin != orig.MacPin || got.Invitation != orig.Invitation {
		t.Fatalf("profile mismatch: got %+v want %+v", got, orig)
	}
}

func TestHello58ByteNativePixels(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hello, err := BuildHello(strings.Repeat("e2", 16), DevicePublicKey(key), ResNative, 1280, 800, 2560, 1600, true, true, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(hello) != 58 {
		t.Fatalf("expected 58-byte native hello, got %d", len(hello))
	}
	if hello[48]&directProtocolBit == 0 {
		t.Fatalf("expected direct bit set")
	}
	if hello[49] != 3 {
		t.Fatalf("expected flags=3 (localCursor|matchDisplay), got %d", hello[49])
	}
	pw := binary.BigEndian.Uint16(hello[54:56])
	ph := binary.BigEndian.Uint16(hello[56:58])
	if pw != 2560 || ph != 1600 {
		t.Fatalf("expected native 2560x1600, got %dx%d", pw, ph)
	}
}

func TestDeviceProofVerification(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	nonce := randomBytes(32)
	greeting := randomBytes(58)
	proof, err := SignDeviceProof(key, nonce, greeting)
	if err != nil {
		t.Fatal(err)
	}
	if len(proof) != devicePublicKeyBytes+deviceSignatureBytes {
		t.Fatalf("unexpected proof len %d", len(proof))
	}
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), proof[:devicePublicKeyBytes])
	if err != nil {
		t.Fatal(err)
	}
	msg := append(append([]byte("final-fusion-device-v2"), nonce...), greeting...)
	digest := sha256.Sum256(msg)
	r := new(big.Int).SetBytes(proof[devicePublicKeyBytes : devicePublicKeyBytes+32])
	s := new(big.Int).SetBytes(proof[devicePublicKeyBytes+32:])
	if !ecdsa.Verify(pub, digest[:], r, s) {
		t.Fatalf("device proof signature failed verification")
	}
}

func TestKeymapMacShortcutsAndKoreanCaps(t *testing.T) {
	ks := NewKeyState("mac")

	// CapsLock -> koreanCaps
	out := ks.HandleKey(1, sdlScancodeCapsLock, true, false, true, true, false)
	if len(out.Inputs) != 1 || out.Inputs[0].Action != "koreanCaps" {
		t.Fatalf("expected koreanCaps, got %+v", out.Inputs)
	}

	// Cmd+Shift+3 -> screenshotFull
	ks.HandleKey(1, sdlScancodeLGUI, true, false, true, true, false)
	ks.HandleKey(1, sdlScancodeLShift, true, false, true, true, false)
	out = ks.HandleKey(1, sdlScancode3, true, false, true, true, false)
	if out.ScreenshotAction != "screenshotFull" {
		t.Fatalf("expected screenshotFull, got %+v", out)
	}
	// Cmd+Shift+4 -> screenshotArea
	out = ks.HandleKey(1, sdlScancode4, true, false, true, true, false)
	if out.ScreenshotAction != "screenshotArea" {
		t.Fatalf("expected screenshotArea, got %+v", out)
	}
	// Release
	ks.HandleKey(1, sdlScancodeLShift, false, false, true, true, false)
	ks.HandleKey(1, sdlScancodeLGUI, false, false, true, true, false)

	// Exit combo: Ctrl + Option + Command + Esc (safe on Linux; never triggers TTY switch)
	ks.HandleKey(1, sdlScancodeLCtrl, true, false, true, true, false)
	ks.HandleKey(1, sdlScancodeLAlt, true, false, true, true, false)
	ks.HandleKey(1, sdlScancodeLGUI, true, false, true, true, false)
	out = ks.HandleKey(1, sdlScancodeEscape, true, false, true, true, false)
	if !out.ExitViewer {
		t.Fatalf("expected ExitViewer on Ctrl+Alt+Super+Esc")
	}
}

func TestTrackpadGestures(t *testing.T) {
	var g TrackpadGestureRecognizer
	// 3-finger swipe up -> missionControl
	p1 := []TouchPoint{{0.3, 0.3}, {0.5, 0.3}, {0.7, 0.3}}
	p2 := []TouchPoint{{0.3, 0.45}, {0.5, 0.45}, {0.7, 0.45}}
	if act := g.Update(p1, 1.0, 0.72, true, true); act != "" {
		t.Fatalf("unexpected early action %s", act)
	}
	if act := g.Update(p2, 1.1, 0.72, true, true); act != "missionControl" {
		t.Fatalf("expected missionControl, got %q", act)
	}
	g.Update(nil, 1.2, 0.72, true, true)

	// 4-finger spread -> showDesktop
	s1 := []TouchPoint{{0.45, 0.45}, {0.55, 0.45}, {0.45, 0.55}, {0.55, 0.55}}
	s2 := []TouchPoint{{0.25, 0.25}, {0.75, 0.25}, {0.25, 0.75}, {0.75, 0.75}}
	g.Update(s1, 2.0, 0.72, true, true)
	if act := g.Update(s2, 2.1, 0.72, true, true); act != "showDesktop" {
		t.Fatalf("expected showDesktop, got %q", act)
	}

	// 2-finger pinch out -> zoomIn
	var p TrackpadPinchRecognizer
	p.Update([]TouchPoint{{0.4, 0.5}, {0.6, 0.5}})
	if act := p.Update([]TouchPoint{{0.3, 0.5}, {0.7, 0.5}}); act != "zoomIn" {
		t.Fatalf("expected zoomIn, got %q", act)
	}
}

func TestClipboardParcelValidation(t *testing.T) {
	names, files, total, ok := validateParcelParts([]ParcelPart{
		{Type: "file", Size: 100, Name: "../../evil/report.pdf"},
		{Type: "file", Size: 200, Name: "report.pdf"},
	})
	if !ok || files != 2 || total != 300 {
		t.Fatalf("expected valid parcel, got ok=%v files=%d total=%d", ok, files, total)
	}
	if names[0] != "report.pdf" || names[1] != "report 2.pdf" {
		t.Fatalf("unexpected sanitized names: %v", names)
	}

	// Reject mixed file + text
	if _, _, _, ok := validateParcelParts([]ParcelPart{
		{Type: "file", Size: 10, Name: "a.txt"},
		{Type: "text", Size: 10},
	}); ok {
		t.Fatalf("expected mixed file/text parcel to be rejected")
	}
}

func TestLinuxUpdateValidation(t *testing.T) {
	if !isNewerVersion("1.0.25", "1.0.24") {
		t.Fatalf("expected 1.0.25 > 1.0.24")
	}
	if isNewerVersion("1.0.24", "1.0.24") {
		t.Fatalf("expected 1.0.24 not newer than 1.0.24")
	}
	if got := currentLinuxVersionLabel(); !strings.HasSuffix(got, "+linux") {
		t.Fatalf("expected +linux suffix, got %s", got)
	}
	// Reject non-ELF payload (such as a macOS DMG)
	fakeDMG := make([]byte, 2048)
	copy(fakeDMG, []byte("DMG-NOT-ELF"))
	sum := sha256.Sum256(fakeDMG)
	off := UpdateOffer{
		Version:  "9.9.9",
		Size:     len(fakeDMG),
		Checksum: strings.Repeat("00", 32),
		Platform: "linux",
	}
	off.Checksum = hexEncode(sum[:])
	if err := verifyLinuxUpdatePayload(off, fakeDMG, Profile{}); err == nil {
		t.Fatalf("expected non-ELF update payload to be rejected")
	}
}

func hexEncode(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, v := range b {
		out[i*2] = digits[v>>4]
		out[i*2+1] = digits[v&0x0f]
	}
	return string(out)
}
