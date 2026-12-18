package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Full Linux DIY update support matching ReceiverUpdate.swift.
const (
	updatePhaseVersion  uint32 = 1
	updatePhaseOffer    uint32 = 2
	updatePhaseChunk    uint32 = 3
	updatePhaseComplete uint32 = 4
	updatePhaseResult   uint32 = 5
	updatePhaseRequest  uint32 = 6

	updateCheckOnlyGreeting byte = 2
	updateMaxSize                = 16 * 1024 * 1024
	updateChunkSize              = 32 * 1024
)

type UpdateOffer struct {
	Version  string `json:"version"`
	Size     int    `json:"size"`
	Checksum string `json:"checksum"`
	Platform string `json:"platform,omitempty"`
}

func parseSemver(label string) ([3]int, bool) {
	var out [3]int
	clean := strings.TrimPrefix(strings.TrimSpace(label), "v")
	if idx := strings.IndexAny(clean, "+-"); idx >= 0 {
		clean = clean[:idx]
	}
	parts := strings.Split(clean, ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		v, err := strconv.Atoi(p)
		if err != nil || v < 0 || v > 999999 {
			return out, false
		}
		out[i] = v
	}
	return out, true
}

func isNewerVersion(candidate, current string) bool {
	a, okA := parseSemver(candidate)
	b, okB := parseSemver(current)
	if !okA || !okB {
		return false
	}
	for i := 0; i < 3; i++ {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

func currentLinuxVersionLabel() string {
	v, ok := parseSemver(releaseVersion)
	if !ok {
		return "1.0.24+linux"
	}
	return fmt.Sprintf("%d.%d.%d+linux", v[0], v[1], v[2])
}

func verifyLinuxUpdatePayload(offer UpdateOffer, payload []byte, currentProfile Profile) error {
	if !isNewerVersion(offer.Version, releaseVersion) {
		return errors.New(tr("이미 최신 버전이에요.", "Already up to date."))
	}
	if offer.Platform != "" && offer.Platform != "linux" {
		return errors.New(tr("리눅스용 업데이트 파일이 아니에요.", "Update package is not for Linux."))
	}
	if len(payload) != offer.Size || offer.Size < 1024 || offer.Size > updateMaxSize {
		return errors.New(tr("받은 업데이트 파일 크기가 맞지 않아요.", "Update file size mismatch."))
	}
	sum := sha256.Sum256(payload)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), offer.Checksum) {
		return errors.New(tr("받은 업데이트 파일의 무결성 검사에 실패했어요.", "Update checksum verification failed."))
	}
	// Must be a real 64-bit Linux ELF binary (never a macOS .dmg!)
	if len(payload) < 5 || !bytes.Equal(payload[:4], []byte{0x7f, 'E', 'L', 'F'}) || payload[4] != 2 {
		return errors.New(tr("리눅스 실행 파일(ELF 64-bit)이 아니에요.", "Received file is not a 64-bit Linux ELF executable."))
	}

	// Stage to a temp file, verify attached SR04CONF profile matches our host, and run --self-test.
	dir, err := configDir()
	if err != nil {
		return err
	}
	updDir := filepath.Join(dir, "Updates")
	if err := os.MkdirAll(updDir, 0700); err != nil {
		return err
	}
	staged := filepath.Join(updDir, fmt.Sprintf("final-fusion-receiver-%s.tmp", offer.Version))
	if err := os.WriteFile(staged, payload, 0755); err != nil {
		return err
	}
	newProfile, err := readAttachedProfile(staged)
	if err != nil {
		_ = os.Remove(staged)
		return errors.New(tr("업데이트 파일에서 연결 정보를 읽지 못했어요.", "Couldn't read connection profile from update."))
	}
	if newProfile.Relay != currentProfile.Relay || newProfile.Room != currentProfile.Room ||
		newProfile.Pin != currentProfile.Pin || newProfile.Invitation != currentProfile.Invitation {
		_ = os.Remove(staged)
		return errors.New(tr("이 컴퓨터의 연결 정보와 다른 업데이트 파일이에요.", "Update profile doesn't match this host."))
	}
	cmd := exec.Command(staged, "--self-test")
	if out, err := cmd.CombinedOutput(); err != nil {
		_ = os.Remove(staged)
		return fmt.Errorf(tr("새 버전 자체 진단에 실패했어요: %s", "New version self-test failed: %s"), strings.TrimSpace(string(out)))
	}
	return nil
}

