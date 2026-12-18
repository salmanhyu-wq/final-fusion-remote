package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Full bidirectional implementation of Clipboard.swift's Kind.parcel protocol.

const (
	parcelPhaseBegin   byte = 1
	parcelPhaseChunk   byte = 2
	parcelPhaseEnd     byte = 3
	parcelPhaseCancel  byte = 4
	parcelPhaseSkipped byte = 5

	parcelChunkSize     = 30_000
	parcelMaxText       = 4 * 1024 * 1024
	parcelMaxImage      = 32 * 1024 * 1024
	parcelMaxFiles      = 200 * 1024 * 1024
	parcelMaxFileCount  = 64
	parcelMaxStoredByte = 2 * parcelMaxFiles
)

type ParcelPart struct {
	Type string `json:"type"`
	Size int    `json:"size"`
	Name string `json:"name,omitempty"`
}

type ParcelHeader struct {
	Parts      []ParcelPart `json:"parts"`
	Screenshot *bool        `json:"screenshot,omitempty"`
}

func (h ParcelHeader) IsScreenshot() bool {
	return h.Screenshot != nil && *h.Screenshot && len(h.Parts) == 1 && h.Parts[0].Type == "png" && h.Parts[0].Size > 0
}

type incomingParcel struct {
	id           uint32
	parts        []ParcelPart
	names        []string // empty string for non-file parts
	isScreenshot bool
	files        int
	total        int
	index        int
	filled       int
	received     int
	lastPercent  int
	buffers      [][]byte
	dir          string
	file         *os.File
	paths        []string
}

type ClipboardManager struct {
	folder   string
	sendFunc func(parcelID uint32, payload []byte) bool
	onNotice func(text string)

	mu              sync.Mutex
	nextID          uint32
	incoming        *incomingParcel
	keptDir         string
	lastDigest      [32]byte
	hasLastDigest   bool
	xclipAvailable  bool
	xclipHoldCmd    *exec.Cmd
	cancel          context.CancelFunc
}

func NewClipboardManager(folder string, sendFunc func(uint32, []byte) bool, onNotice func(string)) *ClipboardManager {
	_ = os.MkdirAll(folder, 0700)
	_, err := exec.LookPath("xclip")
	return &ClipboardManager{
		folder:         folder,
		sendFunc:       sendFunc,
		onNotice:       onNotice,
		nextID:         1,
		xclipAvailable: err == nil,
	}
}

func (c *ClipboardManager) Start(parent context.Context) {
	if !c.xclipAvailable {
		return
	}
	c.pruneExpired()
	ctx, cancel := context.WithCancel(parent)
	c.mu.Lock()
	c.cancel = cancel
	c.mu.Unlock()

	// Seed baseline digest so pre-existing clipboard contents are not sent on connect.
	if kind, data, _ := c.readX11Clipboard(); kind != "" {
		c.mu.Lock()
		c.lastDigest = sha256.Sum256(append([]byte(kind+":"), data...))
		c.hasLastDigest = true
		c.mu.Unlock()
	}

	go func() {
		ticker := time.NewTicker(450 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				c.pollAndSend(ctx)
			}
		}
	}()
}

func (c *ClipboardManager) Stop() {
	c.mu.Lock()
	cancel := c.cancel
	c.cancel = nil
	c.discardIncomingLocked()
	if c.xclipHoldCmd != nil && c.xclipHoldCmd.Process != nil {
		_ = c.xclipHoldCmd.Process.Kill()
		c.xclipHoldCmd = nil
	}
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (c *ClipboardManager) pruneExpired() {
	entries, err := os.ReadDir(c.folder)
	if err != nil {
		return
	}
	now := time.Now()
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		if now.Sub(info.ModTime()) > 24*time.Hour {
			_ = os.RemoveAll(filepath.Join(c.folder, entry.Name()))
		}
	}
}

