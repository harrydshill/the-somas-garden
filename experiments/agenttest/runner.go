// Package agenttest runs a team strategy against built-in policies
// across seeds and configurable simulation settings.
package agenttest

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"selforg-garden/pkg/society"
)

type Config struct {
	AgentName       string
	FirstSeed       int64
	Seeds           int
	AgentCopies     int
	OpponentCopies  int
	Opponents       []string
	Settings        society.Settings
	Sweep           map[string][]json.RawMessage
	AgentParameters map[string]json.RawMessage // Values for parameters the strategy declares.
	Output          string
	AllowTimeouts   bool     // Count skipped phases instead of stopping, as a hosted match would.
	Report          bool     `json:"-"` // Write <name>-report.html beside the CSV.
	TurnLogs        string   `json:"-"` // Folder for per-day turnlog CSVs; empty disables them.
	Compare         string   `json:"-"` // Earlier report JSON to compare against.
	Retries         int      `json:"-"` // Replays of a world whose decisions were skipped.
	LeagueTeams     []string `json:"-"`
	League          bool     `json:"-"` // Every team is a submitted strategy; none is "the tested agent".
	Commit          string   `json:"-"` // Version label of the strategy, recorded in the report.
	Params          []Param  `json:"-"`
}

type configFile struct {
	AgentName       string                       `json:"agentName"`
	FirstSeed       *int64                       `json:"firstSeed"`
	Seeds           *int                         `json:"seeds"`
	AgentCopies     *int                         `json:"agentCopies"`
	OpponentCopies  *int                         `json:"opponentCopies"`
	Opponents       []string                     `json:"opponents"`
	Settings        json.RawMessage              `json:"settings"`
	Sweep           map[string][]json.RawMessage `json:"sweep"`
	AgentParameters map[string]json.RawMessage   `json:"agentParameters"`
	Output          string                       `json:"output"`
}

func defaults() Config {
	policies := society.DefaultTeams()
	opponents := make([]string, len(policies))
	for i, team := range policies {
		opponents[i] = team.Policy
	}
	return Config{AgentName: "TeamAgent", FirstSeed: 42, Seeds: 1, AgentCopies: 10, OpponentCopies: 10, Opponents: opponents, Settings: society.DefaultSettings(), Sweep: map[string][]json.RawMessage{}}
}

// Run attaches the caller's strategy runtime to each world and closes it before the next run.
func Run(attach func(*society.World) (func(), error), args []string) error {
	return RunStrategy(fixedStrategy(attach), args)
}

// RunLeague plays several submitted strategies against each other. attach must
// connect strategy i to team i.
func RunLeague(names []string, attach Attach, args []string) error {
	if len(names) < 2 {
		return errors.New("a league needs at least two teams")
	}
	return runExperiment(fixedStrategy(attach), names, args)
}

// RunStrategy is Run for a strategy whose declared parameters can be varied.
func RunStrategy(strategy Strategy, args []string) error {
	return runExperiment(strategy, nil, args)
}

