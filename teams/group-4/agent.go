//go:build agent

// somas:api=9
// Dicty v8, the plastic social amoeba. Like Dictyostelium, each cell feeds
// alone while food lasts and organises when starvation threatens. v6 senses
// how harsh its world is (sense.go) and invests in the organisation to match:
// a bigger relief fund and less eating when blight is common, no fund at all
// when it never comes. v8 adds Soong's Dialists v7: the cell that calls a
// Trade election stands for it, so the colony's store is held by one of us.
// The team's old dials are its genes (old names in brackets). See README.
package main

import (
	"math"
	"slices"
)

const (
	pacemaker = 0.1 // [entrepreneurial] chance a cell starts or relays the signal to organise
	psf       = 0.4 // [restraint] prestarvation factor: how tight a quota to push once the field is low
	// stalk [generosity] and sporulation [insured appetite] now follow the
	// blight rate through the reaction norm in sense.go. These values are
	// used only when norm is "fixed" (lab tuning).
	stalk       = 0.6 // share of surplus given to Trade, whose store rescues blighted plots
	sporulation = 0.5 // share of surplus eaten once the relief fund is ready
	// knockout disables one mechanism, as in a lab strain: "pacemaker",
	// "stalk", "psf", "sporulation", or "solo" (never organises at all).
	// The submitted agent is the wild type, "".
	knockout = ""
	// aggregate is where a cell settles each month. "spread": over every plot
	// in proportion to its capacity, by ID (v6.1). "fill": every Dicty ranks
	// the plots the same way (largest field first) and joins the first one
	// not yet full, so Dictys stream into a few bodies without overcrowding
	// any. "centre": every Dicty joins the largest field (lab control).
	aggregate = "spread"
	// v8, from Soong's Dialists v7. Each is a gene so the lab can switch it
	// off; false / 0 reproduces v6.1.
	// kin: whoever proposes a Trade election nominates itself, so Trade, which
	// holds our donations and sends relief, is one of us. v6.1 nominated the
	// plot's first resident, in mixed worlds usually another team's agent.
	kin = true
	// forage: take our share of overnight regrowth every day, not only when
	// our store is down to a day's food.
	forage = true
	// psfLevel: push our quota once the field is at or below this share of
	// capacity. 0 means the maximum-sustainable-yield stock K/(1+r) (v6.1).
	psfLevel = 0.85
	// looseNo: vote against quotas looser than ours, not only tighter ones.
	looseNo = true
)

// expressed reports whether a mechanism is active in this strain. A solo
// cell keeps only its own eating (sporulation).
func expressed(gene string) bool {
	if knockout == "solo" {
		return gene == "sporulation"
	}
	return knockout != gene
}

// chance is a private draw in [0, 1). The salt keeps separate choices
// independent of each other.
func chance(v View, salt int64) float64 {
	return NewRandom(v.RandomSeed*31 + salt).Float64()
}

func Decide(v View) Action {
	a := Action{}
	if v.Phase == "placement" {
		p := settle(v)
		a.PlotChoice = &p
		return a
	}
	if v.Phase == "close" {
		// Every cell, even one excluded this month, watches every plot's
		// crop at the end of each day and remembers it across meteors.
		observe(v, &a)
		return a
	}
	if v.Self.Plot < 0 || v.Self.Plot >= len(v.Plots) {
		return a
	}
	plot := v.Plots[v.Self.Plot]
	need := v.Settings.DailyFood

	switch v.Phase {
	case "harvest_order":
		// take turns: rotate who goes first each day
		if plot.Rules["harvestOrder"].Mode != "random" && len(plot.Residents) > 0 {
			i := (v.Day - 1) % len(plot.Residents)
			a.HarvestRanking = append(a.HarvestRanking, plot.Residents[i:]...)
			a.HarvestRanking = append(a.HarvestRanking, plot.Residents[:i]...)
		}
	case "harvest":
		a.Harvest = harvest(v)
	case "pledges":
		// help pay for founding a government
		if expressed("pacemaker") && !plot.Government && chance(v, 1) < pacemaker {
			pledge := math.Min(freeMind(v)-v.Settings.ProposalCost, v.Settings.GovernmentCost/4)
			if pledge > 0 {
				a.Pledge = map[string]float64{"local": pledge}
			}
		}
	case "proposals":
		// one motion from a few of us is enough; the rest save their mind
		if !expressed("pacemaker") {
			break
		}
		if p, ok := nextMotion(v); ok && chance(v, 2) < pacemaker {
			if freeMind(v) >= v.Settings.ProposalCost {
				a.Proposals = []Proposal{p}
			}
		}
	case "voting":
		if expressed("pacemaker") {
			a.OrderedVotes = votes(v)
		}
	case "transfers":
		give(v, &a)
	case "eating":
		a.Eat = min(need, v.Self.Food)
		if v.Day == v.Settings.Days {
			// Last day of the month: stores are cleared at the reset, so eat
			// everything left. Blight relief has already been sent.
			a.Eat = v.Self.Food
		} else if expressed("sporulation") && fundReady(v) {
			// Keep one day's food in reserve and eat part of the rest.
			_, spore := reactionNorm(blightRate(v))
			extra := int(math.Round(spore * float64(max(0, v.Self.Food-2*need))))
			a.Eat = min(v.Self.Food, a.Eat+extra)
		}
		a.Think = freeMind(v)
	}
	return a
}