func (c *ClipboardManager) Receive(id uint32, data []byte) {
	if len(data) == 0 {
		return
	}
	phase := data[0]
	body := data[1:]

	c.mu.Lock()
	defer c.mu.Unlock()

	switch phase {
	case parcelPhaseBegin:
		c.discardIncomingLocked()
		var header ParcelHeader
		if err := json.Unmarshal(body, &header); err != nil {
			return
		}
		names, files, total, ok := validateParcelParts(header.Parts)
		if !ok {
			return
		}
		p := &incomingParcel{
			id:           id,
			parts:        header.Parts,
			names:        names,
			isScreenshot: header.IsScreenshot(),
			files:        files,
			total:        total,
			lastPercent:  -1,
			buffers:      make([][]byte, len(header.Parts)),
		}
		if files > 0 {
			dir := filepath.Join(c.folder, fmt.Sprintf("%d-%x", time.Now().UnixNano(), randomBytes(4)))
			if err := os.MkdirAll(dir, 0700); err != nil {
				c.notify(tr("파일 복사를 준비하지 못했어요.", "Couldn't prepare file paste."))
				return
			}
			p.dir = dir
			c.notify(fmt.Sprintf(tr("보내는 맥의 파일 %d개를 받는 중 · 0%%", "Receiving %d file(s) from the host Mac · 0%%"), files))
		}
		c.incoming = p
		if !c.advanceIncomingLocked(p) {
			c.discardIncomingLocked()
		}

	case parcelPhaseChunk:
		p := c.incoming
		if p == nil || p.id != id {
			return
		}
		rest := body
		for len(rest) > 0 {
			if p.index >= len(p.parts) {
				c.discardIncomingLocked()
				return
			}
			need := p.parts[p.index].Size - p.filled
			take := len(rest)
			if take > need {
				take = need
			}
			piece := rest[:take]
			if p.names[p.index] != "" {
				if p.file == nil {
					c.discardIncomingLocked()
					return
				}
				if _, err := p.file.Write(piece); err != nil {
					c.discardIncomingLocked()
					return
				}
			} else {
				p.buffers[p.index] = append(p.buffers[p.index], piece...)
			}
			p.filled += take
			p.received += take
			rest = rest[take:]
			if !c.advanceIncomingLocked(p) {
				c.discardIncomingLocked()
				return
			}
		}
		if p.files > 0 && p.total > 0 {
			pct := p.received * 100 / p.total
			if pct != p.lastPercent {
				p.lastPercent = pct
				c.notify(fmt.Sprintf(tr("보내는 맥의 파일 %d개를 받는 중 · %d%%", "Receiving %d file(s) from the host Mac · %d%%"), p.files, pct))
			}
		}

	case parcelPhaseEnd:
		p := c.incoming
		if p == nil || p.id != id {
			return
		}
		if p.index != len(p.parts) {
			c.discardIncomingLocked()
			return
		}
		c.incoming = nil
		c.applyIncomingLocked(p)

	case parcelPhaseCancel:
		if c.incoming != nil && c.incoming.id == id {
			hadFiles := c.incoming.files > 0
			c.discardIncomingLocked()
			if hadFiles {
				c.notify(tr("파일 복사가 끝나지 않았어요. 다시 복사해 주세요.", "File copying did not finish. Please copy again."))
			}
		}

	case parcelPhaseSkipped:
		c.notify(tr("폴더, 65개 이상, 합쳐서 200MB가 넘는 파일은 복사해서 보낼 수 없어요.", "Folders, more than 64 files, or over 200 MB in total can't be copied."))
	}
}

