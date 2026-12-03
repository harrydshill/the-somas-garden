// Command agenttest runs coursework experiments. The Python launcher supplies
// the selected source bundle on stdin. The compiled strategy lives in a private
// temporary workspace for this invocation.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"selforg-garden/experiments/agenttest"
	handler "selforg-garden/internal/societyapi"
	"selforg-garden/pkg/society"
)

func main() {
	if err := run(os.Args[1:], os.Stdin); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
}

func run(args []string, input io.Reader) error {
	dir, err := os.MkdirTemp("", "somas-agenttest-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err := os.Setenv("SOCIETY_DATA_DIR", dir); err != nil {
		return err
	}

	data, err := io.ReadAll(input)
	if err != nil {
		return err
	}
	var league struct {
		Teams []json.RawMessage `json:"teams"`
	}
	if err := json.Unmarshal(data, &league); err == nil && len(league.Teams) > 0 {
		return runLeague(league.Teams, args)
	}

	// The source is read now so its declared parameters can be listed and
	// checked. It is compiled when a world first needs it, once per set of
	// parameter values; each world then starts a fresh strategy worker.
	strategy, err := agenttest.ReadStrategy(bytes.NewReader(data), func(source io.Reader) (agenttest.Attach, error) {
		attach, err := handler.ImportExperimentStrategy(source)
		return agenttest.Attach(attach), err
	})
	if err != nil {
		return err
	}
	return agenttest.RunStrategy(strategy, args)
}

// runLeague plays several submitted strategies in the same worlds.
func runLeague(teams []json.RawMessage, args []string) error {
	names := make([]string, len(teams))
	inputs := make([]io.Reader, len(teams))
	for i, team := range teams {
		var header struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(team, &header); err != nil {
			return fmt.Errorf("team %d: %w", i+1, err)
		}
		names[i], inputs[i] = header.Name, bytes.NewReader(team)
	}
	var attach agenttest.Attach
	return agenttest.RunLeague(names, func(world *society.World) (func(), error) {
		if attach == nil {
			compiled, err := handler.ImportExperimentTeams(inputs)
			if err != nil {
				return nil, err
			}
			attach = compiled
		}
		return attach(world)
	}, args)
}
