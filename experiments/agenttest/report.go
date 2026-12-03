package agenttest

import (
	"bytes"
	"embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"selforg-garden/analytics/turnlog"
	"selforg-garden/pkg/society"
)

//go:embed report/report.html report/assets/*.webp
var reportFiles embed.FS

// Columns of one team's row for one day.
const (
	colPoints    = iota // mean score gained that day; every copy counts, so a dead agent scores zero
	colAlive            // agents alive at close
	colFood             // food stored by the team
	colHarvest          // carrots harvested
	colEaten            // carrots eaten
	colExcluded         // exclusions that day
	colDeaths           // agents who died that day
	colBreaches         // quota breaches by the team
	colSanctions        // sanctions applied to the team
	colGiven            // carrots given away (Trade donations, gifts, resident donations)
	colHungry           // alive agents whose body reserve is below full: starvation risk
	colBlighted         // team members living on a plot that blight struck
	dayCols
)

// dayRecorder collects one row per team at the end of every in-game day and
// times every decision the tested and built-in teams make.
type dayRecorder struct {
	prevScore []float64
	prevAlive []bool
	prevExcl  []int
	days      [][][dayCols]float64
	timing    map[int]map[string]*phaseTiming
	detail    *worldDetail
	turnLogs  string
	err       error
}

// phaseTiming summarises decision wall-clock time for one team and phase.
type phaseTiming struct {
	Calls  int     `json:"calls"`
	MeanMs float64 `json:"meanMs"`
	MaxMs  float64 `json:"maxMs"`
	Slow   int     `json:"slow"` // decisions over half the time budget
	total  time.Duration
}

func (r *dayRecorder) timeDecision(team int, phase string, d time.Duration, budget time.Duration) {
	if r.timing == nil {
		r.timing = map[int]map[string]*phaseTiming{}
	}
	if r.timing[team] == nil {
		r.timing[team] = map[string]*phaseTiming{}
	}
	t := r.timing[team][phase]
	if t == nil {
		t = &phaseTiming{}
		r.timing[team][phase] = t
	}
	t.Calls++
	t.total += d
	ms := float64(d) / float64(time.Millisecond)
	t.MaxMs = math.Max(t.MaxMs, ms)
	if budget > 0 && d > budget/2 {
		t.Slow++
	}
}

func newDayRecorder(world *society.World, turnLogs string) *dayRecorder {
	r := &dayRecorder{
		prevScore: make([]float64, len(world.Agents)),
		prevAlive: make([]bool, len(world.Agents)),
		prevExcl:  make([]int, len(world.Agents)),
		turnLogs:  turnLogs,
		detail:    newWorldDetail(world),
	}
	for i, a := range world.Agents {
		r.prevAlive[i] = a.Alive
	}
	return r
}

// observe is called after every engine step; it acts only when a day closes.
func (r *dayRecorder) observe(w *society.World) {
	if w.Phase != "close" {
		return
	}
	if r.turnLogs != "" && r.err == nil {
		r.err = turnlog.Append(r.turnLogs, w)
	}
	rows := make([][dayCols]float64, len(w.Teams))
	size := make([]int, len(w.Teams))
	blighted := map[int]bool{}
	for _, e := range w.Events {
		if e.AbsoluteDay != w.AbsoluteDay {
			continue
		}
		team := -1
		if e.Actor >= 0 && e.Actor < len(w.Agents) {
			team = w.Agents[e.Actor].Team
		}
		switch e.Kind {
		case "blight":
			blighted[e.Plot] = true
		case "ration_breach":
			if team >= 0 {
				rows[team][colBreaches]++
			}
		case "sanction_applied":
			if team >= 0 {
				rows[team][colSanctions]++
			}
		case "donation", "gift", "resident_donation":
			if team >= 0 {
				rows[team][colGiven] += e.Amount
			}
		}
	}
	for _, a := range w.Agents {
		t := a.Team
		size[t]++
		if w.Day == 1 { // Everyone is revived, with no exclusions, by the monthly reset.
			r.prevAlive[a.ID], r.prevExcl[a.ID] = true, 0
		}
		prev := r.prevScore[a.ID]
		if w.Day == 1 {
			prev = 0 // Scores restart with each month.
		}
		rows[t][colPoints] += a.Score - prev
		r.prevScore[a.ID] = a.Score
		if a.Alive {
			rows[t][colAlive]++
			rows[t][colFood] += float64(a.Food)
			rows[t][colHarvest] += float64(a.Harvested)
			rows[t][colEaten] += float64(a.Eaten)
			if a.Body < w.Settings.BodyCapacity {
				rows[t][colHungry]++
			}
			if a.Plot >= 0 && blighted[a.Plot] {
				rows[t][colBlighted]++
			}
		}
		if a.Exclusions > r.prevExcl[a.ID] {
			rows[t][colExcluded] += float64(a.Exclusions - r.prevExcl[a.ID])
		}
		r.prevExcl[a.ID] = a.Exclusions
		if r.prevAlive[a.ID] && !a.Alive {
			rows[t][colDeaths]++
		}
		r.prevAlive[a.ID] = a.Alive
	}
	for t := range rows {
		if size[t] > 0 {
			rows[t][colPoints] = math.Round(rows[t][colPoints]/float64(size[t])*1000) / 1000
		}
	}
	r.days = append(r.days, rows)
	r.detail.observe(w, size)
}

