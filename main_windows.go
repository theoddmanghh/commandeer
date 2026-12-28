// Commandeer: lets Claude black out one monitor and open apps on this PC.
package main

import (
	"context"
	"crypto/rand"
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
	"syscall"
	"time"
	"unsafe"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
)

// uintptrescapes keeps memory passed as uintptr(pointer) alive, and stops it moving, during
// the call. The conversion has to be written in the call itself for that to work.

//go:uintptrescapes
func u(p string, a ...uintptr) uintptr { r, _, _ := user32.NewProc(p).Call(a...); return r }

//go:uintptrescapes
func gdi(p string, a ...uintptr) uintptr { r, _, _ := gdi32.NewProc(p).Call(a...); return r }

//go:uintptrescapes
func k32(p string, a ...uintptr) uintptr { r, _, _ := kernel32.NewProc(p).Call(a...); return r }

func w(s string) unsafe.Pointer {
	p, _ := syscall.UTF16PtrFromString(strings.ReplaceAll(s, "\x00", ""))
	return unsafe.Pointer(p)
}

const (
	idCopy = 100 + iota
	idClaude
	idNew
	idSetup
	idOn
	idBoth
	idAllow
	idMsg
	idMon    // and the next maxMonitors-1
	wmJob    = 0x8001
	setupIDs = 200 // the name boxes in the setup window

	// Fixed on purpose: there is no setting for it, and Claude has no tool that touches it.
	emergencyKey = "Ctrl+Alt+B"
)

type wndClass struct {
	size, style            uint32
	proc                   uintptr
	clsExtra, wndExtra     int32
	inst, icon, cursor, bg uintptr
	menu                   uintptr
	name                   unsafe.Pointer
	iconSm                 uintptr
}

type monInfo struct {
	size      uint32
	mon, work Rect
	flags     uint32
}

// ---------- State. Everything here is touched only on the window thread. ----------

var (
	hMain, hStatus, hLink, hLast uintptr
	hInst, font, bold            uintptr
	overlays                     = map[Rect]uintptr{} // black screens, by monitor
	hAllow, hBoth                uintptr
	hMons                        [maxMonitors]uintptr
	monCount                     = defaultMonitors // set in the setup window only
	monNames                     []string
	allowAll                     bool // user setting: every monitor may go black
	keyWorks                     bool // the emergency key is registered
	jobs                         = make(chan func(), 64)
	link                         string // full pairing link
	base                         string // tunnel address
)

// onUI runs f on the window thread and waits for it.
func onUI(f func()) bool {
	done := make(chan struct{})
	select {
	case jobs <- func() { defer close(done); f() }:
	default:
		return false
	}
	u("PostMessageW", hMain, wmJob, 0, 0)
	select {
	case <-done:
		return true
	case <-time.After(5 * time.Second):
		return false
	}
}

func setText(h uintptr, s string) { u("SetWindowTextW", h, uintptr(w(s))) }
func setStatus(s string)          { onUI(func() { setText(hStatus, s) }) }
func setLast(s string) {
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300]) + "..."
	}
	onUI(func() { setText(hLast, s) })
}

var enumList []Mon
var enumCB = syscall.NewCallback(func(hm, dc, rc, lp uintptr) uintptr {
	mi := monInfo{size: 40}
	if u("GetMonitorInfoW", hm, uintptr(unsafe.Pointer(&mi))) != 0 {
		enumList = append(enumList, Mon{Main: mi.flags&1 != 0, R: mi.mon})
	}
	return 1
})

func monitors() []Mon {
	enumList = nil
	u("EnumDisplayMonitors", 0, 0, enumCB, 0)
	return applySetup(enumList, monCount, monNames)
}

// restore brings every monitor back.
func restore() {
	for r, h := range overlays {
		delete(overlays, r)
		u("DestroyWindow", h)
	}
}

func blackState(ms []Mon) []bool {
	b := make([]bool, len(ms))
	for i := range ms {
		_, b[i] = overlays[ms[i].R]
	}
	return b
}

