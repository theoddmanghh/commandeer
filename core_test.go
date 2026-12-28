package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNeverAllBlack(t *testing.T) {
	for n := 0; n <= 4; n++ {
		black := make([]bool, n)
		for step := 0; step < 300; step++ {
			targets := []int{(step*7 + step/3) % (n + 1)}
			if step%5 == 0 {
				targets = append(targets, 0)
			}
			next, err := planOff(black, targets, false)
			if err != nil {
				continue
			}
			black = next
			c := 0
			for _, b := range black {
				if b {
					c++
				}
			}
			if c != 1 || n < 2 {
				t.Fatal("rule broken", n, black)
			}
		}
	}
}

func TestAllowAll(t *testing.T) {
	b, err := planOff([]bool{true, false}, []int{1}, true)
	if err != nil || !b[0] || !b[1] {
		t.Fatal(b, err)
	}
}

func TestNames(t *testing.T) {
	ms := nameMonitors([]Mon{{Main: true, R: Rect{0, 0, 1920, 1080}}, {R: Rect{-1920, 0, 0, 1080}}})
	for want, idx := range map[string]int{"left": 0, "Right monitor": 1, "main": 1, "left screen": 0, "1": 0, "monitor 2": 1} {
		if i, err := findMon(ms, want); err != nil || i != idx {
			t.Errorf("%s -> %d %v", want, i, err)
		}
	}
	if _, err := findMon(ms, "both"); err == nil {
		t.Error("both must fail")
	}
}

func TestApps(t *testing.T) {
	apps := []App{{"Steam", "a"}, {"Steam Support Center", "b"}, {"Roblox Player", "c"}, {"Roblox Studio", "d"}, {"Visual Studio Code", "e"}}
	for q, n := range map[string]int{"steam": 1, "roblox": 2, "roblox player": 1, "vs": 0, "studio code": 1, "": 0} {
		if got := matchApps(apps, q); len(got) != n {
			t.Errorf("%q -> %v", q, got)
		}
	}
}

type fake struct{}

func (fake) Monitors() string                 { return "m" }
func (fake) Off(w string) (string, error)     { return "off " + w, nil }
func (fake) On(string) (string, error)        { return "on", nil }
func (fake) ListApps(string) (string, error)  { return "apps", nil }
func (fake) OpenApp(n string) (string, error) { return "open " + n, nil }

func TestHTTP(t *testing.T) {
	s := httptest.NewServer(handler(func() string { return "secret" }, fake{}, func(string) {}))
	defer s.Close()
	post := func(path, body string) (int, string) {
		r, err := http.Post(s.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r.Body)
		return r.StatusCode, string(b)
	}
	if c, _ := post("/wrong/mcp", `{}`); c != 404 {
		t.Error("wrong token", c)
	}
	if c, _ := post("/secret/mcp", `{"jsonrpc":"2.0","method":"notifications/initialized"}`); c != 202 {
		t.Error("notification", c)
	}
	if _, b := post("/secret/mcp", `{"jsonrpc":"2.0","id":0,"method":"tools/call","params":{"name":"turn_monitor_off","arguments":{"monitor":"left"}}}`); !strings.Contains(b, "off left") || !strings.Contains(b, `"id":0`) {
		t.Error(b)
	}
}
