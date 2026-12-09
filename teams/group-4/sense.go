//go:build agent

// Sensing: how a Dicty learns how harsh its world is, and how much it invests
// in the organisation in response (its reaction norm). Also the relief plan
// that lets every Trade rep split between concurrent blights without talking.
package main

import (
	"encoding/json"
	"math"
	"slices"
)

const (
	// plasticity is how a cell knows the blight rate. The submission learns
	// it from the blights it has seen ("learn"). Lab controls: "oracle" reads
	// the world's setting, "off" assumes the prior for ever.
	plasticity  = "learn"
	priorRate   = 0.04 // the default world's blight chance
	priorWeight = 50.0 // the prior counts as this many plot-days of evidence
	// The relief fund must cover every concurrent blight except on this
	// share of days.
	tailRisk = 0.01
	// norm "table" follows the fitted reaction norm below; "fixed" uses the
	// stalk and sporulation genes (lab tuning).
	norm = "table"
	// stalkFloor: never give Trade less than v5 did. The fit preferred 0.3
	// when blight is rare, which cost survival in mixed worlds, where the
	// fund is a public good (v6.1; 0 reproduces v6 as fitted).
	stalkFloor = 0.6
	// relief "split" follows the shared relief plan; "max" sends everything to
	// the neediest plot, as v5 did (lab control).
	relief = "split"
)

// cellMemory is what a cell remembers across meteors, in its private memory.
type cellMemory struct {
	Month  int   `json:"m"`           // when it last looked
	Day    int   `json:"d"`           //
	Trials int   `json:"n"`           // plot-days on which blight could strike
	Blight int   `json:"b"`           // blights seen
	Lost   int   `json:"x"`           // of which relief failed and the plot was lost
	Failed []int `json:"f,omitempty"` // plots lost this month (empty: no more draws)
}

func recall(v View) cellMemory {
	var m cellMemory
	_ = json.Unmarshal(v.Memory, &m) // first day: "{}", all zero
	return m
}

// observe counts today's crop events on every plot. It runs at the day's
// close, when each blight has been either rescued or lost. The engine draws
// a crop event once a day for every occupied plot from day 4 onwards.
func observe(v View, a *Action) {
	m := recall(v)
	if m.Month == v.Month && m.Day == v.Day {
		return
	}
	if m.Month != v.Month {
		m.Failed = nil
	}
	m.Month, m.Day = v.Month, v.Day
	if v.Day >= 4 {
		for _, p := range v.Plots {
			switch {
			case p.CropEvent == "failed" && slices.Contains(m.Failed, p.ID):
				// lost earlier this month: empty, so no draw
			case p.CropEvent == "failed":
				m.Failed = append(m.Failed, p.ID)
				m.Trials++
				m.Blight++
				m.Lost++
			case p.CropEvent == "rescued":
				m.Trials++
				m.Blight++
			case len(p.Residents) > 0:
				m.Trials++
			}
		}
	}
	if b, err := json.Marshal(m); err == nil {
		a.Memory = b
	}
}

// blightRate is the cell's belief about the daily blight chance per plot: the
// mean of a Beta posterior whose prior is centred on the default world.
func blightRate(v View) float64 {
	switch plasticity {
	case "oracle":
		return v.Settings.BlightChance
	case "off":
		return priorRate
	}
	m := recall(v)
	return (priorRate*priorWeight + float64(m.Blight)) / (priorWeight + float64(m.Trials))
}

// reactionNorm gives the share of surplus donated to Trade (stalk) and the
// share eaten once the fund is ready (sporulation) at blight rate p. Rows
// were fitted on training seeds 1-10 (experiments/group4, plan task 3.2);
// between rows the genes are interpolated.
func reactionNorm(p float64) (stalkShare, sporeShare float64) {
	if norm == "fixed" {
		return stalk, sporulation
	}
	s, spore := fittedNorm(p)
	return max(s, stalkFloor), spore
}

// fittedNorm interpolates the table fitted on training seeds.
func fittedNorm(p float64) (stalkShare, sporeShare float64) {
	rows := [...][3]float64{
		// blight, stalk, sporulation: rare blight, give little and eat the
		// insured surplus; common blight, give everything and eat nothing extra
		{0.00, 0.3, 1.0},
		{0.02, 0.3, 1.0},
		{0.04, 0.3, 1.0},
		{0.06, 0.6, 1.0},
		{0.08, 0.6, 1.0},
		{0.10, 1.0, 0.0},
		{0.14, 1.0, 0.0},
		{0.20, 1.0, 0.0},
	}
	if p <= rows[0][0] {
		return rows[0][1], rows[0][2]
	}
	for i := 1; i < len(rows); i++ {
		if p <= rows[i][0] {
			lo, hi := rows[i-1], rows[i]
			t := (p - lo[0]) / (hi[0] - lo[0])
			return lo[1] + t*(hi[1]-lo[1]), lo[2] + t*(hi[2]-lo[2])
		}
	}
	last := rows[len(rows)-1]
	return last[1], last[2]
}

