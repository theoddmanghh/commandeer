package main

import (
	"fmt"
	"syscall"
	"unsafe"
)

// The monitor setup window: how many monitors, and what each one is called.
// Only the person at the PC can open it. No tool reads or changes it.

const tab = 0x00010000 // WS_TABSTOP

var (
	dpi                 = 96
	hSetup, hCount      uintptr
	hNameLabels, hNames [maxMonitors]uintptr
)

func px(n int) uintptr { return uintptr(n * dpi / 96) }

func control(parent uintptr, class, text string, st uintptr, id, x, y, wd, ht int, f uintptr) uintptr {
	h := u("CreateWindowExW", 0, uintptr(w(class)), uintptr(w(text)), 0x50000000|st, px(x), px(y), px(wd), px(ht), parent, uintptr(id), hInst, 0)
	u("SendMessageW", h, 0x30, f, 1)
	return h
}

func show(h uintptr, yes bool) {
	n := uintptr(0)
	if yes {
		n = 5
	}
	u("ShowWindow", h, n)
}

// showMonitorButtons gives the main window one "off" button per monitor.
func showMonitorButtons() {
	ms := monitors()
	wd := 120
	if n := len(ms); n > 4 {
		wd = (520 - 10*(n-1)) / n
	}
	for i, h := range hMons {
		if i < len(ms) {
			setText(h, ms[i].Name+" off")
			u("MoveWindow", h, px(20+i*(wd+10)), px(260), px(wd), px(32), 1)
		}
		show(h, i < len(ms))
	}
	if len(ms) > 2 {
		setText(hBoth, "All off")
	} else {
		setText(hBoth, "Both off")
	}
}

// extraMonitors says so when more monitors are connected than the app is set up for.
func extraMonitors() string {
	monitors()
	if n := len(enumList); n > monCount {
		return fmt.Sprintf("%d monitors are connected, but the app is set up for %d. Press Set up monitors to change that.", n, monCount)
	}
	return ""
}

func openSetup() {
	if hSetup != 0 {
		u("SetForegroundWindow", hSetup)
		return
	}
	const style = 0x80C80000 // popup, caption, system menu
	rc := Rect{0, 0, int32(px(440)), int32(px(384))}
	u("AdjustWindowRectEx", uintptr(unsafe.Pointer(&rc)), style, 0, 0)
	var at Rect
	u("GetWindowRect", hMain, uintptr(unsafe.Pointer(&at)))
	hSetup = u("CreateWindowExW", 0, uintptr(w("CommandeerSetup")), uintptr(w("Set up monitors")), style,
		uintptr(at.L)+px(40), uintptr(at.T)+px(60), uintptr(rc.R-rc.L), uintptr(rc.B-rc.T), hMain, 0, hInst, 0)
	if hSetup == 0 {
		return
	}
	control(hSetup, "STATIC", "How many monitors?", 0, 0, 20, 23, 200, 24, font)
	hCount = control(hSetup, "COMBOBOX", "", tab|0x00200003, 199, 230, 20, 80, 200, font) // drop-down list
	for n := 2; n <= maxMonitors; n++ {
		u("SendMessageW", hCount, 0x143, 0, uintptr(w(fmt.Sprint(n))))
	}
	u("SendMessageW", hCount, 0x14E, uintptr(monCount-2), 0)
	control(hSetup, "STATIC", "Counted from the left. Give them your own names if you like.", 0, 0, 20, 58, 400, 24, font)
	for i := range hNames {
		y := 90 + i*38
		hNameLabels[i] = control(hSetup, "STATIC", "", 0, 0, 20, y+4, 200, 24, font)
		hNames[i] = control(hSetup, "EDIT", "", tab|0x00800000|0x80, setupIDs+i, 230, y, 190, 28, font)
		u("SendMessageW", hNames[i], 0xC5, 24, 0) // longest name
		if i < len(monNames) {
			setText(hNames[i], monNames[i])
		}
	}
	control(hSetup, "BUTTON", "Save", tab|1, 1, 190, 332, 110, 32, font)
	control(hSetup, "BUTTON", "Cancel", tab, 2, 310, 332, 110, 32, font)
	showSetupRows()
	u("EnableWindow", hMain, 0)
	show(hSetup, true)
	u("SetFocus", hCount)
}

func setupCount() int { return int(u("SendMessageW", hCount, 0x147, 0, 0)) + 2 }

func showSetupRows() {
	n := setupCount()
	monitors()
	ms := applySetup(enumList, n, nil)
	for i := range hNames {
		label, name := fmt.Sprintf("%d. not connected", i+1), fmt.Sprintf("monitor %d", i+1)
		if i < len(ms) {
			label, name = fmt.Sprintf("%d. %dx%d", i+1, ms[i].R.R-ms[i].R.L, ms[i].R.B-ms[i].R.T), ms[i].Pos
			if ms[i].Main {
				label += ", main"
			}
		}
		setText(hNameLabels[i], label)
		u("SendMessageW", hNames[i], 0x1501, 1, uintptr(w(name))) // grey hint: the name used if left empty
		show(hNameLabels[i], i < n)
		show(hNames[i], i < n)
	}
}

func saveSetup() {
	n := setupCount()
	var typed []string
	for i := 0; i < n; i++ {
		var buf [64]uint16
		u("GetWindowTextW", hNames[i], uintptr(unsafe.Pointer(&buf)), uintptr(len(buf)))
		typed = append(typed, syscall.UTF16ToString(buf[:]))
	}
	names, err := checkSetup(n, typed)
	if err != nil {
		u("MessageBoxW", hSetup, uintptr(w(err.Error())), uintptr(w("Set up monitors")), 0x30)
		return
	}
	restore() // start clean, so no monitor is left black under the old setup
	monCount, monNames = n, names
	s := "Monitor setup saved."
	if err := saveSettings(); err != nil {
		s = "Could not save this for next time."
	}
	if x := extraMonitors(); x != "" {
		s = x
	}
	showMonitorButtons()
	setText(hLast, s)
	closeSetup()
}

func closeSetup() {
	u("EnableWindow", hMain, 1) // before closing, so focus goes back to the main window
	u("DestroyWindow", hSetup)
	hSetup = 0
}

func setupProc(h, msg, wp, lp uintptr) uintptr {
	switch msg {
	case 0x0111: // WM_COMMAND
		switch id, what := wp&0xffff, wp>>16; {
		case id == 1 && what == 0:
			saveSetup()
		case id == 2 && what == 0:
			closeSetup()
		case id == 199 && what == 1: // a different count was picked
			showSetupRows()
		}
		return 0
	case 0x0010: // WM_CLOSE
		closeSetup()
		return 0
	case 0x0138: // WM_CTLCOLORSTATIC
		gdi("SetBkMode", wp, 1)
		return u("GetSysColorBrush", 5)
	}
	return u("DefWindowProcW", h, msg, wp, lp)
}
