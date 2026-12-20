package router

import (
	"fmt"
	"testing"
)

var forwardablePaths = map[string]bool{
	"/v1/chat/completions": true,
	"/chat/completions":    true,
	"/v1/completions":      true,
	"/completions":         true,
	"/v1/responses":        true,
	"/responses":           true,
}

func TestDecideTable(t *testing.T) {
	routes := []Route{Local, Mine, MineFirst}
	bools := []bool{true, false}
	methods := []string{"POST", "GET"}
	paths := []string{
		"/v1/chat/completions", "/chat/completions", "/v1/completions", "/completions",
		"/v1/responses", "/responses", "/v1/models", "/v1/embeddings",
	}
	statuses := []int{404, 429, 503, 400, 401, 413, 422, 499, 500, 502, 200}

	n := 0
	for _, route := range routes {
		for _, hasKey := range bools {
			for _, loop := range bools {
				for _, method := range methods {
					for _, path := range paths {
						for _, status := range statuses {
							n++
							name := fmt.Sprintf("%s/key=%v/loop=%v/%s/%s/%d", route, hasKey, loop, method, path, status)
							wantFwd := route != Local && hasKey && method == "POST" &&
								forwardablePaths[path] && (status == 404 || status == 429 || status == 503)
							wantHdr := ""
							if wantFwd {
								switch {
								case route == Mine:
									wantHdr = "self"
								case route == MineFirst && loop:
									wantHdr = "prefer"
								default:
									wantHdr = "self"
								}
							}
							got := Decide(route, hasKey, loop, method, path, status)
							if got.Forward != wantFwd || got.Header != wantHdr {
								t.Errorf("%s: got %+v, want Forward=%v Header=%q", name, got, wantFwd, wantHdr)
							}
						}
					}
				}
			}
		}
	}
	if n != 3*2*2*2*8*11 {
		t.Fatalf("table size %d", n)
	}
}

func TestDecideSpotChecks(t *testing.T) {
	cases := []struct {
		name         string
		route        Route
		hasKey, loop bool
		method, path string
		status       int
		want         Plan
	}{
		{"mine-first loopback prefers", MineFirst, true, true, "POST", "/v1/chat/completions", 404, Plan{true, "prefer"}},
		{"mine-first remote selfs", MineFirst, true, false, "POST", "/v1/chat/completions", 429, Plan{true, "self"}},
		{"mine selfs", Mine, true, true, "POST", "/responses", 503, Plan{true, "self"}},
		{"local never", Local, true, true, "POST", "/v1/chat/completions", 404, Plan{}},
		{"no key never", Mine, false, true, "POST", "/v1/chat/completions", 404, Plan{}},
		{"400 never", Mine, true, true, "POST", "/v1/chat/completions", 400, Plan{}},
		{"GET never", Mine, true, true, "GET", "/v1/chat/completions", 404, Plan{}},
	}
	for _, c := range cases {
		if got := Decide(c.route, c.hasKey, c.loop, c.method, c.path, c.status); got != c.want {
			t.Errorf("%s: got %+v want %+v", c.name, got, c.want)
		}
	}
}

func TestEffective(t *testing.T) {
	cases := []struct {
		route Route
		loop  bool
		want  Route
	}{
		{Local, true, Local}, {Local, false, Local},
		{Mine, true, Mine}, {Mine, false, Mine},
		{MineFirst, true, MineFirst}, {MineFirst, false, Mine},
	}
	for _, c := range cases {
		if got := Effective(c.route, c.loop); got != c.want {
			t.Errorf("Effective(%q,%v)=%q want %q", c.route, c.loop, got, c.want)
		}
	}
}

func TestIsLoopback(t *testing.T) {
	yes := []string{"127.0.0.1:5000", "127.9.8.7:1", "[::1]:80", "[::ffff:127.0.0.1]:80"}
	no := []string{
		"192.168.1.5:80", "10.0.0.1:1", "[::ffff:10.0.0.1]:80", "[2001:db8::1]:80",
		"8.8.8.8:53", "not-an-address", "", "127.0.0.1", "localhost:80",
	}
	for _, a := range yes {
		if !IsLoopback(a) {
			t.Errorf("IsLoopback(%q) = false, want true", a)
		}
	}
	for _, a := range no {
		if IsLoopback(a) {
			t.Errorf("IsLoopback(%q) = true, want false", a)
		}
	}
}