func installStagedLinuxUpdate(version string) (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	staged := filepath.Join(dir, "Updates", fmt.Sprintf("final-fusion-receiver-%s.tmp", version))
	execPath, err := os.Executable()
	if err != nil {
		return "", err
	}
	realExec, err := filepath.EvalSymlinks(execPath)
	if err == nil {
		execPath = realExec
	}
	targetTmp := execPath + ".new"
	data, err := os.ReadFile(staged)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(targetTmp, data, 0755); err != nil {
		return "", err
	}
	if err := os.Rename(targetTmp, execPath); err != nil {
		_ = os.Remove(targetTmp)
		return "", err
	}
	_ = os.Remove(staged)
	return execPath, nil
}

// CheckAndApplyDIYUpdate connects with checkOnlyGreeting (2), checks host version,
// downloads & verifies the Linux binary if newer, installs it atomically, and relaunches.
func CheckAndApplyDIYUpdate(ctx context.Context, profile Profile, onStatus func(string, string)) (restarted bool, err error) {
	onStatus(tr("새 버전을 확인하고 있어요…", "Checking for a new version…"), "busy")
	dir, err := configDir()
	if err != nil {
		return false, err
	}
	key, err := ReceiverKey(dir, profile)
	if err != nil {
		return false, err
	}

	conn, _, err := ConnectRelayTLS(ctx, profile, key, false)
	if err != nil {
		return false, err
	}
	defer conn.Close()

	inv, err := hex.DecodeString(profile.Invitation)
	if err != nil || len(inv) != 16 {
		return false, errors.New(tr("연결 설정이 올바르지 않아요.", "Invalid connection settings."))
	}
	devID := sha256.Sum256(DevicePublicKey(key))
	hello := make([]byte, 49)
	copy(hello[:16], inv)
	copy(hello[16:48], devID[:])
	hello[48] = updateCheckOnlyGreeting

	var writeMu sync.Mutex
	sendFrame := func(kind byte, screen uint32, data []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
		return WriteFrame(conn, kind, screen, data)
	}
	if err := sendFrame(KindHello, 0, hello); err != nil {
		return false, err
	}

	hbCtx, hbCancel := context.WithCancel(ctx)
	defer hbCancel()
	var hbOnce sync.Once
	startHeartbeat := func() {
		hbOnce.Do(func() {
			go func() {
				ticker := time.NewTicker(2 * time.Second)
				defer ticker.Stop()
				for {
					select {
					case <-hbCtx.Done():
						return
					case <-ticker.C:
						_ = sendFrame(KindKeepAlive, 0, nil)
					}
				}
			}()
		})
	}

	var downloadOffer *UpdateOffer
	var payload []byte
	requested := false
	greetingForProof := hello

	for {
		_ = conn.SetReadDeadline(time.Now().Add(25 * time.Second))
		kind, screen, data, rerr := ReadFrame(conn)
		if rerr != nil {
			if requested && downloadOffer == nil {
				return false, errors.New(tr(
					"보내는 맥이 아직 리눅스 DIY 업데이트를 지원하지 않는 이전 버전이에요. 보내는 맥의 파이널 퓨전을 새 버전으로 올리면 자동 업데이트를 쓸 수 있어요.",
					"The host Mac is running an older version without Linux DIY update support. Update the host Mac app first.",
				))
			}
			return false, errors.New(tr("새 버전을 확인하지 못했어요. 보내는 맥이 보내기 중인지 확인해 주세요.", "Couldn't check for updates. Make sure the host Mac is sharing."))
		}

		switch kind {
		case KindDeviceChallenge:
			proof, perr := SignDeviceProof(key, data, greetingForProof)
			if perr != nil || sendFrame(KindDeviceProof, 0, proof) != nil {
				return false, errors.New(tr("기기 확인에 실패했어요.", "Device verification failed."))
			}
			greetingForProof = nil

		case KindPairing:
			return false, errors.New(tr(
				"먼저 ‘연결하기’를 눌러 6자리 번호로 기기 허용을 한 번 마친 뒤 DIY 업데이트를 확인해 주세요.",
				"Please click Connect and approve this device with the 6-digit code once before checking for updates.",
			))

		case KindFailure:
			return false, errors.New(strings.TrimSpace(string(data)))

		case KindKeepAlive:
			_ = sendFrame(KindKeepAlive, 0, data)

		case KindReceiverUpdate:
			switch screen {
			case updatePhaseVersion:
				startHeartbeat()
				hostVer := strings.TrimSpace(string(data))
				if !isNewerVersion(hostVer, releaseVersion) {
					onStatus(fmt.Sprintf(tr("이미 최신 버전이에요 (v%s).", "Already up to date (v%s)."), releaseVersion), "success")
					return false, nil
				}
				onStatus(fmt.Sprintf(tr("새 버전(v%s)을 발견했어요! 내려받는 중…", "Found new version (v%s)! Downloading…"), hostVer), "busy")
				if err := sendFrame(KindReceiverUpdate, updatePhaseVersion, []byte(currentLinuxVersionLabel())); err != nil {
					return false, err
				}
				if err := sendFrame(KindReceiverUpdate, updatePhaseRequest, nil); err != nil {
					return false, err
				}
				requested = true

			case updatePhaseOffer:
				var off UpdateOffer
				if json.Unmarshal(data, &off) != nil || !isNewerVersion(off.Version, releaseVersion) ||
					off.Size < 1024 || off.Size > updateMaxSize {
					_ = sendFrame(KindReceiverUpdate, updatePhaseResult, []byte{0})
					return false, errors.New(tr("새 버전 정보가 올바르지 않아요.", "Invalid update offer."))
				}
				downloadOffer = &off
				payload = make([]byte, 0, off.Size)
				onStatus(fmt.Sprintf(tr("새 버전(v%s)을 받는 중 · 0%%", "Downloading v%s · 0%%"), off.Version), "busy")

			case updatePhaseChunk:
				if downloadOffer == nil || len(data) == 0 || len(data) > updateChunkSize || len(payload)+len(data) > downloadOffer.Size {
					_ = sendFrame(KindReceiverUpdate, updatePhaseResult, []byte{0})
					return false, errors.New(tr("업데이트 전송 중 오류가 났어요.", "Update transfer error."))
				}
				payload = append(payload, data...)
				pct := len(payload) * 100 / downloadOffer.Size
				onStatus(fmt.Sprintf(tr("새 버전(v%s)을 받는 중 · %d%%", "Downloading v%s · %d%%"), downloadOffer.Version, pct), "busy")

			case updatePhaseComplete:
				if downloadOffer == nil {
					return false, errors.New(tr("업데이트 정보를 받지 못했어요.", "Missing update offer."))
				}
				onStatus(tr("새 버전 파일을 검사하고 있어요…", "Verifying update…"), "busy")
				if verr := verifyLinuxUpdatePayload(*downloadOffer, payload, profile); verr != nil {
					_ = sendFrame(KindReceiverUpdate, updatePhaseResult, []byte{0})
					return false, verr
				}
				_ = sendFrame(KindReceiverUpdate, updatePhaseResult, []byte{1})
				newExec, ierr := installStagedLinuxUpdate(downloadOffer.Version)
				if ierr != nil {
					return false, ierr
				}
				hbCancel()
				_ = conn.Close()
				onStatus(fmt.Sprintf(tr("v%s 설치 완료! 앱을 다시 여는 중…", "Installed v%s! Restarting…"), downloadOffer.Version), "success")
				time.Sleep(400 * time.Millisecond)
				_ = syscall.Exec(newExec, os.Args, os.Environ())
				return true, nil
			}
		}
	}
}