func validateParcelParts(parts []ParcelPart) (names []string, files int, total int, ok bool) {
	if len(parts) < 1 || len(parts) > parcelMaxFileCount {
		return nil, 0, 0, false
	}
	names = make([]string, len(parts))
	used := make(map[string]bool)
	kinds := make(map[string]bool)
	fileBytes := 0
	for i, part := range parts {
		if part.Size < 0 {
			return nil, 0, 0, false
		}
		total += part.Size
		switch part.Type {
		case "text", "rtf", "html":
			if part.Size > parcelMaxText || kinds[part.Type] {
				return nil, 0, 0, false
			}
			kinds[part.Type] = true
		case "png":
			if part.Size > parcelMaxImage || kinds[part.Type] {
				return nil, 0, 0, false
			}
			kinds[part.Type] = true
		case "file":
			if part.Size > parcelMaxFiles-fileBytes {
				return nil, 0, 0, false
			}
			fileBytes += part.Size
			files++
			name := filepath.Base(part.Name)
			name = strings.ReplaceAll(name, "/", "_")
			name = strings.ReplaceAll(name, ":", "_")
			if name == "" || name == "." || name == ".." || len(name) > 240 {
				name = "file"
			}
			unique := name
			copyNum := 2
			for used[strings.ToLower(unique)] {
				ext := filepath.Ext(name)
				base := strings.TrimSuffix(name, ext)
				if ext == "" {
					unique = fmt.Sprintf("%s %d", base, copyNum)
				} else {
					unique = fmt.Sprintf("%s %d%s", base, copyNum, ext)
				}
				copyNum++
			}
			used[strings.ToLower(unique)] = true
			names[i] = unique
		default:
			return nil, 0, 0, false
		}
	}
	if files != 0 && files != len(parts) {
		return nil, 0, 0, false
	}
	return names, files, total, true
}

func (c *ClipboardManager) advanceIncomingLocked(p *incomingParcel) bool {
	for p.index < len(p.parts) {
		if p.names[p.index] != "" && p.file == nil {
			dst := filepath.Join(p.dir, p.names[p.index])
			f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return false
			}
			p.file = f
			p.paths = append(p.paths, dst)
		}
		if p.filled < p.parts[p.index].Size {
			return true
		}
		if p.file != nil {
			_ = p.file.Close()
			p.file = nil
		}
		p.index++
		p.filled = 0
	}
	return true
}

func (c *ClipboardManager) discardIncomingLocked() {
	if c.incoming == nil {
		return
	}
	if c.incoming.file != nil {
		_ = c.incoming.file.Close()
	}
	if c.incoming.dir != "" {
		_ = os.RemoveAll(c.incoming.dir)
	}
	c.incoming = nil
}

func (c *ClipboardManager) applyIncomingLocked(p *incomingParcel) {
	if !c.xclipAvailable {
		return
	}
	if len(p.paths) > 0 {
		// Linux Mint Nemo / GTK file managers understand x-special/gnome-copied-files!
		var lines []string
		lines = append(lines, "copy")
		for _, fp := range p.paths {
			u := url.URL{Scheme: "file", Path: fp}
			lines = append(lines, u.String())
		}
		payload := []byte(strings.Join(lines, "\n"))
		c.writeX11ClipboardLocked("x-special/gnome-copied-files", payload)
		c.lastDigest = sha256.Sum256(append([]byte("files:"), []byte(strings.Join(p.paths, "\n"))...))
		c.hasLastDigest = true
		if c.keptDir != "" && c.keptDir != p.dir {
			_ = os.RemoveAll(c.keptDir)
		}
		c.keptDir = p.dir
		c.notify(fmt.Sprintf(tr("파일 %d개를 받았어요. 리눅스에서 붙여넣으세요 (Ctrl+V).", "Received %d file(s). Paste them on Linux (Ctrl+V)."), len(p.paths)))
		return
	}

	// Prefer PNG if present, otherwise UTF-8 text, otherwise HTML.
	for i, part := range p.parts {
		if part.Type == "png" && len(p.buffers[i]) > 0 {
			c.writeX11ClipboardLocked("image/png", p.buffers[i])
			c.lastDigest = sha256.Sum256(append([]byte("png:"), p.buffers[i]...))
			c.hasLastDigest = true
			if p.isScreenshot {
				c.notify(tr("캡처를 두 컴퓨터 클립보드에 복사했어요.", "Screenshot copied to both clipboards."))
			}
			return
		}
	}
	for i, part := range p.parts {
		if part.Type == "text" {
			c.writeX11ClipboardLocked("UTF8_STRING", p.buffers[i])
			c.lastDigest = sha256.Sum256(append([]byte("text:"), p.buffers[i]...))
			c.hasLastDigest = true
			return
		}
	}
	for i, part := range p.parts {
		if part.Type == "html" {
			c.writeX11ClipboardLocked("text/html", p.buffers[i])
			c.lastDigest = sha256.Sum256(append([]byte("html:"), p.buffers[i]...))
			c.hasLastDigest = true
			return
		}
	}
}