func runExperiment(strategy Strategy, league []string, args []string) error {
	cfg := defaults()
	if league != nil {
		cfg.League, cfg.LeagueTeams, cfg.AgentName, cfg.Opponents = true, league, "League", nil
	}
	configPath := configArg(args)
	if configPath != "" {
		if err := loadConfig(configPath, &cfg); err != nil {
			return err
		}
	}

	fs := flag.NewFlagSet("agent experiment", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	name := fs.String("agent-name", cfg.AgentName, "label for the strategy being tested")
	seed := fs.Int64("seed", cfg.FirstSeed, "first seed in the inclusive seed sequence")
	seeds := fs.Int("seeds", cfg.Seeds, "number of consecutive seeds per setting combination")
	agentCopies := fs.Int("agent-copies", cfg.AgentCopies, "number of tested agents in each world")
	opponentCopies := fs.Int("opponent-copies", cfg.OpponentCopies, "number of agents for each selected built-in opponent")
	opponents := fs.String("opponents", strings.Join(cfg.Opponents, ","), "comma-separated built-in policies: warden,tinkerer,locust,envoy,baron,sunchaser,minimalist,stockpiler,feaster")
	days := fs.Int("days", cfg.Settings.Days, "days per month")
	months := fs.Int("months", cfg.Settings.Months, "months per world")
	plots := fs.Int("plots", cfg.Settings.Plots, "number of plots")
	output := fs.String("output", cfg.Output, "CSV path; default is .local/agent-experiments/<agent>/results.csv; use - for stdout")
	report := fs.Bool("report", true, "write an interactive HTML report beside the CSV (<name>-report.html)")
	compare := fs.String("compare", "", "a previous run's <name>-report.json to compare against, matched by setting and seed")
	turnLogs := fs.String("turn-logs", "", "also write per-day turnlog CSVs (turns.csv, agents.csv) for each world into this folder")
	allowTimeouts := fs.Bool("allow-timeouts", false, "count decisions that exceed the time limit (the phase is skipped, as in a real match) instead of stopping the run")
	retries := fs.Int("retries", 1, "with -allow-timeouts, replay a world this many times if decisions were skipped, keeping the cleanest")
	stress := fs.String("stress", "", "run stress tests: all, or a comma-separated list of "+strings.Join(stressList(), ", "))
	commit := fs.String("commit", "", "version label for the strategy, such as a git commit, saved in the report")
	fs.String("config", configPath, "JSON experiment configuration")
	var sets, sweeps, paramSets, paramSweeps stringFlags
	fs.Var(&paramSets, "param", "set a parameter the strategy declares with // lab:param, e.g. shareMode=top3 (repeatable)")
	fs.Var(&paramSweeps, "param-sweep", "try several parameter values, e.g. shareMode=all or rescueTrust=0:0.2:0.05 (repeatable)")
	fs.Var(&sets, "set", "set any JSON-named game setting, e.g. dailyFood=3 (repeatable)")
	fs.Var(&sweeps, "sweep", "setting values or inclusive numeric range, e.g. blightChance=0.04,0.12 or dailyFood=1:3:1 (repeatable)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}
	if *seeds < 1 || *agentCopies < 1 || *opponentCopies < 1 {
		return errors.New("seeds and team sizes must be positive")
	}
	if *seed > math.MaxInt64-int64(*seeds-1) {
		return errors.New("seed sequence exceeds the signed 64-bit range")
	}
	cfg.AgentName, cfg.FirstSeed, cfg.Seeds = *name, *seed, *seeds
	cfg.AgentCopies, cfg.OpponentCopies = *agentCopies, *opponentCopies
	cfg.Settings.Days, cfg.Settings.Months, cfg.Settings.Plots = *days, *months, *plots
	cfg.Settings.Copies = cfg.OpponentCopies
	cfg.Output = *output
	cfg.AllowTimeouts = *allowTimeouts
	cfg.Report, cfg.TurnLogs, cfg.Compare = *report, *turnLogs, *compare
	cfg.Retries, cfg.Commit, cfg.Params = *retries, *commit, strategy.Params()
	if *retries < 0 {
		return errors.New("retries cannot be negative")
	}
	cfg.Opponents = splitNonempty(*opponents)
	if strings.TrimSpace(cfg.AgentName) == "" {
		return errors.New("agent-name cannot be empty")
	}
	if len(cfg.Opponents) == 0 && !cfg.League {
		return errors.New("choose at least one built-in opponent")
	}
	if err := applySets(&cfg.Settings, sets); err != nil {
		return err
	}
	if err := addSweeps(cfg.Settings, cfg.Sweep, sweeps); err != nil {
		return err
	}
	axes, err := validateSweeps(cfg.Settings, cfg.Sweep)
	if err != nil {
		return err
	}
	tests, err := selectStress(*stress)
	if err != nil {
		return err
	}
	for name, raw := range cfg.AgentParameters {
		var value any
		if err := json.Unmarshal(raw, &value); err != nil {
			return fmt.Errorf("agentParameters %s: %w", name, err)
		}
		text := strings.TrimSpace(string(raw))
		if s, ok := value.(string); ok {
			text = s
		}
		// Command-line values come later, so they override the file.
		paramSets = append(stringFlags{name + "=" + text}, paramSets...)
	}
	fixed, paramAxes, err := parseParamFlags(cfg.Params, paramSets, paramSweeps)
	if err != nil {
		return err
	}
	set := newScenarioSet(cfg.Settings, tests, axes, cfg.Sweep, fixed, paramAxes)
	teams, err := makeTeams(cfg)
	if err != nil {
		return err
	}
	if cfg.Output == "" {
		cfg.Output = filepath.Join(".local", "agent-experiments", slug(cfg.AgentName), "results.csv")
	}
	// Select one combination at a time so a wide sweep cannot exhaust memory.
	combinations, err := set.size()
	if err != nil {
		return err
	}
	if combinations > math.MaxInt/cfg.Seeds/len(teams) {
		return errors.New("too many result rows")
	}
	fmt.Fprintf(os.Stderr, "%s: %d setting combinations × %d seeds × %d teams = %d result rows\n", cfg.AgentName, combinations, cfg.Seeds, len(teams), combinations*cfg.Seeds*len(teams))
	if cfg.Output != "-" {
		fmt.Fprintf(os.Stderr, "CSV: %s\n", cfg.Output)
	}
	groups := make([][]teamSummary, 0, combinations)
	analytics := newReportData(cfg, teams)
	if cfg.Compare != "" {
		baseline, err := loadBaseline(cfg.Compare)
		if err != nil {
			return fmt.Errorf("compare: %w", err)
		}
		analytics.Baseline = baseline
	}
	err = writeOutput(cfg.Output, func(out io.Writer) error {
		writer := csv.NewWriter(out)
		fields, err := settingFields(cfg.Settings)
		if err != nil {
			return err
		}
		header := append([]string{"seed", "agent_name", "agent_copies", "team", "team_copies"}, fields...)
		header = append(header, "mean_score", "alive", "alive_fraction", "exclusions", "stored_food", "field_food", "governments", "scenario", "timeouts")
		if err := writer.Write(header); err != nil {
			return err
		}
		for scenario := 0; scenario < combinations; scenario++ {
			current, err := set.at(scenario)
			if err != nil {
				return fmt.Errorf("scenario %d: %w", scenario+1, err)
			}
			label := current.Label
			settings, err := withOverrides(cfg.Settings, current.Settings)
			if err != nil {
				return fmt.Errorf("scenario %d: %w", scenario+1, err)
			}
			attach, err := strategy.Prepare(current.Params)
			if err != nil {
				return fmt.Errorf("scenario %d: %w", scenario+1, err)
			}
			teams := teams
			if current.Opponents != nil {
				changed := cfg
				changed.Opponents = current.Opponents
				if teams, err = makeTeams(changed); err != nil {
					return fmt.Errorf("scenario %d: %w", scenario+1, err)
				}
			}
			analytics.addScenario(current, reportTeams(cfg, teams))
			worlds := make([][]teamResult, 0, cfg.Seeds)
			for i := 0; i < cfg.Seeds; i++ {
				seed := cfg.FirstSeed + int64(i)
				logs := ""
				if cfg.TurnLogs != "" {
					logs = filepath.Join(cfg.TurnLogs, fmt.Sprintf("setting%02d-seed%d", scenario+1, seed))
				}
				world, recorder, timeouts, replays, err := playClean(settings, teams, seed, attach, cfg, logs)
				if err != nil {
					return fmt.Errorf("scenario %d, seed %d: %w", scenario+1, seed, err)
				}
				results := worldResults(world)
				for team, n := range timeouts {
					results[team].Timeouts = n
				}
				worlds = append(worlds, results)
				analytics.addWorld(seed, recorder, results, replays)
				if err := writeWorld(writer, world, results, cfg, label); err != nil {
					return err
				}
				writer.Flush()
				if err := writer.Error(); err != nil {
					return err
				}
				fmt.Fprintf(os.Stderr, "%s: setting %d/%d, seed %d complete\n", cfg.AgentName, scenario+1, combinations, seed)
			}
			rows := summarize(label, worlds)
			if cfg.League {
				rows = leagueRows(rows)
			}
			groups = append(groups, rows)
			analytics.addResults(groups[len(groups)-1])
		}
		return nil
	})
	if err != nil {
		return err
	}
	// Stdout carries the streamed CSV when -output is "-", so keep the table on stderr then.
	table := io.Writer(os.Stdout)
	if cfg.Output == "-" {
		table = os.Stderr
	}
	if err := printSummary(table, cfg, cfg.Settings, groups); err != nil {
		return err
	}
	if cfg.Output == "-" {
		return nil
	}
	path := summaryPath(cfg.Output)
	if err := writeOutput(path, func(out io.Writer) error { return writeSummaryCSV(out, groups) }); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Summary CSV: %s\n", path)
	if cfg.Report {
		page := reportPath(cfg.Output)
		if err := writeOutput(page, func(out io.Writer) error { return writeReport(out, analytics) }); err != nil {
			return err
		}
		data := strings.TrimSuffix(page, ".html") + ".json"
		if err := writeOutput(data, func(out io.Writer) error { return json.NewEncoder(out).Encode(analytics.withoutBaseline()) }); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "Report: %s (data for -compare: %s)\n", page, data)
	}
	return nil
}

// playClean plays one world. With AllowTimeouts, a world in which decisions were
// skipped is replayed up to cfg.Retries times from the same seed, keeping the
// attempt with the fewest skips. Scores play no part in the choice.
func playClean(settings society.Settings, teams []society.Team, seed int64, attach Attach, cfg Config, logs string) (*society.World, *dayRecorder, map[int]int, int, error) {
	var bestWorld *society.World
	var bestRecorder *dayRecorder
	var bestTimeouts map[int]int
	fewest, replays := math.MaxInt, 0
	for attempt := 0; attempt <= cfg.Retries; attempt++ {
		world, err := society.New(settings, teams, seed)
		if err != nil {
			return nil, nil, nil, 0, err
		}
		// Logs are written to a fresh folder and moved into place once chosen.
		dir := ""
		if logs != "" {
			if _, err := os.Stat(logs); err == nil {
				return nil, nil, nil, 0, fmt.Errorf("%s already holds logs; choose another -turn-logs folder", logs)
			}
			if err := os.MkdirAll(filepath.Dir(logs), 0o755); err != nil {
				return nil, nil, nil, 0, err
			}
			parent, err := os.MkdirTemp(filepath.Dir(logs), ".attempt-")
			if err != nil {
				return nil, nil, nil, 0, err
			}
			defer os.RemoveAll(parent)
			dir = filepath.Join(parent, "logs")
		}
		recorder := newDayRecorder(world, dir)
		timeouts, err := playWorld(world, attach, cfg.AllowTimeouts, recorder)
		if err != nil {
			return nil, nil, nil, 0, err
		}
		if recorder.err != nil {
			return nil, nil, nil, 0, fmt.Errorf("turn log: %w", recorder.err)
		}
		skipped := 0
		for _, n := range timeouts {
			skipped += n
		}
		replays = attempt
		if skipped < fewest {
			bestWorld, bestRecorder, bestTimeouts, fewest = world, recorder, timeouts, skipped
		}
		if fewest == 0 {
			break
		}
	}
	if logs != "" {
		if err := os.Rename(bestRecorder.turnLogs, logs); err != nil {
			return nil, nil, nil, 0, err
		}
	}
	return bestWorld, bestRecorder, bestTimeouts, replays, nil
}

// isTimeout matches both the worker's and the engine's time-limit messages.
func isTimeout(message string) bool {
	return strings.Contains(message, "decision time limit") || strings.Contains(message, "decision time budget")
}

// playWorld runs one world to completion. With allowTimeouts, a decision that
// exceeds the time limit is skipped by the engine and counted per team;
// every other strategy error still stops the run.
func playWorld(world *society.World, attach func(*society.World) (func(), error), allowTimeouts bool, rec *dayRecorder) (map[int]int, error) {
	closeRuntime, err := attach(world)
	if err != nil {
		return nil, err
	}
	defer closeRuntime()
	timeouts := map[int]int{}
	tolerated := func(message string) bool { return allowTimeouts && isTimeout(message) }
	// Some steps call several decisions. Remember the first failure even if a
	// later callback would clear the agent's Error field before the step ends.
	var decisionErr error
	for id, decide := range world.Deciders {
		world.Deciders[id] = func(v society.Observation) society.Decision {
			if decisionErr != nil {
				return society.Decision{}
			}
			// Self.Error repeats the previous decision's failure, which was
			// already counted when it was returned.
			if v.Self.Error != "" && !tolerated(v.Self.Error) {
				decisionErr = fmt.Errorf("month %d day %d, agent %d: %s", v.Month, v.Day, v.Self.ID, v.Self.Error)
				return society.Decision{}
			}
			start := time.Now()
			action := decide(v)
			if rec != nil {
				rec.timeDecision(world.Agents[v.Self.ID].Team, v.Phase, time.Since(start), time.Duration(world.Settings.DecisionMS)*time.Millisecond)
			}
			if action.Error != "" {
				if tolerated(action.Error) {
					timeouts[world.Agents[v.Self.ID].Team]++
				} else {
					decisionErr = fmt.Errorf("month %d day %d, %s, agent %d: %s", v.Month, v.Day, v.Phase, v.Self.ID, action.Error)
				}
			}
			return action
		}
	}
	for !world.Done {
		if err := world.Step(); err != nil {
			return nil, err
		}
		if rec != nil {
			rec.observe(world)
		}
		if decisionErr != nil {
			if isTimeout(decisionErr.Error()) {
				decisionErr = fmt.Errorf("%w (rerun with -allow-timeouts to count skipped phases and continue)", decisionErr)
			}
			return nil, decisionErr
		}
		for id := range world.Deciders {
			if message := world.Agents[id].Error; message != "" && !tolerated(message) {
				return nil, fmt.Errorf("month %d day %d, %s, agent %d: %s", world.Month, world.Day, world.Phase, id, message)
			}
		}
	}
	return timeouts, nil
}

func writeWorld(writer *csv.Writer, world *society.World, results []teamResult, cfg Config, scenario string) error {
	settingValues, err := settingRecord(world.Settings)
	if err != nil {
		return err
	}
	// Only endpoint field totals are needed. Copying a full replay snapshot
	// would also duplicate and encode the complete final month's event log.
	fieldFood, governments := 0, 0
	for _, plot := range world.Plots {
		fieldFood += plot.Stock
		if plot.Government {
			governments++
		}
	}
	for _, t := range results {
		record := []string{
			strconv.FormatInt(world.Seed, 10), cfg.AgentName, strconv.Itoa(cfg.AgentCopies),
			t.Team, strconv.Itoa(t.Count),
		}
		record = append(record, settingValues...)
		record = append(record,
			number(t.Score),
			strconv.Itoa(t.Alive), number(float64(t.Alive)/float64(t.Count)),
			strconv.Itoa(t.Exclusions), strconv.Itoa(t.Stored),
			strconv.Itoa(fieldFood), strconv.Itoa(governments), scenario, strconv.Itoa(t.Timeouts),
		)
		if err := writer.Write(record); err != nil {
			return err
		}
	}
	return nil
}

type stringFlags []string

func (f *stringFlags) String() string         { return strings.Join(*f, ";") }
func (f *stringFlags) Set(value string) error { *f = append(*f, value); return nil }

func configArg(args []string) string {
	var path string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			break
		}
		if strings.HasPrefix(arg, "--") {
			arg = arg[1:]
		}
		if value, ok := strings.CutPrefix(arg, "-config="); ok {
			path = value
		} else if arg == "-config" && i+1 < len(args) {
			i++
			path = args[i]
		}
	}
	return path
}

