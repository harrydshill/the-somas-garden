package agenttest

import (
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"

	"selforg-garden/pkg/society"
)

// teamResult is one team's outcome in one completed world.
type teamResult struct {
	Team       string
	Score      float64
	Count      int
	Alive      int
	Exclusions int
	Stored     int
	Timeouts   int // Decisions skipped for exceeding the time limit.
}

// worldResults extracts the per-team endpoint measurements written to the CSV.
func worldResults(world *society.World) []teamResult {
	out := make([]teamResult, len(world.Teams))
	for i := range out {
		out[i].Team = world.Teams[i].Name
	}
	for _, month := range world.Months {
		for _, result := range month.Teams {
			out[result.Team].Score += result.Mean
			out[result.Team].Exclusions += result.Exclusions
		}
	}
	if n := len(world.Months); n > 0 {
		for i := range out {
			out[i].Score /= float64(n)
		}
	}
	for _, agent := range world.Agents {
		t := &out[agent.Team]
		t.Count++
		t.Stored += agent.Food
		if agent.Alive {
			t.Alive++
		}
	}
	return out
}

// teamSummary aggregates one team across every seed of one setting combination.
type teamSummary struct {
	Scenario    string
	Team        string
	Tested      bool
	Worlds      int
	Mean, SD    float64
	CI95        float64 // half-width; NaN with fewer than two worlds
	Min, Max    float64
	MeanRank    float64
	FirstPlaces int
	// For opponents: worlds in which the tested agent scored strictly higher.
	AgentWins     int
	AliveFraction float64
	Exclusions    float64
	Stored        float64
	Timeouts      int // Total across worlds.
	Rank          int
	// For opponents: the tested agent's score minus this team's, paired by
	// world, with the half-width of its 95% Student t interval (NaN with
	// fewer than two worlds). Pairing removes the variation between seeds,
	// so it detects real differences that overlapping CIs would hide.
	PairedDiff, PairedCI float64
	SeedsNeeded          int // worlds needed to confirm PairedDiff; 0 if over 1000
}

// summarize ranks teams by mean score within one setting combination.
// Team 0 is always the tested agent.
func summarize(scenario string, worlds [][]teamResult) []teamSummary {
	if len(worlds) == 0 {
		return nil
	}
	teams := len(worlds[0])
	out := make([]teamSummary, teams)
	scores := make([][]float64, teams)
	for i := range out {
		out[i] = teamSummary{Scenario: scenario, Team: worlds[0][i].Team, Tested: i == 0, Worlds: len(worlds), Min: math.Inf(1), Max: math.Inf(-1)}
	}
	for _, world := range worlds {
		for i, r := range world {
			s := &out[i]
			scores[i] = append(scores[i], r.Score)
			s.Min, s.Max = math.Min(s.Min, r.Score), math.Max(s.Max, r.Score)
			// Competition ranking: 1 + number of teams strictly ahead.
			rank := 1
			for _, other := range world {
				if other.Score > r.Score {
					rank++
				}
			}
			s.MeanRank += float64(rank)
			if rank == 1 {
				s.FirstPlaces++
			}
			if i > 0 && world[0].Score > r.Score {
				s.AgentWins++
			}
			if r.Count > 0 {
				s.AliveFraction += float64(r.Alive) / float64(r.Count)
			}
			s.Exclusions += float64(r.Exclusions)
			s.Stored += float64(r.Stored)
			s.Timeouts += r.Timeouts
		}
	}
	n := float64(len(worlds))
	for i := range out {
		s := &out[i]
		s.Mean, s.SD = meanSD(scores[i])
		s.CI95 = math.NaN()
		if len(worlds) > 1 {
			s.CI95 = tCritical95(len(worlds)-1) * s.SD / math.Sqrt(n)
		}
		s.PairedDiff, s.PairedCI = math.NaN(), math.NaN()
		if i > 0 {
			diffs := make([]float64, len(worlds))
			for w := range worlds {
				diffs[w] = scores[0][w] - scores[i][w]
			}
			mean, sd := meanSD(diffs)
			s.PairedDiff = mean
			s.SeedsNeeded = seedsNeeded(mean, sd)
			if len(diffs) > 1 {
				s.PairedCI = tCritical95(len(diffs)-1) * sd / math.Sqrt(n)
			}
		}
		s.MeanRank /= n
		s.AliveFraction /= n
		s.Exclusions /= n
		s.Stored /= n
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Mean > out[b].Mean })
	for i := range out {
		out[i].Rank = i + 1
	}
	return out
}

