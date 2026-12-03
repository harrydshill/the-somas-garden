#!/usr/bin/env node
// FREDSuiteSOMAS: analyse and rank every team and individual from a game's turn logs.
//
//   node analytics/analyse.mjs                 # newest game in analytics/logs
//   node analytics/analyse.mjs <game-folder>   # a specific game
//   node analytics/analyse.mjs <game-folder> --out <folder>
//   node analytics/analyse.mjs --json          # also write data.json
//
// Reads agents.csv and turns.csv, plus plots.csv and events.csv when present
// (all written by analytics/turnlog), and writes into <game-folder>/report/:
//   leaderboard.html    the FREDSuiteSOMAS report: overview, teams, individuals, plots, events, months
//   team_summary.csv    final standings with detailed per-team numbers
//   agent_summary.csv   every individual ranked by game score
//   team_daily.csv      each team's numbers on every day
//   monthly.csv         each team's mean score per month
//   head_to_head.csv    share of days each team out-gained each other team
//   gift_flow.csv       carrots given from each team to each team
//   plot_summary.csv    each plot's stock, governance, blights and main team
//   event_counts.csv    how often each event kind happened
// A text summary is also printed to the terminal.

import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { PRODUCT, VERSION, analyse, csvTables, toCSV } from "./core.mjs";

const here = path.dirname(fileURLToPath(import.meta.url));
const logRoot =
  process.env.TURN_LOG_DIR && process.env.TURN_LOG_DIR !== "off"
    ? process.env.TURN_LOG_DIR
    : path.join(here, "logs");

// ---------- input ----------
const args = process.argv.slice(2);
let gameDir = null;
let outDir = null;
let json = false;
for (let i = 0; i < args.length; i++) {
  if (args[i] === "--out") outDir = args[++i];
  else if (args[i] === "--json") json = true;
  else if (args[i] === "-h" || args[i] === "--help") {
    const usage = fs
      .readFileSync(fileURLToPath(import.meta.url), "utf8")
      .split("\n")
      .slice(1, 22);
    console.log(usage.map((l) => l.replace(/^\/\/ ?/, "")).join("\n"));
    process.exit(0);
  } else gameDir = args[i];
}
gameDir ??= newestGame(logRoot);
if (!gameDir)
  fail(`No game logs found in ${logRoot}. Play a game first, or pass a game folder.`);
outDir ??= path.join(gameDir, "report");
for (const f of ["turns.csv", "agents.csv"]) {
  if (!fs.existsSync(path.join(gameDir, f))) fail(`${path.join(gameDir, f)} is missing.`);
}

const read = (f) => {
  const p = path.join(gameDir, f);
  return fs.existsSync(p) ? fs.readFileSync(p, "utf8") : "";
};

let D;
try {
  D = analyse({
    agentsCSV: read("agents.csv"),
    turnsCSV: read("turns.csv"),
    plotsCSV: read("plots.csv"),
    eventsCSV: read("events.csv"),
    game: path.basename(path.resolve(gameDir)),
  });
} catch (e) {
  fail(e.message);
}

// ---------- write ----------
fs.mkdirSync(outDir, { recursive: true });
for (const [name, rows] of Object.entries(csvTables(D))) {
  if (rows.length) fs.writeFileSync(path.join(outDir, name), toCSV(rows));
}
const template = fs.readFileSync(path.join(here, "leaderboard.html"), "utf8");
const payload = JSON.stringify(D).replace(/</g, "\\u003c");
// Formatters may move the placeholder onto its own line, so allow whitespace around it.
const slot = />\s*__DATA__\s*</;
if (!slot.test(template)) fail("analytics/leaderboard.html has no __DATA__ placeholder.");
fs.writeFileSync(
  path.join(outDir, "leaderboard.html"),
  template.replace(slot, () => `>${payload}<`),
);
if (json) fs.writeFileSync(path.join(outDir, "data.json"), JSON.stringify(D));

printReport();

function printReport() {
  const t = D.totals;
  const pad = (v, n) => String(v).padStart(n);
  console.log(`\n${PRODUCT} ${VERSION}`);
  console.log(
    `Game ${D.game}: ${D.teams.length} teams, ${t.individuals} individuals, ${t.days} days over ${t.months} month(s)\n`,
  );
  console.log(
    " #  Team             Score  Rating  Acc%  AvgRk  Led  Won  H2H%  Surv%  Gini  Breach",
  );
  console.log(" " + "-".repeat(86));
  for (const r of D.summary) {
    console.log(
      pad(r.rank, 2) +
        "  " +
        r.team.padEnd(14).slice(0, 14) +
        pad(r.score_per_individual, 8) +
        pad(r.rating, 8) +
        pad(r.accuracy_pct, 6) +
        pad(r.average_rank, 7) +
        pad(r.days_in_lead, 5) +
        pad(r.months_won, 5) +
        pad(r.h2h_pct, 6) +
        pad(r.survival_pct, 7) +
        pad(r.gini, 6) +
        pad(r.breaches, 8),
    );
  }
  console.log("\nFindings");
  for (const i of D.insights) console.log(`  - ${i.text}`);
  console.log("\nTop individuals");
  for (const r of D.individuals.slice(0, 5)) {
    console.log(
      `${pad(r.rank, 3)}. ${r.name.padEnd(18)} ${pad(r.score, 8)}  (${r.team})`,
    );
  }
  console.log(`\nReport written to ${path.resolve(outDir)}`);
  console.log(`Open ${path.resolve(outDir, "leaderboard.html")} in a browser.\n`);
}

function newestGame(root) {
  if (!fs.existsSync(root)) return null;
  let best = null;
  for (const d of fs.readdirSync(root, { withFileTypes: true })) {
    const file = path.join(root, d.name, "turns.csv");
    if (!d.isDirectory() || !fs.existsSync(file)) continue;
    const t = fs.statSync(file).mtimeMs;
    if (!best || t > best.t) best = { dir: path.join(root, d.name), t };
  }
  return best?.dir ?? null;
}
function fail(msg) {
  console.error(msg);
  process.exit(1);
}
