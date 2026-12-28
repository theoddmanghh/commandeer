package main

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode"
)

// ---------- Monitor rules (no Windows calls here, so they can be tested) ----------

type Rect struct{ L, T, R, B int32 }

type Mon struct {
	Name string // what the user calls it, or its position
	Pos  string // "left", "right", "top", "monitor 2"...
	Main bool
	R    Rect
}

// nameMonitors sorts monitors left to right and gives each a spoken name.
func nameMonitors(ms []Mon) []Mon {
	sort.SliceStable(ms, func(a, b int) bool {
		ax, bx := ms[a].R.L+ms[a].R.R, ms[b].R.L+ms[b].R.R
		if ax != bx {
			return ax < bx
		}
		return ms[a].R.T < ms[b].R.T
	})
	switch len(ms) {
	case 1:
		ms[0].Name = "only"
	case 2:
		if ms[0].R.L+ms[0].R.R == ms[1].R.L+ms[1].R.R {
			ms[0].Name, ms[1].Name = "top", "bottom"
		} else {
			ms[0].Name, ms[1].Name = "left", "right"
		}
	default:
		for i := range ms {
			ms[i].Name = fmt.Sprintf("monitor %d", i+1)
		}
		ms[0].Name, ms[len(ms)-1].Name = "left", "right"
		if len(ms) == 3 {
			ms[1].Name = "middle"
		}
	}
	for i := range ms {
		ms[i].Pos = ms[i].Name
	}
	return ms
}

const (
	defaultMonitors = 2
	maxMonitors     = 6
)

// applySetup keeps the monitors the app is set up for, counted from the left, and gives them
// the user's own names. Any others are left alone.
func applySetup(ms []Mon, count int, custom []string) []Mon {
	ms = nameMonitors(ms)
	if len(ms) > count {
		ms = nameMonitors(ms[:count])
	}
	for i := range ms {
		if i < len(custom) && custom[i] != "" {
			ms[i].Name = custom[i]
		}
	}
	return ms
}

// checkSetup tidies the names from the setup window and refuses ones that would be ambiguous.
func checkSetup(count int, custom []string) ([]string, error) {
	if count < 2 || count > maxMonitors {
		return nil, fmt.Errorf("choose between 2 and %d monitors", maxMonitors)
	}
	out, seen := make([]string, count), map[string]bool{}
	for i := range out {
		if i >= len(custom) {
			break
		}
		n := norm(custom[i])
		if n == "" {
			continue
		}
		if len([]rune(n)) > 24 {
			return nil, fmt.Errorf("%q is too long: use 24 letters or fewer", n)
		}
		switch n {
		case "both", "all", "everything", "main", "primary", "monitor", "screen":
			return nil, fmt.Errorf("%q already means something else, so pick another name", n)
		}
		if strings.Trim(strings.TrimPrefix(n, "monitor "), "0123456789") == "" {
			return nil, errors.New("a name can't be just a number")
		}
		if seen[n] {
			return nil, fmt.Errorf("two monitors are called %q", n)
		}
		seen[n], out[i] = true, n
	}
	return out, nil
}

func findMon(ms []Mon, want string) (int, error) {
	w := strings.ToLower(strings.TrimSpace(want))
	w = strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(w, "monitor"), "screen"))
	for i, m := range ms { // the user's own names win over positions
		if n := norm(want); n != "" && (n == m.Name || w == m.Name) {
			return i, nil
		}
	}
	for i, m := range ms {
		if w == m.Pos || w == fmt.Sprint(i+1) || w == fmt.Sprintf("monitor %d", i+1) ||
			((w == "main" || w == "primary") && m.Main) {
			return i, nil
		}
		// "top"/"bottom" also work for two screens that are offset sideways.
		if len(ms) == 2 {
			o := ms[1-i]
			if (w == "top" && m.R.T < o.R.T) || (w == "bottom" && m.R.T > o.R.T) {
				return i, nil
			}
		}
	}
	names := make([]string, len(ms))
	for i, m := range ms {
		names[i] = m.Name
	}
	return -1, fmt.Errorf("no monitor called %q. Connected: %s", want, strings.Join(names, ", "))
}