func describe(ms []Mon) string {
	var off, on []string
	for i, b := range blackState(ms) {
		if b {
			off = append(off, ms[i].Name)
		} else {
			on = append(on, ms[i].Name)
		}
	}
	switch {
	case len(off) == 0:
		return "All monitors are on."
	case len(on) == 0:
		return "Every monitor is black. " + emergencyKey + " brings them back."
	}
	return "Black: " + strings.Join(off, ", ") + ". On: " + strings.Join(on, ", ") + "."
}

func blackOut(which string) (string, error) {
	ms := monitors()
	t, err := findTargets(ms, which)
	if err != nil {
		return "", err
	}
	next, err := planOff(blackState(ms), t, allowAll && keyWorks)
	if err != nil {
		return "", err
	}
	for i, m := range ms { // bring back first, then black out
		if h, on := overlays[m.R]; on && !next[i] {
			delete(overlays, m.R)
			u("DestroyWindow", h)
		}
	}
	for i, m := range ms {
		if _, on := overlays[m.R]; on || !next[i] {
			continue
		}
		r := m.R
		// topmost, no taskbar button, never takes keyboard focus
		h := u("CreateWindowExW", 0x08000088, uintptr(w("CommandeerOverlay")), uintptr(w("Blackout")), 0x80000000,
			uintptr(r.L), uintptr(r.T), uintptr(r.R-r.L), uintptr(r.B-r.T), 0, 0, hInst, 0)
		if h == 0 {
			return "", errors.New("Windows would not create the black screen")
		}
		overlays[r] = h
	}
	raise()
	return describe(ms), nil
}

func bringBack(which string) (string, error) {
	ms := monitors()
	if strings.TrimSpace(which) == "" {
		restore()
		return describe(ms), nil
	}
	t, err := findTargets(ms, which)
	if err != nil {
		return "", err
	}
	for _, i := range t {
		if h, on := overlays[ms[i].R]; on {
			delete(overlays, ms[i].R)
			u("DestroyWindow", h)
		}
	}
	return describe(ms), nil
}

func raise() {
	for r, h := range overlays {
		u("SetWindowPos", h, ^uintptr(0), uintptr(r.L), uintptr(r.T), uintptr(r.R-r.L), uintptr(r.B-r.T), 0x0050) // NOACTIVATE|SHOWWINDOW
	}
}

// ---------- Settings ----------

type settings struct {
	AllowAll bool     `json:"allowAllBlack"`
	Monitors int      `json:"monitors,omitempty"`
	Names    []string `json:"monitorNames,omitempty"`
}

func settingsFile() string {
	d, err := dataDir()
	if err != nil {
		return ""
	}
	return filepath.Join(d, "settings.json")
}

func loadSettings() {
	var s settings
	if b, err := os.ReadFile(settingsFile()); err == nil && json.Unmarshal(b, &s) == nil {
		allowAll = s.AllowAll
		if n, err := checkSetup(s.Monitors, s.Names); err == nil {
			monCount, monNames = s.Monitors, n
		}
	}
}

func saveSettings() error {
	b, _ := json.Marshal(settings{allowAll, monCount, monNames})
	return os.WriteFile(settingsFile(), b, 0o600)
}

// ---------- What Claude can call ----------

type pc struct {
	mu   sync.Mutex
	apps []App
	at   time.Time
}

var errUI = errors.New("the app did not respond in time")

func (*pc) Monitors() (s string) {
	if !onUI(func() {
		ms := monitors()
		b := blackState(ms)
		var l []string
		for i, m := range ms {
			t := fmt.Sprintf("%d. %s: %dx%d", i+1, m.Name, m.R.R-m.R.L, m.R.B-m.R.T)
			if m.Main {
				t += ", main"
			}
			if b[i] {
				t += ", BLACK"
			} else {
				t += ", on"
			}
			l = append(l, t)
		}
		s = strings.Join(l, "\n")
	}) {
		return errUI.Error()
	}
	return
}

func (*pc) Off(which string) (s string, err error) {
	if !onUI(func() { s, err = blackOut(which) }) {
		return "", errUI
	}
	return
}

func (*pc) On(which string) (s string, err error) {
	if !onUI(func() { s, err = bringBack(which) }) {
		return "", errUI
	}
	return
}

