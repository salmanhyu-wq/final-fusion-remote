package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	sessionMode := flag.Bool("session", false, "Run isolated SDL2+FFmpeg+Opus viewer session")
	autoConnect := flag.Bool("connect", false, "Connect immediately on startup")
	profilePath := flag.String("profile", "", "Optional explicit path to Receiver.json")
	selfTest := flag.Bool("self-test", false, "Run built-in media & protocol self-tests")
	showVersion := flag.Bool("version", false, "Print version")
	flag.Parse()

	if *showVersion {
		fmt.Println(releaseVersion)
		return
	}

	if *selfTest {
		if err := MediaSelfTest(); err != nil {
			fmt.Fprintln(os.Stderr, "MEDIA SELF-TEST FAILED:", err)
			os.Exit(1)
		}
		fmt.Println("FINAL FUSION LINUX SELF-TEST OK:", releaseVersion)
		return
	}

	execPath, _ := os.Executable()

	if *sessionMode {
		s := loadSettings()
		scanner := bufio.NewScanner(os.Stdin)
		if scanner.Scan() {
			_ = json.Unmarshal(scanner.Bytes(), &s)
		}
		profile, err := LoadProfile(execPath, *profilePath)
		if err != nil {
			emitSessionEvent(SessionEvent{Type: "ended", Tone: "error", Message: err.Error()})
			os.Exit(1)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()

		if err := RunViewerSession(ctx, profile, s, emitSessionEvent); err != nil {
			emitSessionEvent(SessionEvent{Type: "ended", Tone: "error", Message: err.Error()})
			os.Exit(1)
		}
		emitSessionEvent(SessionEvent{Type: "ended", Tone: "idle", Message: tr("연결을 끝냈어요.", "Disconnected.")})
		return
	}

	// Verify profile early so the user sees a helpful message if opened without one.
	RunGTKUI(*profilePath, *autoConnect)
}