func loadConfig(path string, cfg *Config) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !json.Valid(data) {
		return errors.New("invalid experiment config JSON")
	}
	var raw configFile
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&raw); err != nil {
		return err
	}
	if raw.AgentName != "" {
		cfg.AgentName = raw.AgentName
	}
	if raw.FirstSeed != nil {
		cfg.FirstSeed = *raw.FirstSeed
	}
	if raw.Seeds != nil {
		cfg.Seeds = *raw.Seeds
	}
	if raw.AgentCopies != nil {
		cfg.AgentCopies = *raw.AgentCopies
	}
	if raw.OpponentCopies != nil {
		cfg.OpponentCopies = *raw.OpponentCopies
	}
	if raw.Opponents != nil {
		cfg.Opponents = raw.Opponents
	}
	if len(raw.Settings) > 0 {
		if err = json.Unmarshal(raw.Settings, &cfg.Settings); err != nil {
			return fmt.Errorf("settings: %w", err)
		}
	}
	if raw.Sweep != nil {
		cfg.Sweep = raw.Sweep
	}
	cfg.AgentParameters, cfg.Output = raw.AgentParameters, raw.Output
	return nil
}

func splitNonempty(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		if value := strings.TrimSpace(part); value != "" {
			out = append(out, value)
		}
	}
	return out
}