type reportTeam struct {
	Name   string `json:"name"`
	Policy string `json:"policy"`
	Tested bool   `json:"tested"`
	Copies int    `json:"copies"`
}

type reportWorld struct {
	Seed   int64                           `json:"seed"`
	Days   [][][dayCols]float64            `json:"days"`
	Timing map[int]map[string]*phaseTiming `json:"timing,omitempty"`
	Months []int                           `json:"months"` // month number of each day
	Final  []float64                       `json:"final"`  // tester mean score per team
	Alive  []float64                       `json:"alive"`
	Excl   []int                           `json:"exclusions"`
	Skips  []int                           `json:"timeouts"` // decisions skipped for the time limit
	Retry  int                             `json:"retries,omitempty"`
	Detail *worldDetail                    `json:"detail,omitempty"`
}

type reportScenario struct {
	Label   string                     `json:"label"`
	Stress  string                     `json:"stress,omitempty"`
	Params  map[string]string          `json:"params,omitempty"`
	Set     map[string]json.RawMessage `json:"settings,omitempty"`
	Teams   []reportTeam               `json:"teams,omitempty"` // only when they differ from the run's
	Worlds  []reportWorld              `json:"worlds"`
	Results []reportRow                `json:"results,omitempty"`
	Verdict string                     `json:"verdict,omitempty"`
}

// reportRow is one line of the tester's results table. Values that are
// undefined with a single world are null rather than NaN, which JSON lacks.
type reportRow struct {
	Rank        int      `json:"rank"`
	Team        string   `json:"team"`
	Tested      bool     `json:"tested"`
	Mean        float64  `json:"mean"`
	CI95        *float64 `json:"ci95"`
	SD          float64  `json:"sd"`
	Min         float64  `json:"min"`
	Max         float64  `json:"max"`
	MeanRank    float64  `json:"meanRank"`
	FirstPlaces int      `json:"firstPlaces"`
	Worlds      int      `json:"worlds"`
	Alive       float64  `json:"alive"`
	Exclusions  float64  `json:"exclusions"`
	Stored      float64  `json:"stored"`
	AgentWins   int      `json:"agentWins"`
	Diff        *float64 `json:"agentMinusTeam"`
	DiffCI      *float64 `json:"agentMinusTeamCI"`
	Timeouts    int      `json:"timeouts"`
	SeedsNeeded int      `json:"seedsNeeded"` // worlds needed to confirm the paired difference; 0 if over 1000
}

func finite(v float64) *float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}

// addResults attaches the tester's results table and verdict to a scenario.
func (d *reportData) addResults(rows []teamSummary) {
	if len(rows) == 0 || len(d.Scenarios) == 0 {
		return
	}
	s := &d.Scenarios[len(d.Scenarios)-1]
	for _, r := range rows {
		s.Results = append(s.Results, reportRow{Rank: r.Rank, Team: r.Team, Tested: r.Tested, Mean: r.Mean, CI95: finite(r.CI95), SD: r.SD,
			Min: r.Min, Max: r.Max, MeanRank: r.MeanRank, FirstPlaces: r.FirstPlaces, Worlds: r.Worlds, Alive: r.AliveFraction,
			Exclusions: r.Exclusions, Stored: r.Stored, AgentWins: r.AgentWins, Diff: finite(r.PairedDiff), DiffCI: finite(r.PairedCI), Timeouts: r.Timeouts, SeedsNeeded: r.SeedsNeeded})
	}
	s.Verdict = strings.TrimPrefix(verdict(rows), "→ ")
}

type reportData struct {
	Version   int              `json:"version"`
	Agent     string           `json:"agent"`
	BudgetMs  int              `json:"budgetMs"`
	Columns   []string         `json:"columns"`
	Baseline  *reportData      `json:"baseline,omitempty"`
	Seeds     int              `json:"seeds"`
	FirstSeed int64            `json:"firstSeed"`
	Days      int              `json:"days"`
	Months    int              `json:"months"`
	Plots     int              `json:"plots"`
	Teams     []reportTeam     `json:"teams"`
	Scenarios []reportScenario `json:"scenarios"`
	League    bool             `json:"league,omitempty"`
	Commit    string           `json:"commit,omitempty"`
	Params    []Param          `json:"params,omitempty"`
}

func newReportData(cfg Config, teams []society.Team) *reportData {
	d := &reportData{Version: 3, League: cfg.League, Commit: cfg.Commit, Params: cfg.Params, Agent: cfg.AgentName, BudgetMs: cfg.Settings.DecisionMS,
		Columns: []string{"points", "alive", "food", "harvested", "eaten", "excluded", "deaths", "breaches", "sanctions", "given", "hungry", "blighted"},
		Seeds:   cfg.Seeds, FirstSeed: cfg.FirstSeed,
		Days: cfg.Settings.Days, Months: cfg.Settings.Months, Plots: cfg.Settings.Plots}
	d.Teams = reportTeams(cfg, teams)
	return d
}

