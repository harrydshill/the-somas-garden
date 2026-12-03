# Agent experiments

Run a Go coursework agent against built-in teams on your machine. The runner uses the game's strategy validator and worker, including its per-decision time limit. From the repository root, with Python 3 and Go installed, try a short match.

```sh
python3 experiments/agenttest/run.py --strategy-dir teams/group-4 -- \
  -agent-name Dialists -opponents sunchaser,envoy -seed 42 \
  -agent-copies 2 -opponent-copies 2 -plots 2 -days 3 -months 2
```

`--strategy-dir` selects the directory's `agent.go` and its Go helpers. To select individual files, use `--agent-file path/to/agent.go` and repeat `--agent-file` for each helper. Each individual has its own private memory.

## Compare settings and seeds

```sh
python3 experiments/agenttest/run.py --strategy-dir teams/group-4 -- \
  -config experiments/agenttest/example.json -seeds 3 \
  -set dailyFood=3 -sweep startingStock=0.4:1.0:0.2 \
  -sweep 'weatherRates=[12,8,4];[8,4,2]'
```

Each combination runs the same sequence of seeds beginning at `-seed`. CLI flags override the [example configuration](../experiments/agenttest/example.json). Use JSON setting names from [Settings](../pkg/society/types.go). Separate scalar alternatives with commas and array alternatives with semicolons. Numeric ranges use `start:stop[:step]`, include the end when the steps reach it, and allow up to 1,000 values. Use `-agent-copies` for the tested team and `-opponent-copies` for every opponent. The world's default `copies` field follows the latter.

## Read the CSV

Each row represents one team in one completed world. Columns include the seed, team size and settings actually used by the engine. The `scenario` column records the requested sweep values.

| Column                      | Measurement                                                                                                                                             |
| --------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `mean_score`                | Average of the team's recorded monthly mean scores. Each monthly mean includes every original team member, including individuals excluded that month.   |
| `exclusions`                | Total team exclusions across all months. The same individual can be excluded again after a monthly reset.                                               |
| `alive`, `alive_fraction`   | Team members still active at the **end of the final month**, as a count and a fraction of the original team size.                                       |
| `stored_food`               | Carrots held by the team at the end of the final month.                                                                                                 |
| `field_food`, `governments` | Carrots on fields and plots with a government at the end of the final month, across the **whole world**. The values repeat for each team in that world. |
| `timeouts`                  | Decisions skipped for exceeding the time limit (only counted with `-allow-timeouts`).                                                                   |

The default file is `.local/agent-experiments/<agent>/results.csv`. Choose another path with `-output path.csv`. A successful run replaces that file after all worlds finish. A failed run leaves any earlier file in place. Pass `-output -` to stream completed worlds to stdout as they finish.

## Results table and summary CSV

When the run finishes, the tester prints a results table for each setting combination: mean score with a 95% Student t interval, spread, average rank, first places, survival, exclusions, stored food and how often the tested agent beat each team. The closing verdict compares the tested agent with its nearest rival **seed by seed** (a paired t-test), which detects real differences that overlapping confidence intervals would hide. The same table is saved as `<name>-summary.csv` beside the results; its `agent_minus_team` and `agent_minus_team_ci95` columns hold the paired difference for every opponent.

A decision that exceeds the time limit normally stops the run. Pass `-allow-timeouts` to let the engine skip that phase, as a hosted match would, and count it instead. Many skipped decisions usually mean the machine is busy: close other simulations and run again.

## HTML report

Every run also writes `<name>-report.html`: one self-contained file (data and images inlined) that opens offline in any browser.

- **Results table** with the verdict, as printed in the terminal.
- **Rating over the run.** Each team starts at 1200. Every day each pair of teams plays a duel on that day's score gain, scaled by the margin, and each world ends with a game on final score. Ratings carry across worlds. Press play or drag the slider to replay the run; the leaderboard, game review and head-to-head follow the chosen day.
- **Game review.** Each team-day is graded with the same rules as `analytics/analyse.mjs` (brilliant to blunder), with accuracy, totals of breaches, sanctions, carrots given, hungry agent-days, blight exposure and deaths, and key moments with their causes.
- **Head to head** against each opponent, **decision speed** per phase against the time budget, and a card per world.
- **Seeds to confirm** estimates how many worlds a gap of the observed size and spread needs to become significant.
- **Plot health** charts every field's stock and blight, and the **day inspector** lists what happened on each plot on the chosen day. Click a key moment to go to its day.
- **Where the score comes from** splits each team's score into meals before month end, month-end eating and thinking. The parts add up exactly.
- **What each team did** counts harvests, votes, proposals, sanctions, gifts, starvation and plot failures.
- A warning banner when decisions were skipped for the time limit.

Pass `-report=false` to skip the report. The data behind it is saved as `<name>-report.json`.

### Compare two versions

Run the old version first, then pass its JSON to the new run:

```sh
python3 experiments/agenttest/run.py --strategy-dir teams/group-4 -- -agent-name Old -seeds 12 -output .local/old/results.csv
python3 experiments/agenttest/run.py --strategy-dir path/to/new -- -agent-name New -seeds 12 \
  -compare .local/old/results-report.json -output .local/new/results.csv
```

The new report gains a comparison panel: score difference per world, paired by seed, with its 95% interval and a significance verdict, plus changes in average place and survival. Use the same seeds and settings for both runs.

### Per-day logs

`-turn-logs <folder>` also writes the `analytics/turnlog` CSVs (`agents.csv`, `turns.csv`, `plots.csv`, `events.csv`) for every world into `<folder>/settingNN-seedS/`. They work with `node analytics/analyse.mjs <folder>/settingNN-seedS`.

## Strategy Lab

```sh
go run ./cmd/lab                                  # http://127.0.0.1:8810
go run ./cmd/lab -dir path/to/another/strategy    # list more folders (repeatable)
```

The Lab is a local page over this tester. Choose or upload a strategy, change its settings, opponents and conditions, and run it. Runs wait in a queue and play one at a time, so they cannot slow each other past the decision limit. Past runs, uploads and reports stay in `.local/lab`. **Runs** compares any two, **Versions** charts a strategy's score under identical conditions, and **League** plays several teams together and can replay when their source changes on this computer. The Lab listens on this computer only and refuses requests from other sites, because it compiles and runs the strategies it is given.

## Strategy parameters

Mark a constant or variable to make it adjustable, keeping the declaration on one line:

```go
const (
	shareMode   = "need" // lab:param options=need,top3 help=who receives surplus
	rescueTrust = 0.05   // lab:param min=0 max=0.5
)
```

`-param rescueTrust=0.1` sets a value and `-param-sweep shareMode=all -param-sweep rescueTrust=0:0.2:0.05` tries every combination. A configuration file can use `agentParameters`. The tester writes values into its own copy of the source before compiling, so the folder and the game do not change. Sweeps add a **Best settings** heatmap to the report. The best of many cells is partly luck; confirm it on new seeds.

## Stress tests

`-stress all`, or a list such as `-stress normal,heavy-blight`, runs the strategy under several conditions: `normal`, `heavy-blight`, `scarcity`, `slow-growth`, `crowding` and `greedy-opponents`. An explicit `-sweep` of the same setting takes precedence.

## Retries

With `-allow-timeouts`, a world in which decisions were skipped is replayed from the same seed (`-retries`, default 1) and the attempt with the fewest skips is kept. Scores play no part in the choice.

## League

```sh
python3 experiments/agenttest/run.py --league teams/group-4 teams/group-5 -- -seeds 12
```

Every folder plays in the same worlds. Built-in teams join only if named with `-opponents`.