func (p *pc) list() []App {
	p.mu.Lock()
	defer p.mu.Unlock()
	if time.Since(p.at) > 2*time.Minute {
		p.apps, p.at = findApps(), time.Now()
	}
	return p.apps
}

func names(a []App, max int) string {
	seen, l := map[string]bool{}, []string{}
	for _, x := range a {
		if !seen[norm(x.Name)] {
			seen[norm(x.Name)] = true
			l = append(l, x.Name)
		}
	}
	more := ""
	if len(l) > max {
		more = fmt.Sprintf("\n...and %d more. Use a filter.", len(l)-max)
		l = l[:max]
	}
	return strings.Join(l, "\n") + more
}

func (p *pc) ListApps(filter string) (string, error) {
	a := p.list()
	if norm(filter) != "" {
		a = matchApps(a, filter)
	}
	if len(a) == 0 {
		return "No matching apps found.", nil
	}
	return names(a, 200), nil
}

func (p *pc) OpenApp(name string) (string, error) {
	m := matchApps(p.list(), name)
	switch {
	case len(m) == 0:
		return "", fmt.Errorf("no installed app matches %q", name)
	case len(m) > 1:
		return "", fmt.Errorf("several apps match, so nothing was opened. Pick one:\n%s", names(m, 20))
	}
	if err := launch(m[0].Target); err != nil {
		return "", fmt.Errorf("%s: %w", m[0].Name, err)
	}
	return "Opening " + m[0].Name + ".", nil
}

// ---------- Secret in the link ----------

var (
	tokMu sync.RWMutex
	tok   string
)

func token() string { tokMu.RLock(); defer tokMu.RUnlock(); return tok }

func newToken() {
	b := make([]byte, 24)
	rand.Read(b)
	tokMu.Lock()
	tok = hex.EncodeToString(b)
	tokMu.Unlock()
}

func showLink() { // window thread
	link = ""
	if base != "" {
		link = base + "/" + token() + "/mcp"
		setText(hStatus, "Ready. Copy this link and add it in Claude as a custom connector.")
	}
	setText(hLink, link)
}

// ---------- Window ----------

func copyText(s string) bool {
	if s == "" || u("OpenClipboard", hMain) == 0 {
		return false
	}
	defer u("CloseClipboard")
	u("EmptyClipboard")
	d, _ := syscall.UTF16FromString(s)
	h := k32("GlobalAlloc", 0x42, uintptr(len(d)*2))
	p := k32("GlobalLock", h)
	if p == 0 {
		return false
	}
	k32("RtlMoveMemory", p, uintptr(unsafe.Pointer(&d[0])), uintptr(len(d)*2))
	k32("GlobalUnlock", h)
	return u("SetClipboardData", 13, h) != 0
}

func pressed(id uintptr) {
	var s string
	var err error
	switch id {
	case idCopy:
		s = "The link isn't ready yet."
		if copyText(link) {
			s = "Link copied."
		}
	case idMsg:
		s = "The link isn't ready yet."
		if link != "" && copyText(strings.ReplaceAll(pairMessage(link), "\n", "\r\n")) {
			s = "Message copied. Paste it into a chat with Claude."
		}
	case idClaude:
		go launch("https://claude.ai/customize/connectors")
		s = "Opened Claude's connector page in your browser."
	case idNew:
		if u("MessageBoxW", hMain, uintptr(w("The old link stops working and you'll need to add the new one in Claude. Carry on?")), uintptr(w("New link")), 0x24) != 6 {
			return
		}
		newToken()
		showLink()
		s = "New link made. The old one no longer works."
	case idMon, idMon + 1, idMon + 2, idMon + 3, idMon + 4, idMon + 5:
		s, err = blackOut(fmt.Sprintf("monitor %d", id-idMon+1))
	case idSetup:
		openSetup()
		return
	case idBoth:
		s, err = blackOut("all")
	case idAllow:
		allowAll = u("SendMessageW", hAllow, 0xF0, 0, 0) == 1
		s = "Every monitor can now go black if you ask. " + emergencyKey + " always brings them back."
		if !allowAll {
			restore()
			s = "One monitor will always stay on."
		}
		if e := saveSettings(); e != nil {
			s += " (Could not save this for next time.)"
		}
	case idOn:
		restore()
		s = "All monitors are on."
	default:
		return
	}
	if err != nil {
		s = err.Error()
	}
	setText(hLast, s)
}