func applySets(settings *society.Settings, sets []string) error {
	for _, item := range sets {
		key, value, ok := strings.Cut(item, "=")
		if !ok {
			return fmt.Errorf("setting %q must use name=value", item)
		}
		raw, err := settingRaw(*settings)
		if err != nil {
			return err
		}
		base, ok := raw[key]
		if !ok {
			return fmt.Errorf("unknown game setting %q", key)
		}
		if key == "copies" {
			return errors.New("use -agent-copies and -opponent-copies to set team population")
		}
		parsed, err := parseValue(value, base)
		if err != nil {
			return fmt.Errorf("setting %s: %w", key, err)
		}
		raw[key] = parsed
		if err = decodeSettings(raw, settings); err != nil {
			return fmt.Errorf("setting %s: %w", key, err)
		}
	}
	return nil
}

func addSweeps(settings society.Settings, sweeps map[string][]json.RawMessage, flags []string) error {
	for _, item := range flags {
		key, valuesText, ok := strings.Cut(item, "=")
		if !ok {
			return fmt.Errorf("sweep %q must use setting=value,value", item)
		}
		base, err := settingRaw(settings)
		if err != nil {
			return err
		}
		baseValue, ok := base[key]
		if !ok {
			return fmt.Errorf("unknown game setting %q", key)
		}
		parts := splitSweepValues(valuesText)
		if parts == nil {
			rangeValues, rangeErr := numericRange(valuesText, baseValue)
			if rangeErr != nil {
				return fmt.Errorf("sweep %s: %w", key, rangeErr)
			}
			sweeps[key] = rangeValues
			continue
		}
		values := make([]json.RawMessage, 0, len(parts))
		for _, part := range parts {
			value, err := parseValue(strings.TrimSpace(part), baseValue)
			if err != nil {
				return fmt.Errorf("sweep %s: %w", key, err)
			}
			values = append(values, value)
		}
		sweeps[key] = values
	}
	return nil
}

