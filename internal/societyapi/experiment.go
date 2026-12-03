package handler

import (
	"errors"
	"fmt"
	"io"

	"selforg-garden/pkg/society"
)

// ImportExperimentStrategy compiles a coursework source bundle through the same
// importer as the group roster. The returned function attaches the real worker
// to the tested team in each experiment world and returns its cleanup function.
func ImportExperimentStrategy(input io.Reader) (func(*society.World) (func(), error), error) {
	result, err := ImportGroupBehaviour(input)
	if err != nil {
		return nil, err
	}
	strategy, ok := result.(map[string]string)
	if !ok {
		return nil, errors.New("the experiment runner requires a Go agent")
	}
	return func(world *society.World) (func(), error) {
		world.Teams[0].StrategyID = strategy["id"]
		world.Teams[0].Policy = "custom"
		run := &societyRun{World: world}
		if err := run.attachStrategies(); err != nil {
			run.closeWorkers()
			return nil, err
		}
		return run.closeWorkers, nil
	}, nil
}

// ImportExperimentTeams compiles several strategies for one world. Strategy i
// plays as world.Teams[i]; any further teams keep their built-in policies.
func ImportExperimentTeams(inputs []io.Reader) (func(*society.World) (func(), error), error) {
	ids := make([]string, len(inputs))
	for i, input := range inputs {
		result, err := ImportGroupBehaviour(input)
		if err != nil {
			return nil, fmt.Errorf("team %d: %w", i+1, err)
		}
		strategy, ok := result.(map[string]string)
		if !ok {
			return nil, fmt.Errorf("team %d: the league requires Go agents", i+1)
		}
		ids[i] = strategy["id"]
	}
	return func(world *society.World) (func(), error) {
		if len(world.Teams) < len(ids) {
			return nil, errors.New("the world has fewer teams than strategies")
		}
		for i, id := range ids {
			world.Teams[i].StrategyID = id
			world.Teams[i].Policy = "custom"
		}
		run := &societyRun{World: world}
		if err := run.attachStrategies(); err != nil {
			run.closeWorkers()
			return nil, err
		}
		return run.closeWorkers, nil
	}, nil
}