// fundTarget is our plot's share of the relief fund. With b other plots
// that have a Trade rep, each blighted with chance p, the number blighted on
// one day is Binomial(b, p). Insure against the k largest of them, where k
// is exceeded on at most tailRisk of days; the reps not blighted share the
// bill. Zero means the world needs no fund.
func fundTarget(v View) float64 {
	p := blightRate(v)
	var sizes []int
	reps := 0
	for _, o := range v.Plots {
		if _, has := o.Roles["trade"]; has {
			reps++
			if o.ID != v.Self.Plot && len(o.Residents) > 0 {
				sizes = append(sizes, len(o.Residents))
			}
		}
	}
	k := concurrent(len(sizes), p)
	if k == 0 {
		return 0
	}
	slices.Sort(sizes)
	slices.Reverse(sizes)
	demand := 0
	for _, s := range sizes[:k] {
		demand += s // a blighted plot needs 1 carrot per resident
	}
	share := float64(demand) / float64(max(1, reps-k))
	return math.Min(share, float64(v.Settings.RepresentativeCapacity-v.Settings.DailyFood))
}

// concurrent is the smallest k with P(Binomial(m, p) > k) <= tailRisk.
func concurrent(m int, p float64) int {
	if m == 0 || p <= 0 {
		return 0
	}
	if p >= 1 {
		return m
	}
	pk := math.Pow(1-p, float64(m)) // P(K = 0)
	cum, k := pk, 0
	for k < m && 1-cum > tailRisk {
		pk *= float64(m-k) / float64(k+1) * p / (1 - p)
		k++
		cum += pk
	}
	return k
}

// reliefTarget is the blighted plot our Trade rep sends relief to, or -1.
// Every Dicty rep computes the same plan from the same public view (blighted
// plots, their needs, every rep's last public balance), so on a day with
// several blights the reps split up instead of all helping the neediest plot.
func reliefTarget(v View) int {
	self := v.Self.Plot
	var targets []int
	for i, o := range v.Plots {
		// split plans include our own plot, which the other reps must cover
		if _, has := o.Roles["trade"]; has && o.AidNeeded > 0 && (relief == "split" || i != self) {
			targets = append(targets, i)
		}
	}
	if len(targets) == 0 {
		return -1
	}
	if relief == "max" {
		// v5: the plot with the biggest unmet need, first one wins a tie
		best := targets[0]
		for _, i := range targets {
			if v.Plots[i].AidNeeded > v.Plots[best].AidNeeded {
				best = i
			}
		}
		return best
	}
	var donors, budgets []int
	for i, o := range v.Plots {
		if id, has := o.Roles["trade"]; has {
			donors = append(donors, i)
			budgets = append(budgets, max(0, lastStore(v, id)-v.Settings.DailyFood))
		}
	}
	plan := planRelief(v, targets, donors, budgets)
	for d, plot := range donors {
		if plot == self {
			return plan[d]
		}
	}
	return -1
}

// planRelief assigns each donor plot's rep to one blighted plot (never its
// own), saving as many residents as possible. Ties go to the plan with the
// most slack on its thinnest rescue, then the most useful carrots, then the
// first found. Small worlds are searched exhaustively; large ones greedily.
func planRelief(v View, targets, donors, budgets []int) []int {
	options := make([][]int, len(donors))
	combos := 1
	for d, from := range donors {
		for _, t := range targets {
			if t != from {
				options[d] = append(options[d], t)
			}
		}
		combos *= max(1, len(options[d]))
		if combos > 50000 {
			return greedyRelief(v, targets, donors, budgets, options)
		}
	}
	plan := make([]int, len(donors))
	best := make([]int, len(donors))
	pick := make([]int, len(donors))
	bestScore := [3]int{-1, 0, 0}
	for {
		for d := range donors {
			plan[d] = -1
			if len(options[d]) > 0 {
				plan[d] = options[d][pick[d]]
			}
		}
		if s := reliefScore(v, targets, budgets, plan); s[0] > bestScore[0] || s[0] == bestScore[0] && (s[1] > bestScore[1] || s[1] == bestScore[1] && s[2] > bestScore[2]) {
			bestScore = s
			copy(best, plan)
		}
		// next combination (odometer)
		d := 0
		for ; d < len(donors); d++ {
			if pick[d]+1 < len(options[d]) {
				pick[d]++
				break
			}
			pick[d] = 0
		}
		if d == len(donors) {
			return best
		}
	}
}

// reliefScore: residents saved, the smallest surplus over need among the
// rescued plots, and the carrots that would count towards some plot's need.
func reliefScore(v View, targets, budgets, plan []int) [3]int {
	sent := make([]int, len(v.Plots))
	for d, t := range plan {
		if t >= 0 {
			sent[t] += budgets[d]
		}
	}
	saved, slack, useful := 0, math.MaxInt, 0
	for _, t := range targets {
		need := v.Plots[t].AidNeeded
		useful += min(sent[t], need)
		if sent[t] >= need {
			saved += need
			slack = min(slack, sent[t]-need)
		}
	}
	if saved == 0 {
		slack = 0
	}
	return [3]int{saved, slack, useful}
}

// greedyRelief: richest rep first, each to the plot furthest from rescue.
func greedyRelief(v View, targets, donors, budgets []int, options [][]int) []int {
	order := make([]int, len(donors))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return budgets[b] - budgets[a] })
	short := map[int]int{}
	for _, t := range targets {
		short[t] = v.Plots[t].AidNeeded
	}
	plan := make([]int, len(donors))
	for _, d := range order {
		plan[d] = -1
		for _, t := range options[d] {
			if plan[d] < 0 || short[t] > short[plan[d]] {
				plan[d] = t
			}
		}
		if plan[d] >= 0 {
			short[plan[d]] -= budgets[d]
		}
	}
	return plan
}
