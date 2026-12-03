package agenttest

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"selforg-garden/pkg/society"
)

// Attach connects a compiled strategy to a world and returns its closer.
type Attach func(*society.World) (func(), error)

// Strategy is a team's agent that the tester can compile with different
// parameter values. Parameters never reach the engine: they are written into
// the team's own source before it is compiled.
type Strategy interface {
	// Params lists the parameters the source declares.
	Params() []Param
	// Prepare compiles the strategy with the given values.
	Prepare(values map[string]string) (Attach, error)
}

// Param is one tunable value declared in a strategy's source with a comment:
//
//	shareMode   = "need" // lab:param options=need,rescue,top3
//	rescueTrust = 0.05   // lab:param min=0 max=0.5 step=0.05
//
// The declaration may be a const or var, alone or inside a block, and must
// keep the name, value and comment on one line.
type Param struct {
	Name    string   `json:"name"`
	Default string   `json:"default"`
	Kind    string   `json:"kind"` // string, int, float or bool
	Options []string `json:"options,omitempty"`
	Min     string   `json:"min,omitempty"`
	Max     string   `json:"max,omitempty"`
	Step    string   `json:"step,omitempty"`
	Help    string   `json:"help,omitempty"`
	File    string   `json:"file"`
}

var paramLine = regexp.MustCompile(`(?m)^(\s*(?:(?:var|const)\s+)?([A-Za-z_]\w*)(?:\s+[\w.]+)?\s*=\s*)([^/\n]+?)(\s*//\s*lab:param\b([^\n]*))$`)

// sourceFile is one file of a strategy bundle.
type sourceFile struct{ Name, Text string }

// bundle is the JSON the launcher sends: entry source plus helper files.
type bundle struct {
	Name   string      `json:"name"`
	Source string      `json:"source"`
	Files  [][2]string `json:"files,omitempty"`
}

func (b bundle) all() []sourceFile {
	out := []sourceFile{{"agent.go", b.Source}}
	for _, f := range b.Files {
		out = append(out, sourceFile{f[0], f[1]})
	}
	return out
}