func splitSweepValues(text string) []string {
	text = strings.TrimSpace(text)
	if json.Valid([]byte(text)) && (strings.HasPrefix(text, "[") || strings.HasPrefix(text, "{")) {
		return []string{text}
	}
	if strings.Contains(text, ";") {
		return strings.Split(text, ";")
	}
	if strings.Contains(text, ",") {
		return strings.Split(text, ",")
	}
	if strings.Contains(text, ":") {
		return nil
	}
	return []string{text}
}

func numericRange(text string, base json.RawMessage) ([]json.RawMessage, error) {
	var sample any
	if err := json.Unmarshal(base, &sample); err != nil {
		return nil, err
	}
	if _, ok := sample.(float64); !ok {
		return nil, fmt.Errorf("ranges use start:stop[:step] and require a numeric setting")
	}
	parts := strings.Split(text, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return nil, fmt.Errorf("use start:stop or start:stop:step")
	}
	start, err := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
	if err != nil {
		return nil, err
	}
	stop, err := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
	if err != nil {
		return nil, err
	}
	step := 1.0
	if start > stop {
		step = -1
	}
	if len(parts) == 3 {
		step, err = strconv.ParseFloat(strings.TrimSpace(parts[2]), 64)
		if err != nil {
			return nil, err
		}
	}
	if math.IsNaN(start) || math.IsInf(start, 0) || math.IsNaN(stop) || math.IsInf(stop, 0) || math.IsNaN(step) || math.IsInf(step, 0) {
		return nil, errors.New("range bounds and step must be finite")
	}
	if step == 0 || (start < stop && step < 0) || (start > stop && step > 0) {
		return nil, fmt.Errorf("range step must point from start toward stop")
	}
	intervals := (stop - start) / step
	// Treat the last value as the endpoint if decimal-to-binary rounding put
	// the computed interval count a few representable values either side.
	end := math.Round(intervals)
	if math.Abs(intervals-end) <= 4*(math.Nextafter(intervals, math.Inf(1))-intervals) {
		intervals = end
	}
	if math.IsInf(intervals, 0) || intervals >= 1000 {
		return nil, errors.New("range exceeds 1000 values")
	}
	out := make([]json.RawMessage, int(intervals)+1)
	previous := start
	for i := range out {
		value := start + float64(i)*step
		if i > 0 && float64(i) == intervals {
			value = stop
		}
		if i > 0 && value == previous {
			return nil, errors.New("range step is too small to change the value")
		}
		out[i] = json.RawMessage(strconv.FormatFloat(value, 'f', -1, 64))
		previous = value
	}
	return out, nil
}

