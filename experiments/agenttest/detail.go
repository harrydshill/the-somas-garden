package agenttest

import (
	"math"
	"sort"
	"strings"

	"selforg-garden/pkg/society"
)

// Where a team's score came from. The three parts add up to its mean score.
const (
	partMeals    = iota // eating beyond the daily meal, before the last day of the month
	partMonthEnd        // eating beyond the daily meal on the last day of the month
	partThinking        // thinking
	partCount
)

// What a team did, counted per world.
var behaviourNames = []string{"harvested", "eaten", "mindThought", "breaches", "sanctioned", "ordersIssued", "pledges", "proposals",
	"votesYes", "votesNo", "donations", "carrotsDonated", "gifts", "carrotsGifted", "shares", "carrotsShared", "starved", "lostToBlight", "rejected", "agentDays"}

// dayEvent is one notable kind of event on one plot on one day.
type dayEvent struct {
	Kind   string  `json:"k"`
	Team   int     `json:"t"` // -1 when no agent acted
	Plot   int     `json:"p"`
	Count  int     `json:"n"`
	Amount float64 `json:"a,omitempty"`
}

// plotDay is one plot at the end of one day.
// [stock, residents, tested agent's residents, government, blighted]
type plotDay [5]int

// worldDetail is the evidence behind a world's scores.
type worldDetail struct {
	Parts     [][partCount]float64 `json:"parts"`     // per team, mean per month
	Behaviour []map[string]float64 `json:"behaviour"` // per team, whole world
	Capacity  []int                `json:"capacity"`  // per plot
	PlotNames []string             `json:"plotNames"`
	Plots     [][]plotDay          `json:"plots"`  // per day, per plot
	Events    [][]dayEvent         `json:"events"` // per day
	thought   []float64            // per agent, previous day
	score     []float64
}

func newWorldDetail(w *society.World) *worldDetail {
	d := &worldDetail{Parts: make([][partCount]float64, len(w.Teams)), Behaviour: make([]map[string]float64, len(w.Teams)),
		thought: make([]float64, len(w.Agents)), score: make([]float64, len(w.Agents))}
	for t := range d.Behaviour {
		d.Behaviour[t] = map[string]float64{}
	}
	for _, p := range w.Plots {
		d.Capacity = append(d.Capacity, p.Capacity)
		d.PlotNames = append(d.PlotNames, p.Name)
	}
	return d
}

// countable maps engine events to the actor's behaviour: an action count and,
// where carrots or mind move, an amount.
var countable = map[string][2]string{
	"ration_breach":     {"breaches", ""},
	"sanction_applied":  {"sanctioned", ""},
	"justice_order":     {"ordersIssued", ""},
	"pledge":            {"pledges", ""},
	"proposal":          {"proposals", ""},
	"donation":          {"donations", "carrotsDonated"},
	"gift":              {"gifts", "carrotsGifted"},
	"resident_donation": {"shares", "carrotsShared"},
	"rejected":          {"rejected", ""},
}

// notable events appear in the report's day inspector.
var notable = map[string]bool{"blight": true, "bumper": true, "plot_failed": true, "blight_rescued": true, "ration_breach": true, "sanction_applied": true,
	"donation": true, "gift": true, "resident_donation": true, "relief_planted": true, "relief_used": true, "dissolution": true}