func runJobs() {
	for {
		select {
		case f := <-jobs:
			f()
		default:
			return
		}
	}
}

func wndProc(h, msg, wp, lp uintptr) uintptr {
	switch msg {
	case wmJob:
		runJobs()
		return 0
	case 0x0111: // WM_COMMAND
		if wp>>16 == 0 {
			pressed(wp & 0xffff)
		}
		return 0
	case 0x0312: // WM_HOTKEY
		restore()
		setText(hLast, "All monitors are on.")
		return 0
	case 0x007E: // WM_DISPLAYCHANGE: layout changed, so bring everything back
		restore()
		showMonitorButtons()
	case 0x0113: // WM_TIMER
		runJobs() // in case a wmJob message went missing
		raise()
		return 0
	case 0x0138: // WM_CTLCOLORSTATIC
		gdi("SetBkMode", wp, 1)
		return u("GetSysColorBrush", 5)
	case 0x0002: // WM_DESTROY
		restore()
		u("PostQuitMessage", 0)
		return 0
	}
	return u("DefWindowProcW", h, msg, wp, lp)
}

func overlayProc(h, msg, wp, lp uintptr) uintptr {
	switch msg {
	case 0x0021: // WM_MOUSEACTIVATE: don't take focus
		return 3
	case 0x0020: // WM_SETCURSOR: hide the pointer over the black screen
		u("SetCursor", 0)
		return 1
	case 0x0010: // WM_CLOSE
		restore()
		return 0
	}
	return u("DefWindowProcW", h, msg, wp, lp)
}