func parseValue(value string, base json.RawMessage) (json.RawMessage, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, errors.New("value cannot be empty")
	}
	var original any
	if err := json.Unmarshal(base, &original); err != nil {
		return nil, err
	}
	if _, isString := original.(string); isString && !strings.HasPrefix(value, "\"") {
		b, err := json.Marshal(value)
		return b, err
	}
	if !json.Valid([]byte(value)) {
		return nil, fmt.Errorf("%q is not valid JSON; arrays must be JSON values", value)
	}
	return json.RawMessage(value), nil
}

func validateSweeps(settings society.Settings, sweeps map[string][]json.RawMessage) ([]string, error) {
	base, err := settingRaw(settings)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(sweeps))
	for key, values := range sweeps {
		if _, ok := base[key]; !ok {
			return nil, fmt.Errorf("unknown sweep setting %q", key)
		}
		if key == "copies" {
			return nil, errors.New("use agentCopies and opponentCopies to set team population")
		}
		if len(values) == 0 {
			return nil, fmt.Errorf("sweep %s has no values", key)
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys, nil
}

func combinationAt(index int, keys []string, axes map[string][]json.RawMessage) map[string]json.RawMessage {
	row := make(map[string]json.RawMessage, len(keys))
	for i := len(keys) - 1; i >= 0; i-- {
		key := keys[i]
		values := axes[key]
		row[key] = values[index%len(values)]
		index /= len(values)
	}
	return row
}

func withOverrides(settings society.Settings, overrides map[string]json.RawMessage) (society.Settings, error) {
	raw, err := settingRaw(settings)
	if err != nil {
		return society.Settings{}, err
	}
	for key, value := range overrides {
		raw[key] = value
	}
	var result society.Settings
	if err = decodeSettings(raw, &result); err != nil {
		return result, err
	}
	return result, nil
}

func settingRaw(settings society.Settings) (map[string]json.RawMessage, error) {
	b, err := json.Marshal(settings)
	if err != nil {
		return nil, err
	}
	var raw map[string]json.RawMessage
	err = json.Unmarshal(b, &raw)
	if err != nil {
		return nil, err
	}
	// Include fields that use omitempty and are currently zero so every public
	// simulation setting remains addressable by -set and -sweep.
	typeOf := reflect.TypeOf(settings)
	valueOf := reflect.ValueOf(settings)
	for i := 0; i < typeOf.NumField(); i++ {
		field := typeOf.Field(i)
		name := strings.Split(field.Tag.Get("json"), ",")[0]
		if name == "" || name == "-" {
			continue
		}
		if _, exists := raw[name]; exists {
			continue
		}
		encoded, marshalErr := json.Marshal(valueOf.Field(i).Interface())
		if marshalErr != nil {
			return nil, marshalErr
		}
		raw[name] = encoded
	}
	return raw, err
}

func decodeSettings(raw map[string]json.RawMessage, dst *society.Settings) error {
	b, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}

func settingFields(settings society.Settings) ([]string, error) {
	raw, err := settingRaw(settings)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(raw))
	for key := range raw {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys, nil
}

func settingRecord(settings society.Settings) ([]string, error) {
	raw, err := settingRaw(settings)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(raw))
	for key := range raw {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	values := make([]string, len(keys))
	for i, key := range keys {
		var decoded any
		if err = json.Unmarshal(raw[key], &decoded); err != nil {
			return nil, err
		}
		if text, ok := decoded.(string); ok {
			values[i] = text
		} else {
			values[i] = strings.TrimSpace(string(raw[key]))
		}
	}
	return values, nil
}

func scenarioLabel(overrides map[string]json.RawMessage) string {
	keys := make([]string, 0, len(overrides))
	for key := range overrides {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+strings.TrimSpace(string(overrides[key])))
	}
	return strings.Join(parts, ";")
}

