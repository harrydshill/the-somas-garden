package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const idle = "package main\n\nconst harvest = 2 // lab:param min=0 max=9\n\nfunc Decide(v View) Action {\n\treturn Action{Harvest: harvest, Eat: 2}\n}\n"

func testLab(t *testing.T) (*lab, http.Handler) {
	t.Helper()
	if err := os.Chdir(filepath.Join("..", "..")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(filepath.Join("cmd", "lab")) })
	l, err := newLab(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return l, l.handler()
}

func post(h http.Handler, path, body, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "http://127.0.0.1:8810"+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestOnlyTheLabsOwnPageMayAct(t *testing.T) {
	_, h := testLab(t)
	for _, origin := range []string{"", "https://example.com", "http://127.0.0.1:9999"} {
		if w := post(h, "/api/runs", "{}", origin); w.Code != http.StatusForbidden {
			t.Errorf("origin %q: %d", origin, w.Code)
		}
	}
	r := httptest.NewRequest("GET", "http://evil.example/api/options", nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Errorf("rebound host: %d", w.Code)
	}
}

func TestUploadsAreVersionedAndChecked(t *testing.T) {
	l, _ := testLab(t)
	first, err := l.upload("My Agent", map[string]string{"agent.go": idle})
	if err != nil || first != "uploaded:my-agent" {
		t.Fatal(first, err)
	}
	if second, err := l.upload("My Agent", map[string]string{"agent.go": idle}); err != nil || second != "uploaded:my-agent-v2" {
		t.Fatal(second, err)
	}
	for _, files := range []map[string]string{{"other.go": idle}, {"agent.go": idle, "../x.go": idle}, {"agent.go": strings.Repeat("x", 70<<10)}} {
		if _, err := l.upload("bad", files); err == nil {
			t.Error("a bad upload was accepted")
		}
	}
	if s, err := l.strategy(first); err != nil || len(s.Params) != 1 || s.Params[0].Name != "harvest" {
		t.Fatalf("%+v, %v", s, err)
	}
}

func TestExperimentAndLeagueRunToAReport(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles strategies")
	}
	l, h := testLab(t)
	a, err := l.upload("one", map[string]string{"agent.go": idle})
	if err != nil {
		t.Fatal(err)
	}
	b, err := l.upload("two", map[string]string{"agent.go": strings.Replace(idle, "= 2 //", "= 3 //", 1)})
	if err != nil {
		t.Fatal(err)
	}
	small := request{Seeds: 2, Months: 1, Days: 2, Copies: 1, FirstSeed: 1, Opponents: []string{"minimalist"}}
	single, league := small, small
	single.Strategy, single.ParamSweep = a, map[string]string{"harvest": "1,2"}
	league.League, league.Opponents = []string{a, b}, nil
	for name, q := range map[string]request{"single": single, "league": league} {
		r, err := l.submit(q)
		if err != nil {
			t.Fatal(name, err)
		}
		deadline := time.Now().Add(3 * time.Minute)
		for {
			l.mu.Lock()
			got := *l.runs[r.ID]
			l.mu.Unlock()
			if got.Status == "done" {
				if name == "single" && len(got.Outcomes) != 2 || name == "league" && len(got.Outcomes) != 1 {
					t.Errorf("%s outcomes %+v", name, got.Outcomes)
				}
				break
			}
			if got.Status == "failed" || time.Now().After(deadline) {
				t.Fatalf("%s %s: %s", name, got.Status, got.Error)
			}
			time.Sleep(100 * time.Millisecond)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://127.0.0.1:8810/runs/"+r.ID, nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), "Garden Ladder") {
			t.Errorf("%s report: %d", name, w.Code)
		}
	}
}

func TestBadRequestsAreRefused(t *testing.T) {
	l, _ := testLab(t)
	id, err := l.upload("one", map[string]string{"agent.go": idle})
	if err != nil {
		t.Fatal(err)
	}
	ok := request{Strategy: id, Seeds: 1, Months: 1, Days: 1, Copies: 1}
	for name, change := range map[string]func(*request){
		"unknown strategy": func(q *request) { q.Strategy = "teams:../../etc" },
		"too many seeds":   func(q *request) { q.Seeds = 100000 },
		"one team":         func(q *request) { q.League = []string{id} },
		"flag in a name":   func(q *request) { q.Settings = map[string]string{"a=b -output": "x"} },
	} {
		q := ok
		change(&q)
		if _, err := l.submit(q); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
