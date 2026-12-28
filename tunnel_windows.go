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
	"syscall"
	"time"
	"unsafe"
)

const (
	cfAPI   = "https://api.github.com/repos/cloudflare/cloudflared/releases/latest"
	cfAsset = "cloudflared-windows-amd64.exe"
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

// getCloudflared downloads Cloudflare's own tunnel program from its GitHub releases
// on first run and checks it against the SHA-256 that GitHub publishes for it.
func getCloudflared(dir string, status func(string)) (string, error) {
	p := filepath.Join(dir, "cloudflared.exe")
	if _, err := os.Stat(p); err == nil {
		return p, nil
	}
	status("First run: downloading Cloudflare's link tool (about 55 MB)...")
	var rel struct {
		Assets []struct {
			Name   string `json:"name"`
			URL    string `json:"browser_download_url"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}
	hc := &http.Client{Timeout: 10 * time.Minute}
	r, err := hc.Get(cfAPI)
	if err != nil {
		return "", err
	}
	err = json.NewDecoder(r.Body).Decode(&rel)
	r.Body.Close()
	if err != nil {
		return "", err
	}
	for _, a := range rel.Assets {
		if a.Name != cfAsset {
			continue
		}
		want, ok := strings.CutPrefix(a.Digest, "sha256:")
		if !ok || !strings.HasPrefix(a.URL, "https://github.com/cloudflare/cloudflared/") {
			return "", errors.New("GitHub gave no checksum for cloudflared")
		}
		r, err := hc.Get(a.URL)
		if err != nil {
			return "", err
		}
		defer r.Body.Close()
		if r.StatusCode != 200 {
			return "", fmt.Errorf("download failed: %s", r.Status)
		}
		tmp := p + ".part"
		f, err := os.Create(tmp)
		if err != nil {
			return "", err
		}
		h := sha256.New()
		_, err = io.Copy(io.MultiWriter(f, h), r.Body)
		if e := f.Close(); err == nil {
			err = e
		}
		if err == nil && !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), want) {
			err = errors.New("downloaded file did not match its checksum")
		}
		if err != nil {
			os.Remove(tmp)
			return "", err
		}
		return p, os.Rename(tmp, p)
	}
	return "", errors.New("cloudflared for Windows was not in the latest release")
}

// runTunnel keeps a tunnel open until ctx ends. onLink gets the base address, or "" when it drops.
func runTunnel(ctx context.Context, port int, status, onLink func(string)) {
	wait := 5 * time.Second
	for ctx.Err() == nil {
		began := time.Now()
		err := tunnelOnce(ctx, port, status, onLink)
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

func tunnelOnce(ctx context.Context, port int, status, onLink func(string)) error {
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
	cmd := exec.CommandContext(ctx, exe, "tunnel", "--config", cfg, "--no-autoupdate",
		"--url", fmt.Sprintf("http://127.0.0.1:%d", port))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	out, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	tieToUs(cmd.Process.Pid)
	link, last, up := "", "", false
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
		if link != "" && !up && strings.Contains(line, "Registered tunnel connection") {
			up = true
			onLink(link)
		}
	}
	err = cmd.Wait()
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
