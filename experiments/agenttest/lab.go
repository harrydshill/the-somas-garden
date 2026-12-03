package agenttest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
)

// The functions here let a front end such as cmd/lab prepare and show runs.

const maxSourceBytes = 64 * 1024 // The importer's limit for one strategy.

// Source is a strategy folder ready to run.
type Source struct {
	Bundle  []byte  // what the tester reads on stdin
	Version string  // changes whenever the source does
	Params  []Param // declared with // lab:param
}

// ReadSource bundles a strategy folder: agent.go and its Go helpers.
func ReadSource(dir, name string) (*Source, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)
	b := bundle{Name: name}
	found, total := false, 0
	hash := sha256.New()
	for _, path := range paths {
		info, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a regular file", filepath.Base(path))
		}
		if total += int(info.Size()); info.Size() > maxSourceBytes || total > maxSourceBytes {
			return nil, fmt.Errorf("agent sources exceed 64 KiB combined")
		}
		text, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(hash, "%s\x00%d\x00%s", filepath.Base(path), len(text), text)
		if filepath.Base(path) == "agent.go" {
			b.Source, found = string(text), true
		} else {
			b.Files = append(b.Files, [2]string{filepath.Base(path), string(text)})
		}
	}
	if !found {
		return nil, fmt.Errorf("no agent.go in %s", dir)
	}
	params, err := parseParams(b.all())
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	return &Source{Bundle: data, Version: hex.EncodeToString(hash.Sum(nil))[:8], Params: params}, nil
}

// LeagueBundle joins several sources into the input for a league run.
func LeagueBundle(sources []*Source) ([]byte, error) {
	teams := make([]json.RawMessage, len(sources))
	for i, s := range sources {
		teams[i] = s.Bundle
	}
	return json.Marshal(map[string]any{"teams": teams})
}

// RenderReport writes the HTML for saved report data, optionally compared with
// an earlier run's data.
func RenderReport(w io.Writer, path, comparePath string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var d reportData
	if err := json.Unmarshal(b, &d); err != nil {
		return err
	}
	if comparePath != "" {
		if d.Baseline, err = loadBaseline(comparePath); err != nil {
			return err
		}
	}
	return writeReport(w, &d)
}

// Outcome is one scenario's headline result.
type Outcome struct {
	Label   string   `json:"label"`
	Team    string   `json:"team"` // tested agent, or the league's leader
	Mean    float64  `json:"mean"`
	CI95    *float64 `json:"ci95"`
	Rank    int      `json:"rank"`
	Teams   int      `json:"teams"`
	Alive   float64  `json:"alive"`
	Skipped int      `json:"skipped"`
	Verdict string   `json:"verdict"`
}

// Outcomes reads the headline results from saved report data.
func Outcomes(path string) ([]Outcome, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var d reportData
	if err := json.Unmarshal(b, &d); err != nil {
		return nil, err
	}
	var out []Outcome
	for _, s := range d.Scenarios {
		for _, r := range s.Results {
			if !r.Tested && !(d.League && r.Rank == 1) {
				continue
			}
			o := Outcome{Label: s.Label, Team: r.Team, Mean: r.Mean, CI95: r.CI95, Rank: r.Rank, Teams: len(s.Results), Alive: r.Alive, Verdict: s.Verdict}
			for _, w := range s.Worlds {
				for _, n := range w.Skips {
					o.Skipped += n
				}
			}
			out = append(out, o)
			break
		}
	}
	return out, nil
}

// ReportImage returns one of the report's embedded images.
func ReportImage(name string) ([]byte, error) {
	return reportFiles.ReadFile("report/assets/" + filepath.Base(name) + ".webp")
}
