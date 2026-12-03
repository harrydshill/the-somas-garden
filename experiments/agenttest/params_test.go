package agenttest

import (
	"bytes"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"selforg-garden/pkg/society"
)

const tunable = `package main

const (
	shareMode = "need" // lab:param options=need,top3 help=who receives surplus
	rescueTrust = 0.05 // lab:param min=0 max=0.5
)

var copies int = 3 // lab:param
const plain = 7 // not a parameter

func Decide(v View) Action { return Action{} }
`

func TestParamsAreReadAndWritten(t *testing.T) {
	files := []sourceFile{{"agent.go", tunable}}
	params, err := parseParams(files)
	if err != nil || len(params) != 3 {
		t.Fatalf("params %+v, %v", params, err)
	}
	if p := params[2]; p.Name != "shareMode" || p.Kind != "string" || p.Help != "who receives surplus" || len(p.Options) != 2 {
		t.Fatalf("shareMode = %+v", p)
	}
	out, err := applyParams(files, params, map[string]string{"shareMode": "top3", "rescueTrust": "0.2", "copies": "5"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`shareMode = "top3" // lab:param`, "rescueTrust = 0.2 // lab:param", "var copies int = 5 // lab:param", "const plain = 7 // not"} {
		if !strings.Contains(out[0].Text, want) {
			t.Errorf("missing %q in\n%s", want, out[0].Text)
		}
	}
	for _, bad := range []map[string]string{{"shareMode": "other"}, {"rescueTrust": "0.9"}, {"copies": "1.5"}, {"plain": "8"}, {"copies": "1; os.Exit(1)"}} {
		if _, err := applyParams(files, params, bad); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
}

func TestParamSweepCompilesEachVersionOnce(t *testing.T) {
	var compiled []string
	s, err := ReadStrategy(strings.NewReader(`{"name":"X","source":`+quote(tunable)+`}`), func(r io.Reader) (Attach, error) {
		b, err := io.ReadAll(r)
		compiled = append(compiled, string(b))
		return func(*society.World) (func(), error) { return func() {}, nil }, err
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "r.csv")
	args := []string{"-seeds", "2", "-days", "2", "-months", "1", "-plots", "1", "-agent-copies", "1", "-opponent-copies", "1", "-opponents", "minimalist",
		"-param-sweep", "shareMode=all", "-param-sweep", "rescueTrust=0:0.1:0.05", "-output", path}
	if err := RunStrategy(s, args); err != nil {
		t.Fatal(err)
	}
	if len(compiled) != 6 {
		t.Fatalf("compiled %d versions, want 6", len(compiled))
	}
	data, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(data, []byte("rescueTrust=0.05;shareMode=top3")) {
		t.Fatalf("scenario label missing: %v\n%s", err, data)
	}
	for _, bad := range []string{"shareMode=nope", "typo=1", "rescueTrust=0,0"} {
		if err := RunStrategy(s, append(append([]string{}, args[:len(args)-6]...), "-param-sweep", bad, "-output", path)); err == nil {
			t.Errorf("sweep %s was accepted", bad)
		}
	}
}

func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`).Replace(s) + `"`
}

func TestStressTestsChangeOnlyTheirSettings(t *testing.T) {
	base := society.DefaultSettings()
	set := newScenarioSet(base, stressTests, nil, nil, nil, nil)
	n, err := set.size()
	if err != nil || n != len(stressTests) {
		t.Fatalf("size %d, %v", n, err)
	}
	for i := 0; i < n; i++ {
		s, err := set.at(i)
		if err != nil {
			t.Fatal(err)
		}
		settings, err := withOverrides(base, s.Settings)
		if err != nil {
			t.Fatal(err)
		}
		cfg := defaults()
		if s.Opponents != nil {
			cfg.Opponents = s.Opponents
		}
		teams, err := makeTeams(cfg)
		if err != nil {
			t.Fatalf("%s: %v", s.Label, err)
		}
		settings.Copies = 2
		if _, err := society.New(settings, teams, 1); err != nil {
			t.Errorf("%s: %v", s.Label, err)
		}
	}
}

func TestSeedsNeeded(t *testing.T) {
	if n := seedsNeeded(2, 0); n != 2 {
		t.Errorf("no spread: %d", n)
	}
	if n := seedsNeeded(1, 2); n < 17 || n > 19 { // 1 > t*2/sqrt(n) first holds near 18
		t.Errorf("mean 1, sd 2: %d", n)
	}
	if n := seedsNeeded(0, 1); n != 0 {
		t.Errorf("no difference: %d", n)
	}
}

// Every point must come from a named source and every death have a cause.
func TestDetailAccountsForScoresAndDeaths(t *testing.T) {
	settings := society.DefaultSettings()
	settings.Days, settings.Months, settings.Copies, settings.BlightChance, settings.StartingStock = 12, 3, 6, 0.3, 0.4
	teams := []society.Team{{Name: "A", Policy: "warden", Copies: 6}, {Name: "B", Policy: "locust", Copies: 6}, {Name: "C", Policy: "sunchaser", Copies: 6}}
	deaths, starved := 0.0, 0.0
	for seed := int64(1); seed <= 4; seed++ {
		world, err := society.New(settings, teams, seed)
		if err != nil {
			t.Fatal(err)
		}
		rec := newDayRecorder(world, "")
		for !world.Done {
			if err := world.Step(); err != nil {
				t.Fatal(err)
			}
			rec.observe(world)
		}
		results := worldResults(world)
		for i := range teams {
			sum := 0.0
			for _, p := range rec.detail.Parts[i] {
				sum += p
			}
			if math.Abs(sum-results[i].Score) > 1e-6 {
				t.Errorf("seed %d team %d: parts add to %v, score is %v", seed, i, sum, results[i].Score)
			}
			dead, excluded := 0.0, 0.0
			for _, day := range rec.days {
				dead += day[i][colDeaths]
				excluded += day[i][colExcluded]
			}
			b := rec.detail.Behaviour[i]
			if dead != b["starved"]+b["lostToBlight"] || excluded != float64(results[i].Exclusions) {
				t.Errorf("seed %d team %d: %v deaths, causes %v+%v; %v exclusions, engine says %d", seed, i, dead, b["starved"], b["lostToBlight"], excluded, results[i].Exclusions)
			}
			deaths += dead
			starved += b["starved"]
		}
		if len(rec.detail.Plots) != len(rec.days) || len(rec.detail.Events) != len(rec.days) {
			t.Error("plots and events must cover every day")
		}
	}
	if deaths == 0 || starved == 0 {
		t.Fatalf("the scenario must exercise deaths (%v) and starvation (%v)", deaths, starved)
	}
}

func TestRetryKeepsTheCleanestAttempt(t *testing.T) {
	attempt := 0
	attach := func(w *society.World) (func(), error) {
		attempt++
		bad := attempt == 1
		for _, a := range w.Agents {
			if a.Team == 0 {
				w.Deciders[a.ID] = func(v society.Observation) society.Decision {
					if bad && v.Phase == "harvest" {
						return society.Decision{Error: "strategy exceeded the decision time limit; this phase was skipped"}
					}
					return society.Decision{}
				}
			}
		}
		return func() {}, nil
	}
	dir := t.TempDir()
	path, logs := filepath.Join(dir, "r.csv"), filepath.Join(dir, "logs")
	args := []string{"-seeds", "1", "-days", "2", "-months", "1", "-plots", "1", "-agent-copies", "1", "-opponent-copies", "1", "-opponents", "minimalist", "-allow-timeouts", "-turn-logs", logs, "-output", path}
	if err := Run(attach, args); err != nil {
		t.Fatal(err)
	}
	if attempt != 2 {
		t.Fatalf("played %d times, want 2", attempt)
	}
	entries, err := os.ReadDir(logs)
	if err != nil || len(entries) != 1 || entries[0].Name() != "setting01-seed42" {
		t.Fatalf("log folder: %v, %v", entries, err)
	}
	d, err := loadBaseline(filepath.Join(dir, "r-report.json"))
	if err != nil {
		t.Fatal(err)
	}
	if w := d.Scenarios[0].Worlds[0]; w.Retry != 1 || w.Skips[0] != 0 {
		t.Fatalf("retries %d, skips %v", w.Retry, w.Skips)
	}
}

func TestLeagueHasNoTestedAgent(t *testing.T) {
	attach := func(*society.World) (func(), error) { return func() {}, nil }
	dir := t.TempDir()
	args := []string{"-seeds", "2", "-days", "2", "-months", "1", "-plots", "1", "-agent-copies", "1", "-output", filepath.Join(dir, "r.csv")}
	if err := RunLeague([]string{"One", "Two", "Three"}, attach, args); err != nil {
		t.Fatal(err)
	}
	d, err := loadBaseline(filepath.Join(dir, "r-report.json"))
	if err != nil || !d.League || len(d.Teams) != 3 || d.Teams[0].Tested {
		t.Fatalf("%+v, %v", d, err)
	}
	if v := d.Scenarios[0].Verdict; !strings.Contains(v, "leads the league") {
		t.Errorf("verdict %q", v)
	}
}