func freeMind(v View) float64 {
	m := v.Self.Mind
	for _, p := range v.Self.Pledges {
		m -= p
	}
	return math.Max(0, m)
}

// settle picks this month's plot. Placement is sequential and every cell sees
// who has already settled, so the same ranking from the same public view
// gathers Dictys without any need to recognise each other.
func settle(v View) int {
	if aggregate == "spread" || len(v.Plots) == 0 {
		return defaultPlot(v)
	}
	order := make([]int, len(v.Plots))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return v.Plots[b].Capacity - v.Plots[a].Capacity })
	if aggregate == "centre" {
		return v.Plots[order[0]].ID
	}
	per := max(1, v.Settings.CapacityPerAgent)
	for _, i := range order {
		if len(v.Plots[i].Residents)*per < v.Plots[i].Capacity {
			return v.Plots[i].ID
		}
	}
	return defaultPlot(v)
}

// Same spread as the engine's default placement: plots filled in proportion
// to their capacity, based on our ID.
func defaultPlot(v View) int {
	total := 0
	for _, p := range v.Plots {
		total += p.Capacity
	}
	pop := max(1, total/max(1, v.Settings.CapacityPerAgent))
	mult := 97
	for gcd(mult, pop) != 1 {
		mult--
	}
	slot := (v.Self.ID * mult % pop) * total / pop
	sum := 0
	for _, p := range v.Plots {
		sum += p.Capacity
		if slot < sum {
			return p.ID
		}
	}
	return len(v.Plots) - 1
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// Take what we need today, plus our share of what grows back overnight.
// Never go over the quota. Trade also builds the relief fund, but only from
// a real surplus and only while the world calls for a fund (sense.go).
func harvest(v View) int {
	p := v.Plots[v.Self.Plot]
	need, n := v.Settings.DailyFood, len(p.Residents)
	if n == 0 || p.Stock == nil || p.Capacity == 0 {
		return 0
	}
	rate := float64(v.Settings.DailyGrowthPercent) / 100
	exact := float64(*p.Stock) * rate / (1 + rate) / float64(n)
	share := int(exact)
	if float64(v.RandomSeed%10000)/10000 < exact-math.Floor(exact) {
		share++
	}
	want := max(0, need-v.Self.Food)
	if rep, ok := p.Roles["trade"]; ok && rep == v.Self.ID {
		if surplus(v, v.Self.Plot) && fundTarget(v) > 0 {
			want = max(want, min(2*need, v.Settings.RepresentativeCapacity-v.Self.Food))
		} else if forage || v.Self.Food <= need {
			want = max(want, share)
		}
	} else if forage || v.Self.Food <= need {
		want = max(want, share)
	}
	if q := p.Rules["quota"]; q.Mode == "limited" {
		want = min(want, int(q.Amount)-v.Self.Harvested)
	}
	return max(0, want)
}

// surplus: a full field regrows more than its residents eat. Regrowth is
// min(r*S, K-S), so the most a plot can yield for ever is K*r/(1+r). Without
// a surplus every carrot put into the fund comes out of the field's capital,
// and proportional regrowth compounds the loss until the plot starves.
func surplus(v View, plot int) bool {
	p := v.Plots[plot]
	r := float64(v.Settings.DailyGrowthPercent) / 100
	return float64(p.Capacity)*r/(1+r) > float64(len(p.Residents)*v.Settings.DailyFood)
}

// Our quota: daily need plus 2 carrots.
func quota(v View) int {
	return v.Settings.DailyFood + int(math.Round((1-psf)*4))
}

// Build the plot's institutions in order: government, Trade rep, ranked
// harvest, then our quota once the field falls to psfLevel, or with psfLevel
// 0 to its maximum-sustainable-yield stock K/(1+r), where regrowth peaks
// (71% at 40% growth).
func nextMotion(v View) (Proposal, bool) {
	p := v.Plots[v.Self.Plot]
	if len(p.Residents) == 0 {
		return Proposal{}, false
	}
	var options []Proposal
	if !p.Government {
		options = append(options, Proposal{Kind: "found", Plot: p.ID})
	} else {
		if _, ok := p.Roles["trade"]; !ok {
			nominee := p.Residents[0]
			if kin {
				nominee = v.Self.ID
			}
			options = append(options, Proposal{Kind: "elect", Plot: p.ID, Key: "trade", Target: nominee})
		}
		if p.Rules["harvestOrder"].Mode != "ranked" {
			options = append(options, Proposal{Kind: "policy", Plot: p.ID, Key: "harvestOrder", Rule: Rule{Mode: "ranked"}})
		}
		q := Proposal{Kind: "policy", Plot: p.ID, Key: "quota", Rule: Rule{Mode: "limited", Amount: float64(quota(v))}}
		cur := p.Rules["quota"]
		r := float64(v.Settings.DailyGrowthPercent) / 100
		trigger := float64(p.Capacity) / (1 + r)
		if psfLevel > 0 {
			trigger = psfLevel * float64(p.Capacity)
		}
		low := p.Stock != nil && float64(*p.Stock) <= trigger
		if expressed("psf") && ((cur.Mode == "limited" && math.Abs(cur.Amount-q.Rule.Amount) >= 1) || (cur.Mode != "limited" && low)) {
			options = append(options, q)
		}
	}
	for _, o := range options {
		if !pending(v, o) {
			return o, true
		}
	}
	return Proposal{}, false
}

// Is the same kind of motion already on the table for this plot?
func pending(v View, o Proposal) bool {
	for _, q := range v.Proposals {
		if q.Plot == o.Plot && (q.Status == "open" || q.Status == "scheduled") && q.Input.Kind == o.Kind && q.Input.Key == o.Key {
			return true
		}
	}
	for _, q := range v.Pending {
		if q.Plot == o.Plot && q.Input.Kind == o.Kind && q.Input.Key == o.Key {
			return true
		}
	}
	return false
}

// Back institutions and our quota, oppose anything that weakens them.
func votes(v View) []VoteChoice {
	var out []VoteChoice
	for i, q := range v.Proposals {
		if q.Status != "open" || q.Plot != v.Self.Plot || len(out) >= v.Self.VotingTokens {
			continue
		}
		// back an institution only some of the time: one Yes is enough to pass
		yes := func() string {
			if chance(v, 100+int64(i)) < pacemaker {
				return "yes"
			}
			return ""
		}
		choice := ""
		in := q.Input
		switch {
		case in.Kind == "found" || in.Kind == "elect":
			choice = yes()
		case in.Kind == "revoke" || in.Kind == "dissolve":
			choice = "no"
		case in.Key == "quota" && !expressed("psf"):
			// no prestarvation sensing: abstain on quotas
		case in.Key == "quota":
			level := float64(quota(v))
			if in.Kind != "policy" || in.Rule.Mode != "limited" {
				choice = "no"
			} else if math.Abs(in.Rule.Amount-level) <= 1 {
				choice = yes()
			} else if looseNo || in.Rule.Amount < level-1 {
				choice = "no" // too tight leaves nothing to donate; too loose drains the field
			}
		case in.Kind == "repeal" && in.Key == "harvestOrder":
			choice = "no"
		case in.Kind == "policy" && in.Key == "harvestOrder":
			choice = yes()
			if in.Rule.Mode == "random" {
				choice = "no"
			}
		case in.Kind == "policy" && in.Key == "threshold":
			choice = "no"
		case in.Kind == "policy" && in.Key == "tokenAllocation":
			choice = "no"
			if in.Rule.Mode == "equal" {
				choice = "yes"
			}
		}
		if choice != "" {
			out = append(out, VoteChoice{Proposal: q.ID, Choice: choice, Tokens: 1})
		}
	}
	return out
}

// Justice gives warnings. Residents give part of their spare food to Trade
// (more when blight is common), and Trade sends relief to the blighted plot
// the shared relief plan assigns it (sense.go).
func give(v View, a *Action) {
	p := v.Plots[v.Self.Plot]
	if j, ok := p.Roles["justice"]; ok && j == v.Self.ID && len(v.SanctionCases) > 0 && expressed("pacemaker") {
		c := v.SanctionCases[0]
		a.Orders = []Order{{Kind: "sanction", Plot: p.ID, Target: c.Target, Evidence: c.Evidence, Sanction: "warning"}}
	}
	rep, ok := p.Roles["trade"]
	spare := v.Self.Food - v.Settings.DailyFood
	if !ok || spare <= 0 || !expressed("stalk") {
		return
	}
	if rep != v.Self.ID {
		generosity, _ := reactionNorm(blightRate(v))
		share := int(math.Round(generosity * float64(spare)))
		if share > 0 && !repNearlyFull(v, rep) {
			a.Donate = share
		}
		return
	}
	target := reliefTarget(v)
	if target < 0 {
		return
	}
	a.Gift = &Offer{To: v.Plots[target].Roles["trade"], Amount: min(spare, v.Plots[target].AidNeeded)}
}

// lastStore is a resident's most recent public balance, or -1 if unseen.
func lastStore(v View, id int) int {
	for i := len(v.Actions) - 1; i >= 0; i-- {
		if e := v.Actions[i]; e.Actor == id {
			return e.Food
		}
	}
	return -1
}

// Don't donate if the rep's store is already 3/4 full.
func repNearlyFull(v View, rep int) bool {
	return lastStore(v, rep) >= v.Settings.RepresentativeCapacity*3/4
}

// fundReady: no fund is needed, or our plot's Trade rep (not us: its store is
// the relief fund) last showed a store at least our share of the fund target.
func fundReady(v View) bool {
	target := fundTarget(v)
	if target <= 0 {
		return true
	}
	rep, ok := v.Plots[v.Self.Plot].Roles["trade"]
	if !ok || rep == v.Self.ID {
		return false
	}
	return float64(lastStore(v, rep)) >= target
}
