package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

const (
	cfAPI   = "https://api.github.com/repos/cloudflare/cloudflared/releases/latest"
	cfAsset = "cloudflared-windows-amd64.exe"

	linkTimeout = 45 * time.Second
)

var linkRe = regexp.MustCompile(`https://[a-z0-9]+(?:-[a-z0-9]+)+\.trycloudflare\.com`)

func dataDir() (string, error) {
	base, err := os.UserCacheDir() // %LocalAppData%
	if err != nil {
		return "", err
	}
	d := filepath.Join(base, "Commandeer")
	return d, os.MkdirAll(d, 0o700)
}

var cfChecked bool // only used by the tunnel goroutine

// getCloudflared returns Cloudflare's own tunnel program. Once per start it compares the saved
// copy with the SHA-256 GitHub publishes for the latest release, and downloads it again if they
// differ, so a damaged, changed or outdated copy is replaced. If GitHub can't be reached, a
// saved copy is still used.
func getCloudflared(dir string, status func(string)) (string, error) {
	p := filepath.Join(dir, "cloudflared.exe")
	_, err := os.Stat(p)
	have := err == nil
	if have && cfChecked {
		return p, nil
	}
	hc := &http.Client{Timeout: 10 * time.Minute}
	if have {
		hc.Timeout = 15 * time.Second
	}
	url, want, err := latestCloudflared(hc)
	if err != nil {
		if have {
			return p, nil
		}
		return "", err
	}
	if have && strings.EqualFold(fileSHA256(p), want) {
		cfChecked = true
		return p, nil
	}
	status("Downloading Cloudflare's link tool (about 55 MB)...")
	hc.Timeout = 10 * time.Minute
	if err := download(hc, url, want, p); err != nil {
		return "", err
	}
	cfChecked = true
	return p, nil
}

func latestCloudflared(hc *http.Client) (url, sum string, err error) {
	r, err := hc.Get(cfAPI)
	if err != nil {
		return "", "", err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return "", "", fmt.Errorf("GitHub said: %s", r.Status)
	}
	var rel struct {
		Assets []struct {
			Name   string `json:"name"`
			URL    string `json:"browser_download_url"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(&rel); err != nil {
		return "", "", err
	}
	for _, a := range rel.Assets {
		if a.Name != cfAsset {
			continue
		}
		want, ok := strings.CutPrefix(a.Digest, "sha256:")
		if !ok || len(want) != 64 || !strings.HasPrefix(a.URL, "https://github.com/cloudflare/cloudflared/") {
			return "", "", errors.New("GitHub gave no checksum for cloudflared")
		}
		return a.URL, want, nil
	}
	return "", "", errors.New("cloudflared for Windows was not in the latest release")
}

func fileSHA256(p string) string {
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// download saves url as p only if its SHA-256 is want.
func download(hc *http.Client, url, want, p string) error {
	r, err := hc.Get(url)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return fmt.Errorf("download failed: %s", r.Status)
	}
	tmp := p + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), io.LimitReader(r.Body, 300<<20))
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil && !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), want) {
		err = errors.New("downloaded file did not match its checksum")
	}
	if err == nil {
		err = os.Rename(tmp, p)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// runTunnel keeps a tunnel open until ctx ends. onLink gets the base address, or "" when it drops.
func runTunnel(ctx context.Context, port int, status, onLink func(string)) {
	wait := 5 * time.Second
	for try := 0; ctx.Err() == nil; try++ {
		began := time.Now()
		err := tunnelOnce(ctx, port, try, status, onLink)
		onLink("")
		if ctx.Err() != nil {
			return
		}
		if time.Since(began) > 2*time.Minute {
			wait = 5 * time.Second
		}
		status(fmt.Sprintf("Link is down (%v). Trying again in %d seconds.", err, int(wait.Seconds())))
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(wait*2, 5*time.Minute)
	}
}

func tunnelOnce(ctx context.Context, port, try int, status, onLink func(string)) error {
	dir, err := dataDir()
	if err != nil {
		return err
	}
	exe, err := getCloudflared(dir, status)
	if err != nil {
		return err
	}
	// Our own config file, so one the user already has can't get in the way.
	cfg := filepath.Join(dir, "tunnel.yml")
	if err := os.WriteFile(cfg, []byte("no-autoupdate: true\n"), 0o600); err != nil {
		return err
	}
	status("Making your link...")
	proto := "auto"
	if try%2 == 1 { // some networks block the usual way, so every other try uses plain HTTPS-style traffic
		proto = "http2"
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "tunnel", "--config", cfg, "--no-autoupdate",
		"--protocol", proto, "--url", fmt.Sprintf("http://127.0.0.1:%d", port))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	tieToUs(cmd.Process.Pid)
	link, last := "", ""
	var up, gaveUp atomic.Bool
	// If no link comes, stop this try so runTunnel starts a new one instead of waiting forever.
	watchdog := time.AfterFunc(linkTimeout, func() {
		if !up.Load() {
			gaveUp.Store(true)
			cancel()
		}
	})
	defer watchdog.Stop()
	sc := bufio.NewScanner(out)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if m := linkRe.FindString(line); m != "" && !strings.Contains(m, "//api.") && link == "" {
			link = m
		}
		if strings.Contains(line, " ERR ") {
			last = line
		}
		if link != "" && !up.Load() && strings.Contains(line, "Registered tunnel connection") {
			up.Store(true)
			onLink(link)
		}
	}
	err = cmd.Wait()
	if gaveUp.Load() {
		return errors.New("no link came back in time")
	}
	if last != "" {
		if len(last) > 140 {
			last = last[:140]
		}
		return errors.New(last)
	}
	if err == nil {
		err = errors.New("the tunnel closed")
	}
	return err
}

// tieToUs puts the tunnel in a job that Windows kills when this app ends, even after a crash.
var job uintptr

func tieToUs(pid int) {
	k := syscall.NewLazyDLL("kernel32.dll")
	if job == 0 {
		job, _, _ = k.NewProc("CreateJobObjectW").Call(0, 0)
		var info [144]byte                             // JOBOBJECT_EXTENDED_LIMIT_INFORMATION (x64)
		*(*uint32)(unsafe.Pointer(&info[16])) = 0x2000 // KILL_ON_JOB_CLOSE
		k.NewProc("SetInformationJobObject").Call(job, 9, uintptr(unsafe.Pointer(&info[0])), 144)
	}
	if h, err := syscall.OpenProcess(0x0101, false, uint32(pid)); err == nil { // SET_QUOTA | TERMINATE
		k.NewProc("AssignProcessToJobObject").Call(job, uintptr(h))
		syscall.CloseHandle(h)
	}
}