func reportTeams(cfg Config, teams []society.Team) []reportTeam {
	var out []reportTeam
	for i, t := range teams {
		policy, copies := t.Policy, t.Copies
		if copies == 0 {
			copies = cfg.Settings.Copies
		}
		if i == 0 && !cfg.League || i < len(cfg.LeagueTeams) {
			policy = "challenger"
		}
		out = append(out, reportTeam{Name: t.Name, Policy: policy, Tested: i == 0 && !cfg.League, Copies: copies})
	}
	return out
}

func (d *reportData) addScenario(s scenario, teams []reportTeam) {
	out := reportScenario{Label: s.Label, Stress: s.Stress, Params: s.Params, Set: s.Settings}
	if s.Opponents != nil {
		out.Teams = teams
	}
	d.Scenarios = append(d.Scenarios, out)
}

func (d *reportData) addWorld(seed int64, rec *dayRecorder, results []teamResult, retries int) {
	rec.detail.finish()
	w := reportWorld{Seed: seed, Days: rec.days, Timing: rec.timing, Detail: rec.detail, Retry: retries}
	for _, phases := range rec.timing {
		for _, t := range phases {
			if t.Calls > 0 {
				t.MeanMs = math.Round(float64(t.total)/float64(t.Calls)/float64(time.Millisecond)*1000) / 1000
			}
			t.MaxMs = math.Round(t.MaxMs*1000) / 1000
		}
	}
	month, day := 1, 0
	for range rec.days {
		day++
		if day > d.Days {
			month, day = month+1, 1
		}
		w.Months = append(w.Months, month)
	}
	for _, r := range results {
		w.Final = append(w.Final, math.Round(r.Score*1000)/1000)
		alive := 0.0
		if r.Count > 0 {
			alive = float64(r.Alive) / float64(r.Count)
		}
		w.Alive = append(w.Alive, alive)
		w.Excl = append(w.Excl, r.Exclusions)
		w.Skips = append(w.Skips, r.Timeouts)
	}
	s := &d.Scenarios[len(d.Scenarios)-1]
	s.Worlds = append(s.Worlds, w)
}

func (d *reportData) withoutBaseline() *reportData {
	c := *d
	c.Baseline = nil
	return &c
}

// loadBaseline reads an earlier run's report data for an A/B comparison.
// Only end-of-world results are kept, so the embedded copy stays small.
func loadBaseline(path string) (*reportData, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var d reportData
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(d.Teams) == 0 || len(d.Scenarios) == 0 {
		return nil, fmt.Errorf("%s holds no results", path)
	}
	d.Baseline = nil
	for i := range d.Scenarios {
		for j := range d.Scenarios[i].Worlds {
			d.Scenarios[i].Worlds[j].Days = nil
			d.Scenarios[i].Worlds[j].Months = nil
			d.Scenarios[i].Worlds[j].Timing = nil
			if detail := d.Scenarios[i].Worlds[j].Detail; detail != nil {
				detail.Plots, detail.Events = nil, nil // The comparison needs totals only.
			}
		}
	}
	return &d, nil
}

// reportPath places the HTML report beside the results file.
func reportPath(output string) string {
	return strings.TrimSuffix(output, filepath.Ext(output)) + "-report.html"
}

// writeReport renders a single self-contained HTML file: data and images are
// inlined so the report can be opened, emailed or attached without a server.
func writeReport(w io.Writer, d *reportData) error {
	page, err := reportFiles.ReadFile("report/report.html")
	if err != nil {
		return err
	}
	assets := map[string]string{}
	entries, err := reportFiles.ReadDir("report/assets")
	if err != nil {
		return err
	}
	for _, e := range entries {
		b, err := reportFiles.ReadFile(path.Join("report/assets", e.Name()))
		if err != nil {
			return err
		}
		assets[strings.TrimSuffix(e.Name(), ".webp")] = "data:image/webp;base64," + base64.StdEncoding.EncodeToString(b)
	}
	data, err := json.Marshal(d)
	if err != nil {
		return err
	}
	images, err := json.Marshal(assets)
	if err != nil {
		return err
	}
	// JSON inside <script> must not close the tag early.
	safe := func(b []byte) []byte { return bytes.ReplaceAll(b, []byte("</"), []byte(`<\/`)) }
	// Formatters may put space between the marker and its placeholder value.
	for _, part := range []struct {
		marker *regexp.Regexp
		value  []byte
	}{
		{regexp.MustCompile(`/\*REPORT_DATA\*/\s*null`), safe(data)},
		{regexp.MustCompile(`/\*REPORT_IMAGES\*/\s*null`), safe(images)},
	} {
		loc := part.marker.FindIndex(page)
		if loc == nil {
			return fmt.Errorf("report template is missing %s", part.marker)
		}
		page = append(append(append([]byte{}, page[:loc[0]]...), part.value...), page[loc[1]:]...)
	}
	_, err = w.Write(page)
	return err
}
