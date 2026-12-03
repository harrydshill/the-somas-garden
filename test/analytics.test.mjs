import test from "node:test";
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { analyse, csvTables, parseCSV, toCSV } from "../analytics/core.mjs";
import { goBinary } from "../scripts/go.mjs";

// Two teams of two over two months of two days. Scores are monthly running totals.
const agentsCSV = `agent,team,team_name,policy,name
0,0,Reds,greedy,Ann
1,0,Reds,greedy,Bea
2,1,Blues,kind,Cal
3,1,Blues,kind,Dot
`;
const row = (turn, month, day, agent, score, extra = {}) => {
  const r = {
    plot: agent % 2,
    alive: 1,
    food: 1,
    mind: 1,
    harvested: 2,
    eaten: 2,
    exclusions: 0,
    error: 0,
    body: 2,
    ...extra,
  };
  return [
    turn,
    month,
    day,
    agent,
    r.plot,
    r.alive,
    r.food,
    r.mind,
    r.harvested,
    r.eaten,
    score,
    r.exclusions,
    r.error,
    r.body,
  ].join(",");
};
const turnsCSV = [
  "turn,month,day,agent,plot,alive,food,mind,harvested,eaten,score,exclusions,error,body",
  row(1, 1, 1, 0, 4),
  row(1, 1, 1, 1, 4),
  row(1, 1, 1, 2, 1),
  row(1, 1, 1, 3, 1),
  row(2, 1, 2, 0, 8),
  row(2, 1, 2, 1, 6),
  row(2, 1, 2, 2, 2),
  row(2, 1, 2, 3, 2, { alive: 0, body: 0, exclusions: 1 }),
  // Month 2: scores reset, Blues overtake.
  row(3, 2, 1, 0, 1),
  row(3, 2, 1, 1, 1),
  row(3, 2, 1, 2, 9),
  row(3, 2, 1, 3, 9),
  row(4, 2, 2, 0, 2),
  row(4, 2, 2, 1, 2),
  row(4, 2, 2, 2, 20),
  row(4, 2, 2, 3, 20),
].join("\n");
const plotsCSV = `turn,month,day,plot,stock,capacity,residents,government,quota,blighted
1,1,1,0,10,20,2,1,3,0
1,1,1,1,0,20,2,0,,1
`;
const eventsCSV = `turn,month,day,phase,kind,actor,plot,target,amount,message
1,1,1,trade,donation,0,0,2,3,Gave 3 carrots
1,1,1,trade,received,2,0,0,3,Received 3 carrots
2,1,2,harvest,ration_breach,1,1,-1,2,"Harvest exceeded the agreed quota by 2"
2,1,2,close,excluded,3,1,-1,0,Body reserve reached zero
`;

test("analyse banks monthly scores and ranks teams by score per individual", () => {
  const D = analyse({ agentsCSV, turnsCSV, plotsCSV, eventsCSV, game: "t" });
  assert.equal(D.turns.length, 4);
  // Reds: (8+2, 6+2) -> mean 9. Blues: (2+20, 2+20) -> mean 22.
  assert.deepEqual(
    D.summary.map((r) => [r.team, r.score_per_individual]),
    [
      ["Blues", 22],
      ["Reds", 9],
    ],
  );
  assert.equal(D.totals.lead_changes, 1);
  assert.equal(D.monthly[0].winner, 0);
  assert.equal(D.monthly[1].winner, 1);
  assert.ok(D.moments.some((m) => m.type === "lead" && m.text === "Blues take the lead"));
});

test("analyse counts the fatal drop in body reserve as a hungry day", () => {
  const D = analyse({ agentsCSV, turnsCSV, game: "t" });
  const dot = D.individuals.find((r) => r.name === "Dot");
  assert.equal(dot.hungry_days, 1);
  assert.equal(D.totals.hungry_days, 1);
  assert.equal(D.hasEvents, false);
  assert.equal(D.hasPlots, false);
});

test("analyse attributes events, gifts and plots to teams", () => {
  const D = analyse({ agentsCSV, turnsCSV, plotsCSV, eventsCSV, game: "t" });
  const reds = D.summary.find((r) => r.team === "Reds");
  const blues = D.summary.find((r) => r.team === "Blues");
  assert.equal(reds.carrots_given, 3);
  assert.equal(blues.carrots_received, 3);
  assert.equal(reds.breaches, 1);
  assert.deepEqual(D.giftFlow, [
    [0, 3],
    [0, 0],
  ]);
  assert.equal(D.plotSummary[1].blights, 1);
  assert.equal(D.plotSummary[0].quota_days, 1);
  // Head to head is a share of days, so each pair adds up to one.
  assert.equal(D.h2h[0][1] + D.h2h[1][0], 1);
});

test("csv exports round-trip through the parser", () => {
  const D = analyse({ agentsCSV, turnsCSV, plotsCSV, eventsCSV, game: "t" });
  const tables = csvTables(D);
  for (const name of [
    "team_summary.csv",
    "agent_summary.csv",
    "team_daily.csv",
    "plot_summary.csv",
  ]) {
    assert.ok(tables[name].length, name);
    const back = parseCSV(toCSV(tables[name]));
    assert.equal(back.length, tables[name].length, name);
  }
  assert.equal(parseCSV('a,b\n"x, ""y""",2\n')[0].a, 'x, "y"');
});

test("a real headless game produces a report", { timeout: 300_000 }, (t) => {
  const go = goBinary();
  if (go === "go" && spawnSync("go", ["version"]).status !== 0)
    return t.skip("Go is not installed");
  const dir = mkdtempSync(join(tmpdir(), "fredsuite-"));
  try {
    const game = join(dir, "game");
    const sim = spawnSync(
      go,
      [
        "run",
        "./cmd/society",
        "-seed",
        "3",
        "-copies",
        "2",
        "-months",
        "2",
        "-days",
        "6",
        "-turn-log",
        game,
        "-output",
        join(dir, "out.json"),
      ],
      { encoding: "utf8" },
    );
    assert.equal(sim.status, 0, sim.stderr);
    const cli = spawnSync(process.execPath, ["analytics/analyse.mjs", game], {
      encoding: "utf8",
    });
    assert.equal(cli.status, 0, cli.stderr);
    assert.match(cli.stdout, /FREDSuiteSOMAS/);
    for (const f of [
      "leaderboard.html",
      "team_summary.csv",
      "agent_summary.csv",
      "team_daily.csv",
      "monthly.csv",
      "head_to_head.csv",
      "plot_summary.csv",
    ]) {
      assert.ok(existsSync(join(game, "report", f)), f);
    }
    const html = readFileSync(join(game, "report", "leaderboard.html"), "utf8");
    assert.ok(!html.includes("__DATA__"), "data was embedded");
    const embedded = html.match(
      /<script id="data" type="application\/json">([\s\S]*?)<\/script>/,
    );
    assert.ok(embedded, "data script tag");
    const data = JSON.parse(embedded[1]);
    assert.equal(data.product, "FREDSuiteSOMAS");
    assert.equal(data.turns.length, 12);
    const days = parseCSV(readFileSync(join(game, "turns.csv"), "utf8")).filter(
      (r) => r.agent === "0",
    ).length;
    assert.equal(days, 12);
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});
