package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"unsafe"
)

var (
	junkRe   = regexp.MustCompile(`(?i)\buninstall|\breadme\b|release notes|\blicen[sc]e\b`)
	acfRe    = regexp.MustCompile(`(?m)^\s*"(appid|name)"\s+"([^"]*)"`)
	libRe    = regexp.MustCompile(`"path"\s+"([^"]+)"`)
	digitsRe = regexp.MustCompile(`^\d+$`)
)

// findApps looks at Start menu and desktop shortcuts, Steam games and Store apps.
func findApps() []App {
	var out []App
	add := func(name, target string) {
		if name != "" && !junkRe.MatchString(name) {
			out = append(out, App{name, target})
		}
	}
	for _, d := range []string{
		filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs`),
		filepath.Join(os.Getenv("ProgramData"), `Microsoft\Windows\Start Menu\Programs`),
		filepath.Join(os.Getenv("USERPROFILE"), "Desktop"),
		filepath.Join(os.Getenv("USERPROFILE"), `OneDrive\Desktop`),
		filepath.Join(os.Getenv("PUBLIC"), "Desktop"),
	} {
		if !filepath.IsAbs(d) {
			continue
		}
		filepath.WalkDir(d, func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if e.IsDir() {
				if p != d && strings.HasSuffix(d, "Desktop") {
					return filepath.SkipDir
				}
				return nil
			}
			ext := strings.ToLower(filepath.Ext(p))
			if ext == ".lnk" || ext == ".url" {
				n := strings.TrimSuffix(e.Name(), filepath.Ext(p))
				add(strings.TrimSuffix(n, " - Shortcut"), p)
			}
			return nil
		})
	}
	for _, a := range steamGames() {
		add(a.Name, a.Target)
	}
	for _, a := range storeApps() {
		add(a.Name, a.Target)
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

func steamPath() string {
	var k syscall.Handle
	sub, _ := syscall.UTF16PtrFromString(`Software\Valve\Steam`)
	if syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, sub, 0, syscall.KEY_READ, &k) != nil {
		return ""
	}
	defer syscall.RegCloseKey(k)
	val, _ := syscall.UTF16PtrFromString("SteamPath")
	var buf [512]uint16
	n := uint32(len(buf) * 2)
	if syscall.RegQueryValueEx(k, val, nil, nil, (*byte)(unsafe.Pointer(&buf[0])), &n) != nil {
		return ""
	}
	return filepath.FromSlash(syscall.UTF16ToString(buf[:]))
}

func steamGames() []App {
	root := steamPath()
	if root == "" {
		return nil
	}
	libs := []string{root}
	if b, err := os.ReadFile(filepath.Join(root, `steamapps\libraryfolders.vdf`)); err == nil {
		for _, m := range libRe.FindAllStringSubmatch(string(b), -1) {
			libs = append(libs, strings.ReplaceAll(m[1], `\\`, `\`))
		}
	}
	var out []App
	for _, l := range libs {
		files, _ := filepath.Glob(filepath.Join(l, `steamapps\appmanifest_*.acf`))
		for _, f := range files {
			b, _ := os.ReadFile(f)
			v := map[string]string{}
			for _, m := range acfRe.FindAllStringSubmatch(string(b), -1) {
				if v[m[1]] == "" {
					v[m[1]] = m[2]
				}
			}
			if digitsRe.MatchString(v["appid"]) && v["appid"] != "228980" { // skip Steam's shared files
				out = append(out, App{v["name"], "steam://rungameid/" + v["appid"]})
			}
		}
	}
	return out
}

func storeApps() []App {
	ps := filepath.Join(os.Getenv("SystemRoot"), `System32\WindowsPowerShell\v1.0\powershell.exe`)
	cmd := exec.Command(ps, "-NoProfile", "-NonInteractive", "-Command",
		"[Console]::OutputEncoding=[Text.Encoding]::UTF8; ConvertTo-Json -Compress @(Get-StartApps | Select-Object Name,AppID)")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	b, err := cmd.Output()
	if err != nil {
		return nil
	}
	var raw []struct{ Name, AppID string }
	if json.Unmarshal(b, &raw) != nil {
		return nil
	}
	var out []App
	for _, a := range raw {
		if strings.Contains(a.AppID, "!") { // Store apps only; the rest came from shortcuts
			out = append(out, App{a.Name, `shell:AppsFolder\` + a.AppID})
		}
	}
	return out
}

func launch(target string) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ole := syscall.NewLazyDLL("ole32.dll")
	if hr, _, _ := ole.NewProc("CoInitializeEx").Call(0, 2); int32(hr) >= 0 {
		defer ole.NewProc("CoUninitialize").Call()
	}
	t, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	open, _ := syscall.UTF16PtrFromString("open")
	r, _, _ := syscall.NewLazyDLL("shell32.dll").NewProc("ShellExecuteW").Call(0,
		uintptr(unsafe.Pointer(open)), uintptr(unsafe.Pointer(t)), 0, 0, 1)
	if r <= 32 {
		return fmt.Errorf("Windows could not open it (code %d)", r)
	}
	return nil
}