func (c *ClipboardManager) writeX11ClipboardLocked(target string, data []byte) {
	if c.xclipHoldCmd != nil && c.xclipHoldCmd.Process != nil {
		_ = c.xclipHoldCmd.Process.Kill()
		c.xclipHoldCmd = nil
	}
	cmd := exec.Command("xclip", "-selection", "clipboard", "-t", target, "-i")
	cmd.Stdin = bytes.NewReader(data)
	_ = cmd.Run()
}

func (c *ClipboardManager) readX11Clipboard() (kind string, data []byte, filePaths []string) {
	targetsOut, err := exec.Command("xclip", "-selection", "clipboard", "-t", "TARGETS", "-o").Output()
	if err != nil {
		return "", nil, nil
	}
	targets := string(targetsOut)

	// 1. Copied files in Nemo / file manager.
	if strings.Contains(targets, "x-special/gnome-copied-files") || strings.Contains(targets, "text/uri-list") {
		target := "text/uri-list"
		if strings.Contains(targets, "x-special/gnome-copied-files") {
			target = "x-special/gnome-copied-files"
		}
		raw, err := exec.Command("xclip", "-selection", "clipboard", "-t", target, "-o").Output()
		if err == nil && len(raw) > 0 {
			var paths []string
			for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, "file://") {
					if u, err := url.Parse(line); err == nil && u.Path != "" {
						paths = append(paths, u.Path)
					}
				}
			}
			if len(paths) > 0 {
				return "files", []byte(strings.Join(paths, "\n")), paths
			}
		}
	}

	// 2. Copied PNG image.
	if strings.Contains(targets, "image/png") {
		raw, err := exec.Command("xclip", "-selection", "clipboard", "-t", "image/png", "-o").Output()
		if err == nil && len(raw) > 0 && len(raw) <= parcelMaxImage {
			return "png", raw, nil
		}
	}

	// 3. Plain UTF-8 text.
	if strings.Contains(targets, "UTF8_STRING") || strings.Contains(targets, "text/plain") {
		target := "UTF8_STRING"
		if !strings.Contains(targets, "UTF8_STRING") {
			target = "text/plain"
		}
		raw, err := exec.Command("xclip", "-selection", "clipboard", "-t", target, "-o").Output()
		if err == nil && len(raw) > 0 && len(raw) <= parcelMaxText {
			return "text", raw, nil
		}
	}
	return "", nil, nil
}

func (c *ClipboardManager) pollAndSend(ctx context.Context) {
	kind, data, paths := c.readX11Clipboard()
	if kind == "" {
		return
	}
	digest := sha256.Sum256(append([]byte(kind+":"), data...))
	c.mu.Lock()
	if c.hasLastDigest && c.lastDigest == digest {
		c.mu.Unlock()
		return
	}
	c.lastDigest = digest
	c.hasLastDigest = true
	id := c.nextID
	c.nextID++
	c.mu.Unlock()

	if kind == "files" {
		c.sendFiles(ctx, id, paths)
		return
	}
	header := ParcelHeader{Parts: []ParcelPart{{Type: kind, Size: len(data)}}}
	c.sendMemoryParcel(id, header, data)
}

func (c *ClipboardManager) sendMemoryParcel(id uint32, header ParcelHeader, data []byte) {
	hdrBytes, err := json.Marshal(header)
	if err != nil || len(hdrBytes) > parcelChunkSize {
		return
	}
	if !c.sendFunc(id, append([]byte{parcelPhaseBegin}, hdrBytes...)) {
		return
	}
	for off := 0; off < len(data); off += parcelChunkSize {
		end := off + parcelChunkSize
		if end > len(data) {
			end = len(data)
		}
		chunk := make([]byte, 1+(end-off))
		chunk[0] = parcelPhaseChunk
		copy(chunk[1:], data[off:end])
		if !c.sendFunc(id, chunk) {
			_ = c.sendFunc(id, []byte{parcelPhaseCancel})
			return
		}
	}
	_ = c.sendFunc(id, []byte{parcelPhaseEnd})
}