func meanSD(values []float64) (float64, float64) {
	var sum float64
	for _, v := range values {
		sum += v
	}
	mean := sum / float64(len(values))
	if len(values) < 2 {
		return mean, 0
	}
	var sq float64
	for _, v := range values {
		sq += (v - mean) * (v - mean)
	}
	return mean, math.Sqrt(sq / float64(len(values)-1))
}

// tCritical95 is the two-sided 95% Student t critical value.
func tCritical95(df int) float64 {
	table := []float64{12.706, 4.303, 3.182, 2.776, 2.571, 2.447, 2.365, 2.306, 2.262, 2.228,
		2.201, 2.179, 2.160, 2.145, 2.131, 2.120, 2.110, 2.101, 2.093, 2.086,
		2.080, 2.074, 2.069, 2.064, 2.060, 2.056, 2.052, 2.048, 2.045, 2.042}
	switch {
	case df < 1:
		return math.NaN()
	case df <= len(table):
		return table[df-1]
	case df <= 60:
		return 2.000
	case df <= 120:
		return 1.980
	}
	return 1.960
}

// printSummary writes a human-readable results table for each setting combination.
func printSummary(w io.Writer, cfg Config, settings society.Settings, groups [][]teamSummary) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', tabwriter.AlignRight)
	last := cfg.FirstSeed + int64(cfg.Seeds) - 1
	seeds := fmt.Sprintf("seed %d", cfg.FirstSeed)
	if cfg.Seeds > 1 {
		seeds = fmt.Sprintf("%d seeds (%d–%d)", cfg.Seeds, cfg.FirstSeed, last)
	}
	if cfg.League {
		fmt.Fprintf(tw, "\nLEAGUE  %d teams · %s · %d plots · %d days × %d months · %d agents per team\n",
			len(cfg.LeagueTeams)+len(cfg.Opponents), seeds, settings.Plots, settings.Days, settings.Months, cfg.AgentCopies)
	} else {
		fmt.Fprintf(tw, "\nRESULTS  %s vs %d built-in teams · %s · %d plots · %d days × %d months · %d %s agents, %d per opponent\n",
			cfg.AgentName, len(cfg.Opponents), seeds, settings.Plots, settings.Days, settings.Months, cfg.AgentCopies, cfg.AgentName, cfg.OpponentCopies)
	}
	for _, rows := range groups {
		if len(rows) == 0 {
			continue
		}
		if rows[0].Scenario != "" {
			fmt.Fprintf(tw, "\nSetting: %s\n", rows[0].Scenario)
		}
		fmt.Fprintln(tw)
		fmt.Fprintln(tw, "#\tTeam\t\tMean score\t95% CI ±\tStd dev\tMin\tMax\tAvg rank\t1st places\tAlive\tExclusions\tStored food\tAgent beat them\t")
		for _, s := range rows {
			marker, beat := "", fmt.Sprintf("%d/%d", s.AgentWins, s.Worlds)
			if s.Tested {
				marker, beat = "◀ tested", "—"
			}
			fmt.Fprintf(tw, "%d\t%s\t%s\t%.2f\t%s\t%.2f\t%.2f\t%.2f\t%.2f\t%d/%d\t%.0f%%\t%.1f\t%.1f\t%s\t\n",
				s.Rank, s.Team, marker, s.Mean, optional(s.CI95), s.SD, s.Min, s.Max, s.MeanRank, s.FirstPlaces, s.Worlds,
				100*s.AliveFraction, s.Exclusions, s.Stored, beat)
		}
		fmt.Fprintln(tw, verdict(rows))
		for _, s := range rows {
			if s.Timeouts > 0 {
				fmt.Fprintf(tw, "⚠ %s: %d decisions exceeded the time limit and were skipped; its score may understate it.\n", s.Team, s.Timeouts)
			}
		}
	}
	fmt.Fprintln(tw, "\nMean score: average of monthly team means. Avg rank / 1st places: by score within each world. Alive: end of final month.")
	fmt.Fprintln(tw, "Exclusions and stored food: per world. CI uses Student's t. The verdict compares the agent with its rival seed by seed (paired t-test).")
	return tw.Flush()
}