func makeTeams(cfg Config) ([]society.Team, error) {
	teams := []society.Team{{Name: cfg.AgentName, Policy: "warden", Copies: cfg.AgentCopies}}
	if cfg.League {
		teams = nil
		for _, name := range cfg.LeagueTeams {
			teams = append(teams, society.Team{Name: name, Policy: "warden", Copies: cfg.AgentCopies})
		}
	}
	known := map[string]society.PresetInfo{}
	for _, p := range society.Presets() {
		known[strings.ToLower(p.Policy)] = p
		known[normalize(p.Name)] = p
	}
	for _, selected := range cfg.Opponents {
		key := strings.ToLower(strings.TrimSpace(selected))
		preset, ok := known[key]
		if !ok {
			preset, ok = known[normalize(selected)]
		}
		if !ok {
			return nil, fmt.Errorf("unknown opponent %q; use a built-in policy name from -opponents", selected)
		}
		teams = append(teams, society.Team{Name: preset.Name, Policy: preset.Policy, Copies: cfg.OpponentCopies})
	}
	return teams, nil
}

func normalize(value string) string {
	value = strings.ToLower(value)
	return strings.NewReplacer(" ", "", "-", "", "_", "").Replace(value)
}

func slug(value string) string {
	var clean strings.Builder
	for _, r := range strings.ToLower(value) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			clean.WriteRune(r)
		}
	}
	name := clean.String()
	if name == "" || !filepath.IsLocal(name) {
		return "agent"
	}
	return name
}

func number(v float64) string { return strconv.FormatFloat(v, 'f', 4, 64) }

// Complete a file in its destination directory, then publish it with one rename.
// Stdout deliberately streams rows as worlds complete.
func writeOutput(path string, write func(io.Writer) error) error {
	if path == "-" {
		return write(os.Stdout)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".results-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = write(f)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
