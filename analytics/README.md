# FREDSuiteSOMAS

FREDSuiteSOMAS is the post-game analytics suite for SOMAS games: it reads a game's turn logs and produces a ranked report of every team and individual.

## Logs

Every game writes per-turn CSV logs to `analytics/logs/<game>/` (gitignored, newest 20 games kept; logging is off inside `go test`):

- `turns.csv`: one row per agent per in-game day (`turn,month,day,agent,plot,alive,food,mind,harvested,eaten,score,exclusions,error,body`). `body` is the body reserve: it falls when an agent eats less than a full meal and the agent is excluded at zero.
- `agents.csv`: who each agent is (`agent,team,team_name,policy,name`)
- `plots.csv`: one row per plot per day (`turn,month,day,plot,stock,capacity,residents,government,quota,blighted`)
- `events.csv`: the day's public actions that explain outcomes, such as quota breaches, sanctions, donations, gifts, blight, exclusions, rejected actions, proposals and votes (`turn,month,day,phase,kind,actor,plot,target,amount,message`). Routine harvest, eating and thinking receipts are left out because `turns.csv` has them.

Headless runs log with `go run ./cmd/society -turn-log analytics/logs/<name>`. Set `TURN_LOG_DIR` to log somewhere else, or `TURN_LOG_DIR=off` to turn logging off.

## Report

```sh
go run ./cmd/society -turn-log analytics/logs/my-game   # play a headless game
npm run analyse                           # newest game (same as node analytics/analyse.mjs)
node analytics/analyse.mjs                # newest game
node analytics/analyse.mjs analytics/logs/<game>
node analytics/analyse.mjs <game> --json  # also write data.json
```

This prints the standings and headline findings, and writes `analytics/logs/<game>/report/`. `plots.csv` and `events.csv` are optional; without them the plot and event views are left out.

| File                | Contents                                                                         |
| ------------------- | -------------------------------------------------------------------------------- |
| `leaderboard.html`  | The interactive FREDSuiteSOMAS report (see below)                                |
| `team_summary.csv`  | Final standings with detailed numbers per team                                   |
| `agent_summary.csv` | Every individual ranked by game score                                            |
| `team_daily.csv`    | Each team's rank, score, gain, momentum, rating, survival and resources each day |
| `monthly.csv`       | Each team's mean score per month and who won it                                  |
| `head_to_head.csv`  | Share of days each team out-gained each other team                               |
| `gift_flow.csv`     | Carrots given from each team to each team                                        |
| `plot_summary.csv`  | Each plot's stock, governance, blights, failures and main team                   |
| `event_counts.csv`  | How often each event kind happened                                               |

The report has six views:

- **Overview**: headline numbers, findings written from the data, key moments (lead changes, best days, blights, failures, mass exclusions), and a chart of every team over time with twelve measures. Click a day to see the standings, the leading or focused team's full numbers, that day's events and the top individuals.
- **Teams**: the full standings table, sparkline trends, a head-to-head matrix, food given between teams and each team's day grades.
- **Individuals**: every individual, filterable by team and name. Select one for their score against their team and the leader, monthly scores, plots used and their events.
- **Plots**: a heatmap of every plot by day (stock, capacity used, residents, quota, government, blight) and a per-plot summary.
- **Events**: counts of each event kind over the game and a searchable event log.
- **Months**: monthly scores and each team's margin over the field each month.

Teams are ranked by **score per individual**: the mean of each individual's game total (monthly scores added together), so teams of different sizes compare fairly.

Other measures:

- **Grades and accuracy**: each team's day gets a chess-style grade from its daily gain compared with the other teams that day: `!!` brilliant (best gain and took the lead), `!` great, `★` best, `✓` excellent/good, `?!` inaccuracy, `?` mistake, `??` blunder (at or near the worst gain). **Accuracy** is the average over the game of 100 × (1 − how far the team's gain fell between the day's best and worst).
- **Rating**: every day each pair of teams plays a duel on that day's gain, weighted by the margin, and ratings move Elo-style from 1200.
- **Head to head (H2H %)**: the share of team-pair days a team out-gained the other.
- **Momentum**: the average daily gain over the last 7 days.
- **Gini**: inequality of individual scores within a team, from 0 (equal) to 1.
- **Hungry days**: individual-days on which the body reserve fell.
- **Volatility**: the standard deviation of a team's daily gain.

The analysis lives in `analytics/core.mjs`, which has no Node dependencies, so it can also run in a browser. `analyse.mjs` is the command-line wrapper. `test/analytics.test.mjs` covers the calculations and, when Go is available, plays a short headless game and checks the report it produces.

Team colours follow a fixed order. Past three teams, colour alone can't keep every pair apart, so teams 4–6 are also drawn dashed and teams 7+ dotted, and lines carry their team's name at the right edge.

## Agent test bench report

The class agent tester (`experiments/agenttest`) writes its own `<name>-report.html` covering every seed of a run, with ratings, a replay, the same move grades and accuracy as this report, decision timing and an A/B comparison between agent versions. Pass `-turn-logs <folder>` to the tester to get these CSVs for each world as well. See [Agent experiments](../docs/AGENT_EXPERIMENTS.md).