func parseParams(files []sourceFile) ([]Param, error) {
	var out []Param
	seen := map[string]string{}
	for _, f := range files {
		for _, m := range paramLine.FindAllStringSubmatch(f.Text, -1) {
			p := Param{Name: m[2], Default: strings.TrimSpace(m[3]), File: f.Name}
			if prev, dup := seen[p.Name]; dup {
				return nil, fmt.Errorf("parameter %s is declared in both %s and %s", p.Name, prev, f.Name)
			}
			seen[p.Name] = f.Name
			switch {
			case strings.HasPrefix(p.Default, `"`):
				p.Kind = "string"
				text, err := strconv.Unquote(p.Default)
				if err != nil {
					return nil, fmt.Errorf("parameter %s: %w", p.Name, err)
				}
				p.Default = text
			case p.Default == "true" || p.Default == "false":
				p.Kind = "bool"
				p.Options = []string{"true", "false"}
			default:
				if _, err := strconv.Atoi(p.Default); err == nil {
					p.Kind = "int"
				} else if _, err := strconv.ParseFloat(p.Default, 64); err == nil {
					p.Kind = "float"
				} else {
					return nil, fmt.Errorf("parameter %s: default %q must be a plain string, number or bool", p.Name, p.Default)
				}
			}
			p.parseHints(m[5])
			if err := p.check(p.Default); err != nil {
				return nil, fmt.Errorf("parameter %s default: %w", p.Name, err)
			}
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (p *Param) parseHints(text string) {
	text = strings.TrimSpace(text)
	// Everything after "help=" is free text.
	if i := strings.Index(text, "help="); i >= 0 {
		p.Help = strings.TrimSpace(text[i+len("help="):])
		text = text[:i]
	}
	for _, field := range strings.Fields(text) {
		key, value, ok := strings.Cut(field, "=")
		if !ok {
			continue
		}
		switch key {
		case "options":
			p.Options = splitNonempty(value)
		case "min":
			p.Min = value
		case "max":
			p.Max = value
		case "step":
			p.Step = value
		}
	}
}

// check reports whether value is allowed for this parameter.
func (p Param) check(value string) error {
	switch p.Kind {
	case "bool":
		if value != "true" && value != "false" {
			return fmt.Errorf("%q is not true or false", value)
		}
		return nil
	case "string":
		if len(p.Options) > 0 && !contains(p.Options, value) {
			return fmt.Errorf("%q is not one of %s", value, strings.Join(p.Options, ", "))
		}
		return nil
	}
	if p.Kind == "int" {
		if _, err := strconv.Atoi(value); err != nil {
			return fmt.Errorf("%q is not a whole number", value)
		}
	}
	x, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return fmt.Errorf("%q is not a number", value)
	}
	if lo, err := strconv.ParseFloat(p.Min, 64); err == nil && x < lo {
		return fmt.Errorf("%s is below the minimum %s", value, p.Min)
	}
	if hi, err := strconv.ParseFloat(p.Max, 64); err == nil && x > hi {
		return fmt.Errorf("%s is above the maximum %s", value, p.Max)
	}
	return nil
}

// literal renders value as the Go literal this parameter needs.
func (p Param) literal(value string) string {
	if p.Kind == "string" {
		return strconv.Quote(value)
	}
	return value
}

// applyParams returns the files with the given parameter values written in.
func applyParams(files []sourceFile, params []Param, values map[string]string) ([]sourceFile, error) {
	known := map[string]Param{}
	for _, p := range params {
		known[p.Name] = p
	}
	for name, value := range values {
		p, ok := known[name]
		if !ok {
			return nil, unknownParam(name, params)
		}
		if err := p.check(value); err != nil {
			return nil, fmt.Errorf("parameter %s: %w", name, err)
		}
	}
	out := make([]sourceFile, len(files))
	for i, f := range files {
		out[i] = sourceFile{f.Name, paramLine.ReplaceAllStringFunc(f.Text, func(line string) string {
			m := paramLine.FindStringSubmatch(line)
			value, ok := values[m[2]]
			if !ok {
				return line
			}
			return m[1] + known[m[2]].literal(value) + m[4]
		})}
		if _, err := parser.ParseFile(token.NewFileSet(), f.Name, out[i].Text, parser.SkipObjectResolution); err != nil {
			return nil, fmt.Errorf("after applying parameters: %w", err)
		}
	}
	return out, nil
}

func unknownParam(name string, params []Param) error {
	if len(params) == 0 {
		return fmt.Errorf("strategy declares no parameters, so %q cannot be set; mark one with a // lab:param comment", name)
	}
	names := make([]string, len(params))
	for i, p := range params {
		names[i] = p.Name
	}
	return fmt.Errorf("unknown parameter %q; this strategy declares %s", name, strings.Join(names, ", "))
}

// SourceStrategy compiles a launcher bundle with different parameter values,
// keeping each compiled version for reuse.
type SourceStrategy struct {
	bundle   bundle
	params   []Param
	compile  func(io.Reader) (Attach, error)
	compiled map[string]Attach
}

// ReadStrategy parses the launcher's bundle. compile builds and imports it.
func ReadStrategy(input io.Reader, compile func(io.Reader) (Attach, error)) (*SourceStrategy, error) {
	data, err := io.ReadAll(input)
	if err != nil {
		return nil, err
	}
	var b bundle
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, fmt.Errorf("strategy bundle: %w", err)
	}
	params, err := parseParams(b.all())
	if err != nil {
		return nil, err
	}
	return &SourceStrategy{bundle: b, params: params, compile: compile, compiled: map[string]Attach{}}, nil
}

func (s *SourceStrategy) Params() []Param { return s.params }

func (s *SourceStrategy) Prepare(values map[string]string) (Attach, error) {
	key := paramLabel(values)
	if attach, ok := s.compiled[key]; ok {
		return attach, nil
	}
	files, err := applyParams(s.bundle.all(), s.params, values)
	if err != nil {
		return nil, err
	}
	b := s.bundle
	b.Source, b.Files = files[0].Text, nil
	for _, f := range files[1:] {
		b.Files = append(b.Files, [2]string{f.Name, f.Text})
	}
	data, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	attach, err := s.compile(strings.NewReader(string(data)))
	if err != nil {
		return nil, err
	}
	s.compiled[key] = attach
	return attach, nil
}

// fixedStrategy wraps an attach function that has no parameters.
type fixedStrategy Attach

func (f fixedStrategy) Params() []Param { return nil }

func (f fixedStrategy) Prepare(values map[string]string) (Attach, error) {
	if len(values) > 0 {
		return nil, errors.New("this strategy has no parameters to set")
	}
	return Attach(f), nil
}

func paramLabel(values map[string]string) string {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = k + "=" + values[k]
	}
	return strings.Join(parts, ";")
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}
