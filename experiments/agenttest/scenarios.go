package agenttest

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"selforg-garden/pkg/society"
)

// scenario is one set of conditions the agent is tested under.
type scenario struct {
	Label     string
	Stress    string
	Settings  map[string]json.RawMessage
	Params    map[string]string
	Opponents []string // nil keeps the run's opponents
}

// stressTest is a named set of conditions for -stress.
type stressTest struct {
	Name, Help string
	Settings   func(society.Settings) map[string]any
	Opponents  []string
}

var stressTests = []stressTest{
	{Name: "normal", Help: "the run's own settings", Settings: func(society.Settings) map[string]any { return nil }},
	{Name: "heavy-blight", Help: "20% daily blight chance", Settings: func(society.Settings) map[string]any {
		return map[string]any{"blightChance": 0.2}
	}},
	{Name: "scarcity", Help: "fields start half as full", Settings: func(s society.Settings) map[string]any {
		return map[string]any{"startingStock": s.StartingStock / 2}
	}},
	{Name: "slow-growth", Help: "crops grow at 60% of the usual rate", Settings: func(s society.Settings) map[string]any {
		return map[string]any{"dailyGrowthPercent": int(math.Round(0.6 * float64(s.DailyGrowthPercent)))}
	}},
	{Name: "crowding", Help: "two thirds of the plots, so more agents on each", Settings: func(s society.Settings) map[string]any {
		return map[string]any{"plots": max(1, s.Plots*2/3)}
	}},
	{Name: "greedy-opponents", Help: "only Locusts, Sunchasers and Feasters", Settings: func(society.Settings) map[string]any { return nil },
		Opponents: []string{"locust", "sunchaser", "feaster"}},
}

// StressNames lists the available stress tests with their descriptions.
func StressNames() [][2]string {
	out := make([][2]string, len(stressTests))
	for i, t := range stressTests {
		out[i] = [2]string{t.Name, t.Help}
	}
	return out
}

func selectStress(text string) ([]stressTest, error) {
	if text == "" {
		return []stressTest{{}}, nil
	}
	if text == "all" {
		return stressTests, nil
	}
	var out []stressTest
	for _, name := range splitNonempty(text) {
		found := false
		for _, t := range stressTests {
			if t.Name == name {
				out, found = append(out, t), true
			}
		}
		if !found {
			return nil, fmt.Errorf("unknown stress test %q; use all or a comma-separated list of %s", name, strings.Join(stressList(), ", "))
		}
	}
	return out, nil
}

func stressList() []string {
	out := make([]string, len(stressTests))
	for i, t := range stressTests {
		out[i] = t.Name
	}
	return out
}

// parseParamFlags reads -param name=value and -param-sweep name=a,b,c flags.
// Every value is checked against the strategy's declarations up front, so a
// typo fails before any world is played.
func parseParamFlags(declared []Param, sets, sweeps []string) (map[string]string, map[string][]string, error) {
	byName := map[string]Param{}
	for _, p := range declared {
		byName[p.Name] = p
	}
	fixed, axes := map[string]string{}, map[string][]string{}
	for _, item := range sets {
		name, value, ok := strings.Cut(item, "=")
		if !ok {
			return nil, nil, fmt.Errorf("parameter %q must use name=value", item)
		}
		p, known := byName[name]
		if !known {
			return nil, nil, unknownParam(name, declared)
		}
		if err := p.check(value); err != nil {
			return nil, nil, fmt.Errorf("parameter %s: %w", name, err)
		}
		fixed[name] = value
	}
	for _, item := range sweeps {
		name, text, ok := strings.Cut(item, "=")
		if !ok {
			return nil, nil, fmt.Errorf("parameter sweep %q must use name=value,value", item)
		}
		p, known := byName[name]
		if !known {
			return nil, nil, unknownParam(name, declared)
		}
		if _, set := fixed[name]; set {
			return nil, nil, fmt.Errorf("parameter %s cannot be both set and swept", name)
		}
		var values []string
		switch {
		case text == "all" && len(p.Options) > 0:
			values = p.Options
		case (p.Kind == "int" || p.Kind == "float") && strings.Contains(text, ":"):
			steps, err := numericRange(text, json.RawMessage(p.Default))
			if err != nil {
				return nil, nil, fmt.Errorf("parameter sweep %s: %w", name, err)
			}
			for _, v := range steps {
				values = append(values, roundDecimal(string(v)))
			}
		default:
			values = splitNonempty(text)
		}
		if len(values) == 0 {
			return nil, nil, fmt.Errorf("parameter sweep %s has no values", name)
		}
		seen := map[string]bool{}
		for _, v := range values {
			if err := p.check(v); err != nil {
				return nil, nil, fmt.Errorf("parameter sweep %s: %w", name, err)
			}
			if seen[v] {
				return nil, nil, fmt.Errorf("parameter sweep %s lists %s twice", name, v)
			}
			seen[v] = true
		}
		axes[name] = values
	}
	return fixed, axes, nil
}