func main() {
	runtime.LockOSThread()
	if k32("CreateMutexW", 0, 0, uintptr(w("CommandeerApp"))); u("FindWindowW", uintptr(w("CommandeerMain")), 0) != 0 {
		u("MessageBoxW", 0, uintptr(w("Commandeer is already running.")), uintptr(w("Commandeer")), 0x40)
		return
	}
	newToken()
	hInst = k32("GetModuleHandleW", 0)
	arrow := u("LoadCursorW", 0, 32512)
	loadIcon := func(metric uintptr) uintptr { // our logo, resource 1
		n := u("GetSystemMetrics", metric)
		return u("LoadImageW", hInst, 1, 1, n, n, 0)
	}
	icon, iconSm := loadIcon(11), loadIcon(49)
	reg := func(name string, proc any, bg, cur uintptr) {
		c := wndClass{proc: syscall.NewCallback(proc), inst: hInst, icon: icon, iconSm: iconSm, cursor: cur, bg: bg, name: w(name)}
		c.size = uint32(unsafe.Sizeof(c))
		u("RegisterClassExW", uintptr(unsafe.Pointer(&c)))
	}
	reg("CommandeerMain", wndProc, 6, arrow)
	reg("CommandeerSetup", setupProc, 6, arrow)
	reg("CommandeerOverlay", overlayProc, gdi("GetStockObject", 4), 0)

	dc := u("GetDC", 0)
	dpi = int(gdi("GetDeviceCaps", dc, 88))
	u("ReleaseDC", 0, dc)
	mkFont := func(size, weight int) uintptr {
		return gdi("CreateFontW", uintptr(-size*dpi/96), 0, 0, 0, uintptr(weight), 0, 0, 0, 1, 0, 0, 5, 0, uintptr(w("Segoe UI")))
	}
	font, bold = mkFont(15, 400), mkFont(20, 600)

	const style = 0x00CA0000 | 0x02000000 // caption, system menu, minimise
	rc := Rect{0, 0, int32(px(560)), int32(px(558))}
	u("AdjustWindowRectEx", uintptr(unsafe.Pointer(&rc)), style, 0, 0)
	const def = 0x80000000
	hMain = u("CreateWindowExW", 0, uintptr(w("CommandeerMain")), uintptr(w("Commandeer "+version)), style, def, def,
		uintptr(rc.R-rc.L), uintptr(rc.B-rc.T), 0, 0, hInst, 0)
	mk := func(class, text string, st uintptr, id, x, y, wd, ht int, f uintptr) uintptr {
		return control(hMain, class, text, st, id, x, y, wd, ht, f)
	}
	mk("STATIC", "Pair with Claude", 0, 0, 20, 16, 520, 28, bold)
	hStatus = mk("STATIC", "Starting...", 0, 0, 20, 48, 520, 40, font)
	hLink = mk("EDIT", "", tab|0x00800000|0x0880, 0, 20, 92, 520, 28, font) // read-only, scrolls
	mk("BUTTON", "Copy link", tab, idCopy, 20, 130, 120, 32, font)
	mk("BUTTON", "Open Claude connectors", tab, idClaude, 150, 130, 200, 32, font)
	mk("BUTTON", "New link", tab, idNew, 360, 130, 110, 32, font)
	mk("BUTTON", "Copy message for Claude", tab, idMsg, 20, 170, 200, 32, font)
	mk("STATIC", "Try it here", 0, 0, 20, 224, 520, 28, bold)
	for i := range hMons {
		hMons[i] = mk("BUTTON", "", tab, idMon+i, 20, 260, 120, 32, font)
	}
	mk("BUTTON", "All on", tab, idOn, 20, 300, 120, 32, font)
	hBoth = mk("BUTTON", "Both off", tab, idBoth, 150, 300, 120, 32, font)
	mk("BUTTON", "Set up monitors", tab, idSetup, 280, 300, 160, 32, font)
	hLast = mk("STATIC", "", 0x80, 0, 20, 342, 520, 44, font)
	mk("STATIC", "Settings", 0, 0, 20, 392, 520, 28, bold)
	hAllow = mk("BUTTON", "Let every monitor go black at once if I ask for it", tab|3, idAllow, 20, 422, 520, 26, font)
	keyWorks = u("RegisterHotKey", hMain, 1, 0x4003, 'B') != 0
	loadSettings()
	hint := "Emergency key: " + emergencyKey + " brings every monitor back. It can't be changed."
	if !keyWorks {
		allowAll = false
		u("EnableWindow", hAllow, 0)
		hint = "Another program is using the emergency key, " + emergencyKey + ", so one monitor will always stay on. Close that program and restart this app."
	}
	if allowAll {
		u("SendMessageW", hAllow, 0xF1, 1, 0)
	}
	mk("STATIC", hint+"\nKeep the link private. Claude can only use this while this window is open.", 0, 0, 20, 466, 520, 84, font)
	showMonitorButtons()
	setText(hLast, extraMonitors())
	u("SetTimer", hMain, 1, 1000, 0)
	u("ShowWindow", hMain, 5)
	u("UpdateWindow", hMain)

	ctx, stop := context.WithCancel(context.Background())
	go serve(ctx)

	var msg [6]uint64 // MSG, 48 bytes
	for int32(u("GetMessageW", uintptr(unsafe.Pointer(&msg)), 0, 0, 0)) > 0 {
		if hSetup != 0 && u("IsDialogMessageW", hSetup, uintptr(unsafe.Pointer(&msg))) != 0 {
			continue
		}
		if u("IsDialogMessageW", hMain, uintptr(unsafe.Pointer(&msg))) == 0 {
			u("TranslateMessage", uintptr(unsafe.Pointer(&msg)))
			u("DispatchMessageW", uintptr(unsafe.Pointer(&msg)))
		}
	}
	stop()
}

func serve(ctx context.Context) {
	ln, err := net.Listen("tcp", "127.0.0.1:0") // this PC only; the tunnel is the way in
	if err != nil {
		setStatus("Could not start: " + err.Error())
		return
	}
	port := ln.Addr().(*net.TCPAddr).Port
	srv := newServer(handler(token, &pc{}, setLast))
	go srv.Serve(ln)
	if f := os.Getenv("COMMANDEER_TEST_FILE"); f != "" { // local testing without a tunnel
		os.WriteFile(filepath.Clean(f), []byte(fmt.Sprintf("http://127.0.0.1:%d/%s/mcp", port, token())), 0o600)
		setStatus("Test mode: no tunnel.")
		return
	}
	runTunnel(ctx, port, setStatus, func(b string) { onUI(func() { base = b; showLink() }) })
}