func (c *ClipboardManager) sendFiles(ctx context.Context, id uint32, paths []string) {
	if len(paths) > parcelMaxFileCount {
		_ = c.sendFunc(id, []byte{parcelPhaseSkipped})
		c.notify(tr("폴더, 65개 이상, 합쳐서 200MB가 넘는 파일은 복사해서 보낼 수 없어요.", "Folders, more than 64 files, or over 200 MB in total can't be copied."))
		return
	}
	var parts []ParcelPart
	var total int
	for _, fp := range paths {
		info, err := os.Stat(fp)
		if err != nil || info.IsDir() || !info.Mode().IsRegular() {
			_ = c.sendFunc(id, []byte{parcelPhaseSkipped})
			c.notify(tr("폴더, 65개 이상, 합쳐서 200MB가 넘는 파일은 복사해서 보낼 수 없어요.", "Folders, more than 64 files, or over 200 MB in total can't be copied."))
			return
		}
		sz := int(info.Size())
		if sz > parcelMaxFiles-total {
			_ = c.sendFunc(id, []byte{parcelPhaseSkipped})
			c.notify(tr("합쳐서 200MB가 넘는 파일은 복사해서 보낼 수 없어요.", "Files over 200 MB in total can't be copied."))
			return
		}
		total += sz
		parts = append(parts, ParcelPart{Type: "file", Size: sz, Name: filepath.Base(fp)})
	}
	hdrBytes, err := json.Marshal(ParcelHeader{Parts: parts})
	if err != nil || len(hdrBytes) > parcelChunkSize {
		return
	}
	if !c.sendFunc(id, append([]byte{parcelPhaseBegin}, hdrBytes...)) {
		return
	}
	c.notify(fmt.Sprintf(tr("파일 %d개를 보내는 맥으로 보내는 중 · 0%%", "Sending %d file(s) to the host Mac · 0%%"), len(paths)))

	buf := make([]byte, parcelChunkSize)
	sent := 0
	lastPct := 0
	for _, fp := range paths {
		f, err := os.Open(fp)
		if err != nil {
			_ = c.sendFunc(id, []byte{parcelPhaseCancel})
			return
		}
		for {
			if ctx.Err() != nil {
				_ = f.Close()
				_ = c.sendFunc(id, []byte{parcelPhaseCancel})
				return
			}
			n, rerr := f.Read(buf)
			if n > 0 {
				chunk := make([]byte, 1+n)
				chunk[0] = parcelPhaseChunk
				copy(chunk[1:], buf[:n])
				if !c.sendFunc(id, chunk) {
					_ = f.Close()
					_ = c.sendFunc(id, []byte{parcelPhaseCancel})
					return
				}
				sent += n
				if total > 0 {
					pct := sent * 100 / total
					if pct != lastPct {
						lastPct = pct
						c.notify(fmt.Sprintf(tr("파일 %d개를 보내는 맥으로 보내는 중 · %d%%", "Sending %d file(s) to the host Mac · %d%%"), len(paths), pct))
					}
				}
				time.Sleep(5 * time.Millisecond)
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				_ = f.Close()
				_ = c.sendFunc(id, []byte{parcelPhaseCancel})
				return
			}
		}
		_ = f.Close()
	}
	if c.sendFunc(id, []byte{parcelPhaseEnd}) {
		c.notify(fmt.Sprintf(tr("파일 %d개를 보냈어요. 보내는 맥에서 붙여넣으세요.", "Sent %d file(s). Paste them on the host Mac."), len(paths)))
	}
}

func (c *ClipboardManager) notify(text string) {
	if c.onNotice != nil {
		c.onNotice(text)
	}
}