// roundDecimal removes binary rounding noise such as 0.15000000000000002.
func roundDecimal(text string) string {
	x, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return text
	}
	return strconv.FormatFloat(math.Round(x*1e9)/1e9, 'f', -1, 64)
}

// scenarioSet lists every combination lazily, so a wide sweep cannot exhaust memory.
type scenarioSet struct {
	base        society.Settings
	stress      []stressTest
	settingKeys []string
	settings    map[string][]json.RawMessage
	fixed       map[string]string
	paramKeys   []string
	params      map[string][]string
}

func newScenarioSet(base society.Settings, stress []stressTest, settingKeys []string, settings map[string][]json.RawMessage, fixed map[string]string, params map[string][]string) scenarioSet {
	s := scenarioSet{base: base, stress: stress, settingKeys: settingKeys, settings: settings, fixed: fixed, params: params}
	for k := range params {
		s.paramKeys = append(s.paramKeys, k)
	}
	sort.Strings(s.paramKeys)
	return s
}

func (s scenarioSet) size() (int, error) {
	n := len(s.stress)
	grow := func(width int) error {
		if n > math.MaxInt/width {
			return fmt.Errorf("too many setting combinations")
		}
		n *= width
		return nil
	}
	for _, k := range s.settingKeys {
		if err := grow(len(s.settings[k])); err != nil {
			return 0, err
		}
	}
	for _, k := range s.paramKeys {
		if err := grow(len(s.params[k])); err != nil {
			return 0, err
		}
	}
	return n, nil
}

// at returns combination i; parameters vary fastest, then settings, then stress tests.
func (s scenarioSet) at(i int) (scenario, error) {
	out := scenario{Params: map[string]string{}, Settings: map[string]json.RawMessage{}}
	for k, v := range s.fixed {
		out.Params[k] = v
	}
	swept := map[string]string{}
	for j := len(s.paramKeys) - 1; j >= 0; j-- {
		k := s.paramKeys[j]
		out.Params[k] = s.params[k][i%len(s.params[k])]
		swept[k] = out.Params[k]
		i /= len(s.params[k])
	}
	settings := 1
	for _, k := range s.settingKeys {
		settings *= len(s.settings[k])
	}
	overrides := combinationAt(i%settings, s.settingKeys, s.settings)
	test := s.stress[i/settings]
	out.Stress, out.Opponents = test.Name, test.Opponents
	if test.Settings != nil {
		for k, v := range test.Settings(s.base) {
			raw, err := json.Marshal(v)
			if err != nil {
				return out, err
			}
			out.Settings[k] = raw
		}
	}
	for k, v := range overrides {
		out.Settings[k] = v // An explicit sweep wins over the stress test.
	}
	var parts []string
	if test.Name != "" {
		parts = append(parts, test.Name)
	}
	if label := scenarioLabel(overrides); label != "" {
		parts = append(parts, label)
	}
	if label := paramLabel(swept); label != "" {
		parts = append(parts, label)
	}
	out.Label = strings.Join(parts, ";")
	return out, nil
}

// seedsNeeded estimates how many worlds a paired comparison needs before a
// difference of this size, with this spread, would be significant at 95%.
// It returns 0 when no reasonable number (up to 1000) is enough.
func seedsNeeded(mean, sd float64) int {
	if math.IsNaN(mean) || math.IsNaN(sd) || mean == 0 {
		return 0
	}
	for n := 2; n <= 1000; n++ {
		if math.Abs(mean) > tCritical95(n-1)*sd/math.Sqrt(float64(n)) {
			return n
		}
	}
	return 0
}