// leagueRows clears the tested-agent comparisons, which a league does not have.
func leagueRows(rows []teamSummary) []teamSummary {
	for i := range rows {
		rows[i].Tested, rows[i].AgentWins, rows[i].SeedsNeeded = false, 0, 0
		rows[i].PairedDiff, rows[i].PairedCI = math.NaN(), math.NaN()
	}
	return rows
}

// verdict states where the tested agent finished and whether its lead or gap is clear.
func verdict(rows []teamSummary) string {
	var tested *teamSummary
	for i := range rows {
		if rows[i].Tested {
			tested = &rows[i]
		}
	}
	if tested == nil {
		if len(rows) < 2 {
			return ""
		}
		return fmt.Sprintf("→ %s leads the league, %+.2f ahead of %s.", rows[0].Team, rows[0].Mean-rows[1].Mean, rows[1].Team)
	}
	line := fmt.Sprintf("→ %s finished #%d of %d", tested.Team, tested.Rank, len(rows))
	if math.IsNaN(tested.CI95) {
		return line + " (one seed: run more seeds before drawing conclusions)."
	}
	var rival *teamSummary
	if tested.Rank == 1 && len(rows) > 1 {
		rival = &rows[1]
	} else if tested.Rank > 1 {
		rival = &rows[0]
	}
	if rival == nil {
		return line + "."
	}
	// rival.PairedDiff is tested minus rival, paired by world.
	gap, ci := rival.PairedDiff, rival.PairedCI
	strength := fmt.Sprintf("±%.2f, within noise", ci)
	switch {
	case math.IsNaN(ci):
		strength = "one world"
	case ci == 0 && gap != 0, ci > 0 && math.Abs(gap) > ci:
		strength = fmt.Sprintf("±%.2f, significant at 95%%", ci)
	case rival.SeedsNeeded > rival.Worlds:
		strength += fmt.Sprintf("; about %d seeds would settle a gap this size", rival.SeedsNeeded)
	}
	return fmt.Sprintf("%s, %+.2f vs %s (paired by seed %s).", line, gap, rival.Team, strength)
}

func optional(v float64) string {
	if math.IsNaN(v) {
		return "—"
	}
	return fmt.Sprintf("%.2f", v)
}

// summaryPath places the summary beside the results file.
func summaryPath(output string) string {
	ext := filepath.Ext(output)
	return strings.TrimSuffix(output, ext) + "-summary.csv"
}

func writeSummaryCSV(w io.Writer, groups [][]teamSummary) error {
	writer := csv.NewWriter(w)
	header := []string{"scenario", "rank", "team", "tested_agent", "worlds", "mean_score", "sd_score", "ci95", "min_score", "max_score",
		"mean_rank", "first_places", "agent_beat_team", "alive_fraction", "exclusions_per_world", "stored_food_per_world", "timeouts",
		"agent_minus_team", "agent_minus_team_ci95"}
	if err := writer.Write(header); err != nil {
		return err
	}
	for _, rows := range groups {
		for _, s := range rows {
			beat := strconv.Itoa(s.AgentWins)
			if s.Tested {
				beat = ""
			}
			ci := ""
			if !math.IsNaN(s.CI95) {
				ci = number(s.CI95)
			}
			if err := writer.Write([]string{s.Scenario, strconv.Itoa(s.Rank), s.Team, strconv.FormatBool(s.Tested), strconv.Itoa(s.Worlds),
				number(s.Mean), number(s.SD), ci, number(s.Min), number(s.Max), number(s.MeanRank), strconv.Itoa(s.FirstPlaces), beat,
				number(s.AliveFraction), number(s.Exclusions), number(s.Stored), strconv.Itoa(s.Timeouts),
				optionalNumber(s.PairedDiff), optionalNumber(s.PairedCI)}); err != nil {
				return err
			}
		}
	}
	writer.Flush()
	return writer.Error()
}

func optionalNumber(v float64) string {
	if math.IsNaN(v) {
		return ""
	}
	return number(v)
}