// observe records one closed day. size is the number of agents per team.
func (d *worldDetail) observe(w *society.World, size []int) {
	type key struct {
		kind       string
		team, plot int
	}
	tally := map[key]*dayEvent{}
	add := func(kind string, team, plot int, amount float64) {
		k := key{kind, team, plot}
		if tally[k] == nil {
			tally[k] = &dayEvent{Kind: kind, Team: team, Plot: plot}
		}
		tally[k].Count++
		tally[k].Amount += amount
	}
	blighted := map[int]bool{}
	for _, e := range w.Events {
		if e.AbsoluteDay != w.AbsoluteDay {
			continue
		}
		team := -1
		if e.Actor >= 0 && e.Actor < len(w.Agents) {
			team = w.Agents[e.Actor].Team
		}
		if e.Kind == "blight" {
			blighted[e.Plot] = true
		}
		if e.Kind == "excluded" && team >= 0 {
			cause := "lostToBlight"
			if strings.HasPrefix(e.Message, "Body reserve") {
				cause = "starved"
			}
			d.Behaviour[team][cause]++
			add(cause, team, e.Plot, 0)
			continue
		}
		if c, ok := countable[e.Kind]; ok && team >= 0 {
			d.Behaviour[team][c[0]]++
			if c[1] != "" {
				d.Behaviour[team][c[1]] += e.Amount
			}
		}
		if notable[e.Kind] {
			add(e.Kind, team, e.Plot, e.Amount)
		}
	}
	for _, p := range w.Proposals {
		if p.Closes != w.AbsoluteDay {
			continue
		}
		for id, choice := range p.Votes {
			if id < 0 || id >= len(w.Agents) {
				continue
			}
			switch choice {
			case "yes":
				d.Behaviour[w.Agents[id].Team]["votesYes"]++
			case "no":
				d.Behaviour[w.Agents[id].Team]["votesNo"]++
			}
		}
	}
	for _, a := range w.Agents {
		if w.Day == 1 {
			d.thought[a.ID], d.score[a.ID] = 0, 0 // Both restart with each month.
		}
		gain, thought := a.Score-d.score[a.ID], a.Thought-d.thought[a.ID]
		d.score[a.ID], d.thought[a.ID] = a.Score, a.Thought
		thinking := thought * w.Settings.ThinkingReward
		scale := 1 / float64(size[a.Team]*w.Settings.Months)
		part := partMeals
		if w.Day == w.Settings.Days {
			part = partMonthEnd
		}
		d.Parts[a.Team][part] += (gain - thinking) * scale
		d.Parts[a.Team][partThinking] += thinking * scale
		d.Behaviour[a.Team]["mindThought"] += thought
		if a.Alive {
			d.Behaviour[a.Team]["agentDays"]++
		}
	}
	// Harvest and eating come from receipts, so an agent that died today counts.
	for _, e := range w.Events {
		if e.AbsoluteDay != w.AbsoluteDay || e.Actor < 0 || e.Actor >= len(w.Agents) {
			continue
		}
		switch e.Kind {
		case "harvest":
			d.Behaviour[w.Agents[e.Actor].Team]["harvested"] += e.Amount
		case "eat":
			d.Behaviour[w.Agents[e.Actor].Team]["eaten"] += e.Amount
		}
	}
	plots := make([]plotDay, len(w.Plots))
	for i, p := range w.Plots {
		tested := 0
		for _, id := range p.Residents {
			if w.Agents[id].Team == 0 {
				tested++
			}
		}
		plots[i] = plotDay{p.Stock, len(p.Residents), tested, bit(p.Government), bit(blighted[p.ID])}
	}
	d.Plots = append(d.Plots, plots)
	events := make([]dayEvent, 0, len(tally))
	for _, e := range tally {
		e.Amount = math.Round(e.Amount*100) / 100
		events = append(events, *e)
	}
	sort.Slice(events, func(i, j int) bool {
		a, b := events[i], events[j]
		if a.Plot != b.Plot {
			return a.Plot < b.Plot
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Team < b.Team
	})
	d.Events = append(d.Events, events)
}

// finish rounds the totals for storage.
func (d *worldDetail) finish() {
	for t := range d.Parts {
		for i := range d.Parts[t] {
			d.Parts[t][i] = math.Round(d.Parts[t][i]*1e4) / 1e4
		}
		for k, v := range d.Behaviour[t] {
			d.Behaviour[t][k] = math.Round(v*100) / 100
		}
	}
}

func bit(b bool) int {
	if b {
		return 1
	}
	return 0
}