// findTargets is findMon plus "both" / "all".
func findTargets(ms []Mon, want string) ([]int, error) {
	switch norm(want) {
	case "both", "all", "both monitors", "all monitors", "everything", "both screens", "all screens":
		out := make([]int, len(ms))
		for i := range ms {
			out[i] = i
		}
		return out, nil
	}
	i, err := findMon(ms, want)
	return []int{i}, err
}

// planOff returns which monitors should be black after blacking out targets.
// Unless allowAll is set (a switch only the user can flip, in the app window), at most
// one is ever black, so at least one is always on.
func planOff(black []bool, targets []int, allowAll bool) ([]bool, error) {
	next := make([]bool, len(black))
	if allowAll {
		copy(next, black)
	} else if len(black) < 2 {
		return nil, errors.New("refused: only one monitor is connected, and one has to stay on")
	} else if len(targets) != 1 {
		return nil, errors.New("refused: one monitor has to stay on. The user can allow blacking out every monitor in the app's settings")
	}
	for _, t := range targets {
		if t < 0 || t >= len(black) {
			return nil, errors.New("no such monitor")
		}
		next[t] = true
	}
	return next, nil
}

// ---------- App matching ----------

type App struct {
	Name   string
	Target string // always something found on this PC, never text from Claude
}

func norm(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		} else if b.Len() > 0 && !strings.HasSuffix(b.String(), " ") {
			b.WriteByte(' ')
		}
	}
	return strings.TrimSpace(b.String())
}

// matchApps returns the best matches: exact name, then prefix, then contains, then all words.
func matchApps(apps []App, want string) []App {
	w := norm(want)
	if w == "" {
		return nil
	}
	squash := func(s string) string { return strings.ReplaceAll(s, " ", "") }
	tiers := []func(n string) bool{
		func(n string) bool { return n == w || squash(n) == squash(w) },
		func(n string) bool { return strings.HasPrefix(n, w+" ") },
		func(n string) bool { return strings.Contains(squash(n), squash(w)) },
		func(n string) bool {
			for _, p := range strings.Fields(w) {
				if !strings.Contains(n, p) {
					return false
				}
			}
			return true
		},
	}
	for _, ok := range tiers {
		var out []App
		seen := map[string]bool{}
		for _, a := range apps {
			n := norm(a.Name)
			if ok(n) && !seen[n] {
				seen[n] = true
				out = append(out, a)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

// ---------- Message for Claude ----------

// pairMessage is what "Copy message for Claude" copies: the link, plus what it is for.
func pairMessage(link string) string {
	return "This is the pairing link for Commandeer, an app running on my Windows PC:\n" + link + `

It is the address of a remote MCP server, not a web page, so don't try to open or browse it. It works once I add it to Claude as a custom connector.

If you don't have the Commandeer tools yet, walk me through it:
1. Open https://claude.ai/customize/connectors
2. Add a custom connector, call it Commandeer, and paste the link above as its address.
3. Turn the connector on in a chat.

Once you have the tools, use them when I ask:
- list_monitors shows my monitors and which are black.
- turn_monitor_off covers a monitor with black ("turn left monitor off").
- turn_monitor_on brings one back, or all of them.
- list_apps lists my installed apps and games.
- open_app opens one by name ("open Steam").

Good to know:
- One monitor always stays on, unless I changed that in the app's settings. You can't change it.
- Ctrl+Alt+B on my keyboard brings every monitor back.
- open_app only starts things. To click or type inside them, use your computer use feature if you have it.
- It only works while Commandeer is open, and the link changes each time the app restarts. If the tools stop working, ask me for the new link.
- The link is private. Don't share it or put it anywhere public.
`
}
