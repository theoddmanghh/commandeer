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

func TestLockedDown(t *testing.T) {
	s := httptest.NewServer(newServer(handler(func() string { return "secret" }, fake{}, func(string) {})).Handler)
	defer s.Close()
	for _, p := range []string{"/", "/mcp", "//mcp", "/secret", "/Secret/mcp", "/secret/mcp/x", "/secre/mcp", "/x/../secre/mcp"} {
		r, err := http.Post(s.URL+p, "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode != 404 {
			t.Error(p, r.StatusCode)
		}
	}
	r, err := http.Get(s.URL + "/secret/mcp")
	if err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if r.StatusCode != 405 {
		t.Error("GET", r.StatusCode)
	}
	r, err = http.Post(s.URL+"/secret/mcp", "application/json", strings.NewReader(strings.Repeat("x", 2<<20)))
	if err == nil {
		r.Body.Close()
		if r.StatusCode != 413 {
			t.Error("oversized", r.StatusCode)
		}
	}
	if len(tools()) != 5 {
		t.Error("a tool was added or removed: check it is safe, then update this test")
	}
}

func TestPairMessage(t *testing.T) {
	m := pairMessage("https://a-b.trycloudflare.com/secret/mcp")
	if !strings.Contains(m, "\nhttps://a-b.trycloudflare.com/secret/mcp\n") {
		t.Error("the link must be on its own line")
	}
	for _, x := range tools() {
		if !strings.Contains(m, "- "+x["name"].(string)+" ") {
			t.Error("not explained:", x["name"])
		}
	}
}

func TestSetup(t *testing.T) {
	three := func() []Mon {
		return []Mon{{R: Rect{1920, 0, 3840, 1080}}, {Main: true, R: Rect{0, 0, 1920, 1080}}, {R: Rect{3840, 0, 5760, 1080}}}
	}
	ms := applySetup(three(), defaultMonitors, nil)
	if len(ms) != 2 || ms[0].Name != "left" || ms[1].Name != "right" || ms[1].R.L != 1920 {
		t.Fatal("default must be the two leftmost, left and right", ms)
	}
	names, err := checkSetup(3, []string{"Gaming!", "", "left"})
	if err != nil {
		t.Fatal(err)
	}
	ms = applySetup(three(), 3, names)
	for want, idx := range map[string]int{"gaming": 0, "Gaming monitor": 0, "1": 0, "middle": 1, "left": 2, "right": 2, "main": 0} {
		if i, err := findMon(ms, want); err != nil || i != idx {
			t.Errorf("%s -> %d %v", want, i, err)
		}
	}
	if len(applySetup(three()[:1], 4, names)) != 1 {
		t.Error("fewer connected than set up must still work")
	}
	for _, bad := range [][]string{{"tv", "TV"}, {"both"}, {"2"}, {"monitor 2"}, {strings.Repeat("a", 25)}} {
		if _, err := checkSetup(2, bad); err == nil {
			t.Error("must be refused:", bad)
		}
	}
	for _, n := range []int{-1, 0, 1, 7} {
		if _, err := checkSetup(n, nil); err == nil {
			t.Error("count must be refused:", n)
		}
	}
}
