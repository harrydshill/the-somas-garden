// FREDSuiteSOMAS analysis core.
//
// Pure functions with no Node APIs, so the same code runs in the CLI
// (analytics/analyse.mjs) and in a browser. analyse() takes the text of a
// game's turn logs (written by analytics/turnlog) and returns one data object
// that the report template renders and the CLI turns into CSVs.
//
//   agents.csv  required   agent,team,team_name,policy,name
//   turns.csv   required   turn,month,day,agent,plot,alive,food,mind,harvested,eaten,score,exclusions,error,body
//   plots.csv   optional   turn,month,day,plot,stock,capacity,residents,government,quota,blighted
//   events.csv  optional   turn,month,day,phase,kind,actor,plot,target,amount,message

export const PRODUCT = "FREDSuiteSOMAS";
export const VERSION = "2.0";

export const CLASSES = [
  "brilliant",
  "great",
  "best",
  "excellent",
  "good",
  "book",
  "inaccuracy",
  "mistake",
  "blunder",
];

// Event kinds grouped by what they mean for a team.
const REJECTED = new Set([
  "rejected",
  "proposal_rejected",
  "vote_rejected",
  "order_rejected",
]);
const GIVING = new Set(["gift", "donation"]);
// Frequent bookkeeping events: counted, but left out of a long event log.
const NOISY = new Set([
  "harvest_ranking",
  "harvest_order",
  "growth",
  "placement",
  "pledge",
  "funding",
]);
const LOG_LIMIT = 25000;
const MOMENTUM_DAYS = 7;
const RATING_START = 1200;

export function parseCSV(text) {
  if (!text) return [];
  if (text.charCodeAt(0) === 0xfeff) text = text.slice(1);
  const rows = [];
  let row = [];
  let field = "";
  let quoted = false;
  for (let i = 0; i < text.length; i++) {
    const c = text[i];
    if (quoted) {
      if (c === '"') {
        if (text[i + 1] === '"') {
          field += '"';
          i++;
        } else quoted = false;
      } else field += c;
    } else if (c === '"') quoted = true;
    else if (c === ",") {
      row.push(field);
      field = "";
    } else if (c === "\n" || c === "\r") {
      if (c === "\r" && text[i + 1] === "\n") i++;
      row.push(field);
      field = "";
      if (row.length > 1 || row[0] !== "") rows.push(row);
      row = [];
    } else field += c;
  }
  if (field !== "" || row.length) {
    row.push(field);
    rows.push(row);
  }
  if (!rows.length) return [];
  const [header, ...body] = rows;
  return body.map((r) => Object.fromEntries(header.map((h, i) => [h, r[i] ?? ""])));
}

export function analyse({
  agentsCSV,
  turnsCSV,
  plotsCSV = "",
  eventsCSV = "",
  game = "game",
}) {
  // ---------- agents and teams ----------
  const agents = [];
  for (const r of parseCSV(agentsCSV)) {
    agents[+r.agent] = {
      id: +r.agent,
      team: +r.team,
      teamName: r.team_name,
      policy: r.policy,
      name: r.name || `Agent ${r.agent}`,
    };
  }
  const teamMap = new Map();
  for (const a of agents) {
    if (!a) continue;
    if (!teamMap.has(a.team)) {
      teamMap.set(a.team, {
        id: a.team,
        name: a.teamName || `Team ${a.team + 1}`,
        policy: a.policy,
        members: [],
      });
    }
    teamMap.get(a.team).members.push(a.id);
  }
  const teams = [...teamMap.values()].sort((a, b) => a.id - b.id);
  if (!teams.length) throw new Error("agents.csv has no agents.");
  const teamIndex = new Map(teams.map((t, i) => [t.id, i]));
  const T = teams.length;
  const teamOf = (id) => (agents[id] ? teamIndex.get(agents[id].team) : -1);

  // ---------- turns ----------
  // Later rows win, so a day logged twice after a server restart counts once.
  const byTurn = new Map();
  for (const r of parseCSV(turnsCSV)) {
    const turn = +r.turn;
    if (!byTurn.has(turn))
      byTurn.set(turn, { month: +r.month, day: +r.day, rows: new Map() });
    byTurn.get(turn).rows.set(+r.agent, {
      plot: +r.plot,
      alive: r.alive === "1",
      food: +r.food,
      mind: +r.mind,
      harvested: +r.harvested,
      eaten: +r.eaten,
      score: +r.score,
      exclusions: +r.exclusions,
      error: r.error === "1",
      body: r.body === undefined || r.body === "" ? NaN : +r.body,
    });
  }
  const turnKeys = [...byTurn.keys()].sort((a, b) => a - b);
  if (!turnKeys.length) throw new Error("turns.csv has no rows yet.");
  const N = turnKeys.length;
  const turnPos = new Map(turnKeys.map((k, i) => [k, i]));
  const hasBody = [...byTurn.values()].some((t) =>
    [...t.rows.values()].some((r) => !isNaN(r.body)),
  );

  // ---------- events (bucketed by day so the turn loop can use them) ----------
  const evRows = parseCSV(eventsCSV)
    .map((r) => ({
      i: turnPos.get(+r.turn),
      phase: r.phase,
      kind: r.kind,
      actor: r.actor === "" ? -1 : +r.actor,
      plot: r.plot === "" ? -1 : +r.plot,
      target: r.target === "" ? -1 : +r.target,
      amount: +r.amount || 0,
      message: r.message,
    }))
    .filter((e) => e.i !== undefined && e.kind);
  const eventsByDay = Array.from({ length: N }, () => []);
  for (const e of evRows) eventsByDay[e.i].push(e);

  // ---------- per-agent running state ----------
  const blankAgent = () => ({
    month: null,
    monthScore: 0,
    monthExcl: 0,
    banked: 0,
    cum: 0,
    gain: 0,
    excl: 0,
    months: {},
    harvested: 0,
    eaten: 0,
    aliveDays: 0,
    errorDays: 0,
    mindSum: 0,
    foodSum: 0,
    bodySum: 0,
    bodyDays: 0,
    minBody: Infinity,
    prevBody: NaN,
    prevAlive: false,
    hungryDays: 0,
    days: 0,
    alive: true,
    bestDay: -Infinity,
    worstDay: Infinity,
    plots: new Set(),
    lastPlot: null,
    moves: 0,
    breaches: 0,
    breachCarrots: 0,
    sanctions: 0,
    given: 0,
    received: 0,
    rejected: 0,
    proposals: 0,
    excludedEvents: 0,
  });
  const st = agents.map(() => blankAgent());
  const closeMonth = (s) => {
    if (s.month === null) return;
    s.banked += s.monthScore;
    s.excl += s.monthExcl;
    s.months[s.month] = s.monthScore;
  };

  const make = () => teams.map(() => new Array(N).fill(0));
  const SERIES = [
    "mean",
    "gain",
    "momentum",
    "rating",
    "alive",
    "lead",
    "rank",
    "food",
    "mind",
    "body",
    "hungry",
    "harvested",
    "eaten",
    "errors",
    "breaches",
    "sanctions",
    "given",
    "received",
    "rejected",
  ];
  const S = Object.fromEntries(SERIES.map((k) => [k, make()]));
  const cls = make();
  const best = make(); // [team][turn] = [agentId, cum]
  const top = []; // [turn] = [[agentId, cum, gain], ...]
  const turns = [];
  const accuracy = teams.map(() => 0);
  const rating = teams.map(() => RATING_START);
  const h2hWins = teams.map(() => new Array(T).fill(0));
  const giftFlow = teams.map(() => new Array(T).fill(0)); // [from][to] carrots
  const cumSeries = agents.map((a) => (a ? new Array(N).fill(0) : null));
  const plotSeries = agents.map((a) => (a ? new Array(N).fill(-1) : null));
  const kindCount = new Map(); // kind -> number[N]
  const leadChanges = [];

  turnKeys.forEach((key, i) => {
    const { month, day, rows } = byTurn.get(key);
    turns.push({ t: key, m: month, d: day });
    const sums = teams.map(() => ({
      cum: 0,
      gain: 0,
      alive: 0,
      food: 0,
      mind: 0,
      body: 0,
      bodyN: 0,
      hungry: 0,
      harvested: 0,
      eaten: 0,
      errors: 0,
      best: null,
    }));
    const everyone = [];
    for (const a of agents) {
      if (!a) continue;
      const s = st[a.id];
      const r = rows.get(a.id);
      const x = sums[teamIndex.get(a.team)];
      if (r) {
        if (s.month !== month) {
          closeMonth(s);
          s.month = month;
          s.monthScore = 0;
          s.monthExcl = 0;
        }
        s.gain = r.score - s.monthScore;
        s.monthScore = r.score;
        s.monthExcl = r.exclusions;
        s.cum = s.banked + r.score;
        s.harvested += r.harvested;
        s.eaten += r.eaten;
        s.aliveDays += r.alive ? 1 : 0;
        s.errorDays += r.error ? 1 : 0;
        s.mindSum += r.mind;
        s.foodSum += r.food;
        s.days++;
        s.alive = r.alive;
        s.bestDay = Math.max(s.bestDay, s.gain);
        s.worstDay = Math.min(s.worstDay, s.gain);
        if (r.plot >= 0) {
          s.plots.add(r.plot);
          if (s.lastPlot !== null && s.lastPlot !== r.plot) s.moves++;
          s.lastPlot = r.plot;
        }
        let hungry = false;
        if (!isNaN(r.body)) {
          s.bodySum += r.body;
          s.bodyDays++;
          s.minBody = Math.min(s.minBody, r.body);
          // A falling reserve is hunger, including the drop to zero that excludes the agent.
          hungry = s.prevAlive && !isNaN(s.prevBody) && r.body < s.prevBody - 1e-9;
          s.prevBody = r.body;
          x.body += r.body;
          x.bodyN++;
        }
        s.prevAlive = r.alive;
        if (hungry) s.hungryDays++;
        x.hungry += hungry ? 1 : 0;
        x.alive += r.alive ? 1 : 0;
        x.food += r.food;
        x.mind += r.mind;
        x.harvested += r.harvested;
        x.eaten += r.eaten;
        x.errors += r.error ? 1 : 0;
        plotSeries[a.id][i] = r.plot;
      } else s.gain = 0;
      x.cum += s.cum;
      x.gain += s.gain;
      if (!x.best || s.cum > x.best[1]) x.best = [a.id, round(s.cum)];
      cumSeries[a.id][i] = round(s.cum, 1);
      everyone.push([a.id, round(s.cum), round(s.gain)]);
    }
    everyone.sort((a, b) => b[1] - a[1] || a[0] - b[0]);
    top.push(everyone.slice(0, 8));

    teams.forEach((t, k) => {
      const n = t.members.length;
      const x = sums[k];
      S.mean[k][i] = x.cum / n;
      S.gain[k][i] = x.gain / n;
      S.alive[k][i] = (100 * x.alive) / n;
      S.food[k][i] = x.food / n;
      S.mind[k][i] = x.mind / n;
      S.body[k][i] = x.bodyN ? x.body / x.bodyN : 0;
      S.hungry[k][i] = x.hungry;
      S.harvested[k][i] = x.harvested / n;
      S.eaten[k][i] = x.eaten / n;
      S.errors[k][i] = x.errors;
      best[k][i] = x.best;
      const from = Math.max(0, i - MOMENTUM_DAYS + 1);
      let m = 0;
      for (let j = from; j <= i; j++) m += S.gain[k][j];
      S.momentum[k][i] = m / (i - from + 1);
    });
    const field = S.mean.reduce((a, s) => a + s[i], 0) / T;
    const order = teams
      .map((_, k) => k)
      .sort((a, b) => S.mean[b][i] - S.mean[a][i] || a - b);
    order.forEach((k, r) => {
      S.rank[k][i] = r + 1;
      S.lead[k][i] = S.mean[k][i] - field;
    });
    if (i > 0 && order[0] !== S.rank.findIndex((r) => r[i - 1] === 1)) {
      leadChanges.push({ i, k: order[0] });
    }

    // chess.com-style move quality: each team's daily gain against the best and worst team that day.
    const gains = teams.map((_, k) => S.gain[k][i]);
    const hi = Math.max(...gains);
    const lo = Math.min(...gains);
    const spread = hi - lo;
    const second = [...gains].sort((a, b) => b - a)[1] ?? hi;
    teams.forEach((t, k) => {
      const loss = spread < 1e-9 ? 0 : (hi - gains[k]) / spread;
      let c;
      if (spread < 1e-9) c = "book";
      else if (loss === 0) {
        const tookLead = S.rank[k][i] === 1 && i > 0 && S.rank[k][i - 1] !== 1;
        c = tookLead ? "brilliant" : (hi - second) / spread >= 0.5 ? "great" : "best";
      } else if (loss < 0.15) c = "excellent";
      else if (loss < 0.35) c = "good";
      else if (loss < 0.6) c = "inaccuracy";
      else if (loss < 0.85) c = "mistake";
      else c = "blunder";
      cls[k][i] = CLASSES.indexOf(c);
      accuracy[k] += 1 - loss;
    });

    // Head-to-head and rating: every pair of teams plays a duel on the day's gain.
    if (spread > 1e-9 && T > 1) {
      const K = 32 / (T - 1);
      const delta = new Array(T).fill(0);
      for (let a = 0; a < T; a++) {
        for (let b = a + 1; b < T; b++) {
          const sa = gains[a] > gains[b] ? 1 : gains[a] < gains[b] ? 0 : 0.5;
          h2hWins[a][b] += sa;
          h2hWins[b][a] += 1 - sa;
          const ea = 1 / (1 + 10 ** ((rating[b] - rating[a]) / 400));
          const weight = 0.5 + (0.5 * Math.abs(gains[a] - gains[b])) / spread;
          delta[a] += K * weight * (sa - ea);
          delta[b] -= K * weight * (sa - ea);
        }
      }
      delta.forEach((d, k) => (rating[k] += d));
    } else {
      for (let a = 0; a < T; a++)
        for (let b = 0; b < T; b++) if (a !== b) h2hWins[a][b] += 0.5;
    }
    teams.forEach((_, k) => (S.rating[k][i] = rating[k]));

    // Events of the day.
    for (const e of eventsByDay[i]) {
      if (!kindCount.has(e.kind)) kindCount.set(e.kind, new Array(N).fill(0));
      kindCount.get(e.kind)[i]++;
      const k = teamOf(e.actor);
      const s = e.actor >= 0 ? st[e.actor] : null;
      if (e.kind === "ration_breach") {
        if (s) (s.breaches++, (s.breachCarrots += e.amount));
        if (k >= 0) S.breaches[k][i]++;
      } else if (e.kind === "sanction_applied") {
        if (s) s.sanctions++;
        if (k >= 0) S.sanctions[k][i]++;
      } else if (GIVING.has(e.kind)) {
        if (s) s.given += e.amount;
        if (k >= 0) S.given[k][i] += e.amount;
        const to = teamOf(e.target);
        if (k >= 0 && to >= 0) giftFlow[k][to] += e.amount;
      } else if (e.kind === "received") {
        if (s) s.received += e.amount;
        if (k >= 0) S.received[k][i] += e.amount;
      } else if (REJECTED.has(e.kind)) {
        if (s) s.rejected++;
        if (k >= 0) S.rejected[k][i]++;
      } else if (e.kind === "proposal") {
        if (s) s.proposals++;
      } else if (e.kind === "excluded") {
        if (s) s.excludedEvents++;
      }
    }
  });
  for (const s of st) closeMonth(s);

  // ---------- summaries ----------
  const months = [...new Set(turns.map((t) => t.m))];
  const last = N - 1;
  const finalOrder = teams
    .map((_, k) => k)
    .sort((a, b) => S.rank[a][last] - S.rank[b][last]);
  const sumOf = (k, key) => S[key][k].reduce((a, v) => a + v, 0);

  const monthly = months.map((m) => {
    const means = teams.map(
      (t) =>
        t.members.reduce((a, id) => a + (st[id].months[m] ?? 0), 0) / t.members.length,
    );
    return { month: m, means, winner: means.indexOf(Math.max(...means)) };
  });

  const teamSummary = finalOrder.map((k, place) => {
    const t = teams[k];
    const scores = t.members.map((id) => st[id].cum).sort((a, b) => a - b);
    const mean = avg(scores);
    const bestId = t.members.reduce(
      (a, id) => (st[id].cum > st[a].cum ? id : a),
      t.members[0],
    );
    const worstId = t.members.reduce(
      (a, id) => (st[id].cum < st[a].cum ? id : a),
      t.members[0],
    );
    const days = t.members.reduce((a, id) => a + st[id].days, 0) || 1;
    const bodyDays = t.members.reduce((a, id) => a + st[id].bodyDays, 0);
    const harvested = t.members.reduce((a, id) => a + st[id].harvested, 0);
    const eaten = t.members.reduce((a, id) => a + st[id].eaten, 0);
    const counts = Object.fromEntries(CLASSES.map((c) => [c, 0]));
    cls[k].forEach((c) => counts[CLASSES[c]]++);
    const gains = S.gain[k];
    const gMean = avg(gains);
    let streak = 0;
    let longest = 0;
    for (const r of S.rank[k]) {
      streak = r === 1 ? streak + 1 : 0;
      longest = Math.max(longest, streak);
    }
    const settle = Math.min(N - 1, Math.floor(N * 0.05));
    const lowestRank = Math.max(...S.rank[k].slice(settle));
    return {
      rank: place + 1,
      team: t.name,
      policy: t.policy,
      individuals: t.members.length,
      score_per_individual: round(mean),
      total_score: round(scores.reduce((a, v) => a + v, 0)),
      median: round(median(scores)),
      stdev: round(Math.sqrt(avg(scores.map((v) => (v - mean) ** 2)))),
      gini: round(gini(scores), 3),
      best_individual: agents[bestId].name,
      best_score: round(st[bestId].cum),
      worst_individual: agents[worstId].name,
      worst_score: round(st[worstId].cum),
      rating: Math.round(rating[k]),
      peak_rating: Math.round(Math.max(...S.rating[k])),
      accuracy_pct: round((100 * accuracy[k]) / N, 1),
      average_rank: round(avg(S.rank[k]), 2),
      best_rank: Math.min(...S.rank[k]),
      lowest_rank: lowestRank,
      comeback: lowestRank - (place + 1),
      days_in_lead: S.rank[k].filter((r) => r === 1).length,
      longest_lead: longest,
      months_won: monthly.filter((m) => m.winner === k).length,
      h2h_pct:
        T > 1
          ? round((100 * h2hWins[k].reduce((a, v) => a + v, 0)) / (N * (T - 1)), 1)
          : 100,
      volatility: round(Math.sqrt(avg(gains.map((v) => (v - gMean) ** 2))), 3),
      survival_pct: round(
        (100 * t.members.reduce((a, id) => a + st[id].aliveDays, 0)) / days,
        1,
      ),
      final_alive_pct: round(S.alive[k][last], 1),
      exclusions: t.members.reduce((a, id) => a + st[id].excl, 0),
      hungry_days: sumOf(k, "hungry"),
      avg_body: bodyDays
        ? round(t.members.reduce((a, id) => a + st[id].bodySum, 0) / bodyDays)
        : null,
      harvested_per_day: round(harvested / days),
      eaten_per_day: round(eaten / days),
      eaten_per_harvested: harvested ? round(eaten / harvested) : 0,
      avg_food_store: round(t.members.reduce((a, id) => a + st[id].foodSum, 0) / days),
      avg_mind: round(t.members.reduce((a, id) => a + st[id].mindSum, 0) / days),
      breaches: sumOf(k, "breaches"),
      sanctions: sumOf(k, "sanctions"),
      carrots_given: round(sumOf(k, "given")),
      carrots_received: round(sumOf(k, "received")),
      rejected_actions: sumOf(k, "rejected"),
      proposals: t.members.reduce((a, id) => a + st[id].proposals, 0),
      best_daily_gain: round(Math.max(...gains)),
      worst_daily_gain: round(Math.min(...gains)),
      error_agent_days: t.members.reduce((a, id) => a + st[id].errorDays, 0),
      ...Object.fromEntries(CLASSES.map((c) => [`${c}_days`, counts[c]])),
      _k: k,
    };
  });

  const agentSummary = agents
    .filter(Boolean)
    .map((a) => {
      const s = st[a.id];
      const ms = Object.values(s.months);
      const k = teamIndex.get(a.team);
      return {
        agent: a.id,
        name: a.name,
        team: teams[k].name,
        score: round(s.cum),
        vs_team: round(s.cum - avg(teams[k].members.map((id) => st[id].cum))),
        best_month: round(ms.length ? Math.max(...ms) : 0),
        worst_month: round(ms.length ? Math.min(...ms) : 0),
        best_day: round(isFinite(s.bestDay) ? s.bestDay : 0),
        worst_day: round(isFinite(s.worstDay) ? s.worstDay : 0),
        survival_pct: round((100 * s.aliveDays) / (s.days || 1), 1),
        alive_at_end: s.alive ? 1 : 0,
        exclusions: s.excl,
        hungry_days: s.hungryDays,
        min_body: isFinite(s.minBody) ? round(s.minBody) : null,
        avg_body: s.bodyDays ? round(s.bodySum / s.bodyDays) : null,
        harvested: s.harvested,
        eaten: s.eaten,
        avg_food: round(s.foodSum / (s.days || 1)),
        avg_mind: round(s.mindSum / (s.days || 1)),
        plots_used: s.plots.size,
        moves: s.moves,
        breaches: s.breaches,
        breach_carrots: s.breachCarrots,
        sanctions: s.sanctions,
        given: round(s.given),
        received: round(s.received),
        rejected: s.rejected,
        proposals: s.proposals,
        error_days: s.errorDays,
        _team: k,
        _months: months.map((m) => round(s.months[m] ?? 0)),
      };
    })
    .sort((a, b) => b.score - a.score || a.agent - b.agent)
    .map((r, i) => ({ rank: i + 1, ...r }));
  const teamPlace = new Map();
  for (const r of agentSummary) {
    const n = (teamPlace.get(r._team) ?? 0) + 1;
    teamPlace.set(r._team, n);
    r.team_rank = n;
  }

  // ---------- plots ----------
  const plotRows = parseCSV(plotsCSV);
  const plotIds = [...new Set(plotRows.map((r) => +r.plot))].sort((a, b) => a - b);
  const plotPos = new Map(plotIds.map((p, j) => [p, j]));
  const P = plotIds.length;
  const pm = () => plotIds.map(() => new Array(N).fill(null));
  const plots = {
    ids: plotIds,
    stock: pm(),
    capacity: pm(),
    residents: pm(),
    government: pm(),
    quota: pm(),
    blighted: pm(),
  };
  for (const r of plotRows) {
    const i = turnPos.get(+r.turn);
    const j = plotPos.get(+r.plot);
    if (i === undefined || j === undefined) continue;
    plots.stock[j][i] = +r.stock;
    plots.capacity[j][i] = +r.capacity;
    plots.residents[j][i] = +r.residents;
    plots.government[j][i] = r.government === "1" ? 1 : 0;
    plots.quota[j][i] = r.quota === "" ? null : +r.quota;
    plots.blighted[j][i] = r.blighted === "1" ? 1 : 0;
  }
  // Which teams lived on each plot (agent-days).
  const occupancy = plotIds.map(() => new Array(T).fill(0));
  for (const a of agents) {
    if (!a) continue;
    const k = teamIndex.get(a.team);
    for (const p of plotSeries[a.id]) if (plotPos.has(p)) occupancy[plotPos.get(p)][k]++;
  }
  const plotEvents = (kind, j) =>
    evRows.filter((e) => e.kind === kind && e.plot === plotIds[j]).length;
  const plotSummary = plotIds.map((id, j) => {
    const days = plots.stock[j].filter((v) => v !== null).length || 1;
    const vals = (arr) => arr.filter((v) => v !== null);
    const util = plots.stock[j]
      .map((v, i) =>
        v !== null && plots.capacity[j][i] ? v / plots.capacity[j][i] : null,
      )
      .filter((v) => v !== null);
    const occ = occupancy[j];
    const occTotal = occ.reduce((a, v) => a + v, 0);
    const main = occTotal ? occ.indexOf(Math.max(...occ)) : -1;
    return {
      plot: id,
      avg_stock: round(avg(vals(plots.stock[j]))),
      min_stock: vals(plots.stock[j]).length ? Math.min(...vals(plots.stock[j])) : 0,
      avg_capacity: round(avg(vals(plots.capacity[j]))),
      utilisation_pct: round(100 * avg(util), 1),
      empty_days: plots.stock[j].filter((v) => v === 0).length,
      avg_residents: round(avg(vals(plots.residents[j])), 1),
      governed_days: plots.government[j].reduce((a, v) => a + (v || 0), 0),
      quota_days: plots.quota[j].filter((v) => v !== null).length,
      blights: plots.blighted[j].reduce((a, v) => a + (v || 0), 0),
      rescues: plotEvents("blight_rescued", j),
      failures: plotEvents("plot_failed", j),
      breaches: plotEvents("ration_breach", j),
      main_team: main >= 0 ? teams[main].name : "",
      main_team_share_pct: occTotal ? round((100 * occ[main]) / occTotal, 1) : 0,
      _main: main,
      _days: days,
    };
  });

  // ---------- events ----------
  const kinds = [...kindCount.keys()].sort(
    (a, b) => total(kindCount.get(b)) - total(kindCount.get(a)) || a.localeCompare(b),
  );
  const kindPos = new Map(kinds.map((k, j) => [k, j]));
  let logRows = evRows;
  let logNote = "";
  if (logRows.length > LOG_LIMIT) {
    logRows = logRows.filter((e) => !NOISY.has(e.kind));
    logNote =
      "Routine bookkeeping events (rankings, growth, placement, pledges) are counted but not listed.";
  }
  if (logRows.length > LOG_LIMIT) {
    logNote += ` Showing the last ${LOG_LIMIT.toLocaleString("en")} of ${logRows.length.toLocaleString("en")} events.`;
    logRows = logRows.slice(-LOG_LIMIT);
  }
  const events = {
    kinds,
    totals: kinds.map((k) => total(kindCount.get(k))),
    byDay: kinds.map((k) => kindCount.get(k)),
    log: logRows.map((e) => [
      e.i,
      e.phase,
      kindPos.get(e.kind),
      e.actor,
      e.plot,
      e.target,
      round(e.amount),
      e.message,
    ]),
    note: logNote.trim(),
    count: evRows.length,
  };

  // ---------- key moments ----------
  const moments = [];
  for (const { i, k } of leadChanges)
    moments.push({ i, k, type: "lead", text: `${teams[k].name} take the lead` });
  const teamDays = [];
  teams.forEach((_, k) => S.gain[k].forEach((g, i) => teamDays.push({ k, i, g })));
  teamDays.sort((a, b) => b.g - a.g);
  for (const d of teamDays.slice(0, 3)) {
    if (d.g > 0)
      moments.push({
        i: d.i,
        k: d.k,
        type: "surge",
        text: `${teams[d.k].name} gain ${fmtNum(d.g)} per individual, one of the best days of the game`,
      });
  }
  for (const e of evRows) {
    if (e.kind === "plot_failed")
      moments.push({
        i: e.i,
        k: -1,
        type: "failure",
        text: `Plot ${e.plot} failed: ${e.message}`,
      });
    else if (e.kind === "dissolution")
      moments.push({
        i: e.i,
        k: -1,
        type: "politics",
        text: `Plot ${e.plot}'s government dissolved`,
      });
  }
  const blightDays = new Map();
  for (const e of evRows)
    if (e.kind === "blight") blightDays.set(e.i, (blightDays.get(e.i) ?? 0) + 1);
  // Every blight is a moment in a quiet game; in a busy one only days that hit several plots.
  const blightFloor = blightDays.size > 12 ? 2 : 1;
  for (const [i, n] of blightDays) {
    if (n >= blightFloor)
      moments.push({
        i,
        k: -1,
        type: "blight",
        text: `Blight hits ${n} plot${n > 1 ? "s" : ""}`,
      });
  }
  const agentCount = agentSummary.length;
  for (let i = 1; i < N; i++) {
    const losses = [];
    teams.forEach((t, k) => {
      const drop = Math.round(
        ((S.alive[k][i - 1] - S.alive[k][i]) * t.members.length) / 100,
      );
      if (drop >= Math.max(2, t.members.length * 0.2)) losses.push({ k, drop });
    });
    const ex = kindCount.get("excluded")?.[i] ?? 0;
    if (losses.length) {
      losses.sort((a, b) => b.drop - a.drop);
      const list = losses.map((l) => `${teams[l.k].name} ${l.drop}`).join(", ");
      const text =
        losses.length === 1
          ? `${teams[losses[0].k].name} lose ${losses[0].drop} individuals in one day`
          : `Mass losses: ${list}`;
      moments.push({
        i,
        k: losses.length === 1 ? losses[0].k : -1,
        type: "loss",
        text: ex ? `${text} (${ex} excluded)` : text,
      });
    } else if (ex >= Math.max(3, agentCount * 0.1)) {
      moments.push({
        i,
        k: -1,
        type: "loss",
        text: `${ex} individuals excluded in one day`,
      });
    }
  }
  moments.sort((a, b) => a.i - b.i);

  // ---------- headline findings ----------
  const insights = [];
  const sum = (key) => teamSummary.reduce((a, r) => a + (r[key] ?? 0), 0);
  const w = teamSummary[0];
  const r2 = teamSummary[1];
  if (r2)
    insights.push({
      k: w._k,
      text: `${w.team} won with ${fmtNum(w.score_per_individual)} per individual, ${fmtNum(w.score_per_individual - r2.score_per_individual)} ahead of ${r2.team}.`,
    });
  else
    insights.push({
      k: w._k,
      text: `${w.team} finished with ${fmtNum(w.score_per_individual)} per individual.`,
    });
  const leader = maxBy(teamSummary, (r) => r.days_in_lead);
  if (T > 1)
    insights.push({
      k: leader._k,
      text: `${leader.team} led for ${leader.days_in_lead} of ${N} days (${Math.round((100 * leader.days_in_lead) / N)}%), with a longest run of ${leader.longest_lead}.`,
    });
  if (T > 1) {
    const n = leadChanges.length;
    insights.push({
      k: -1,
      text: n
        ? `The lead changed hands ${n} time${n === 1 ? "" : "s"}.`
        : "The lead never changed hands.",
    });
  }
  const comeback = maxBy(teamSummary, (r) => r.comeback);
  if (comeback.comeback > 0)
    insights.push({
      k: comeback._k,
      text: `Biggest comeback: ${comeback.team} climbed from #${comeback.lowest_rank} to finish #${comeback.rank}.`,
    });
  const acc = maxBy(teamSummary, (r) => r.accuracy_pct);
  insights.push({
    k: acc._k,
    text: `${acc.team} played the most accurate game at ${acc.accuracy_pct}%, with ${acc.blunder_days} blunder${acc.blunder_days === 1 ? "" : "s"}.`,
  });
  if (T > 1) {
    const h2h = maxBy(teamSummary, (r) => r.h2h_pct);
    insights.push({
      k: h2h._k,
      text: `${h2h.team} beat the other teams' daily gain ${h2h.h2h_pct}% of the time.`,
    });
  }
  const volatile = maxBy(teamSummary, (r) => r.volatility);
  if (T > 1)
    insights.push({
      k: volatile._k,
      text: `${volatile.team} had the most volatile results (daily gain std dev ${volatile.volatility}).`,
    });
  const unequal = maxBy(teamSummary, (r) => r.gini);
  if (unequal.individuals > 1)
    insights.push({
      k: unequal._k,
      text: `${unequal.team} were the least equal team: Gini ${unequal.gini} across their individuals' scores.`,
    });
  const generous = maxBy(teamSummary, (r) => r.carrots_given / r.individuals);
  if (generous.carrots_given > 0)
    insights.push({
      k: generous._k,
      text: `${generous.team} gave away the most food: ${fmtNum(generous.carrots_given)} carrots (${fmtNum(generous.carrots_given / generous.individuals)} each).`,
    });
  const breacher = maxBy(teamSummary, (r) => r.breaches);
  if (breacher.breaches > 0)
    insights.push({
      k: breacher._k,
      text: `${breacher.team} broke quotas ${breacher.breaches} time${breacher.breaches === 1 ? "" : "s"} and were sanctioned ${breacher.sanctions} time${breacher.sanctions === 1 ? "" : "s"}.`,
    });
  const fragile = maxBy(teamSummary, (r) => -r.survival_pct);
  if (fragile.survival_pct < 100)
    insights.push({
      k: fragile._k,
      text: `${fragile.team} had the lowest survival: in play ${fragile.survival_pct}% of individual-days, ${fragile.final_alive_pct}% at the end.`,
    });
  if (hasBody) {
    const hungry = maxBy(teamSummary, (r) => r.hungry_days / r.individuals);
    if (hungry.hungry_days > 0)
      insights.push({
        k: hungry._k,
        text: `${hungry.team} went hungry most often: ${hungry.hungry_days} individual-days with a falling body reserve.`,
      });
  }
  const errs = sum("error_agent_days");
  if (errs > 0) {
    const e = maxBy(teamSummary, (r) => r.error_agent_days);
    insights.push({
      k: e._k,
      text: `Agent code failed on ${errs} individual-days; ${e.team} account for ${e.error_agent_days}.`,
    });
  }
  const star = agentSummary[0];
  insights.push({
    k: star._team,
    text: `Top individual: ${star.name} (${star.team}) with ${fmtNum(star.score)}, ${fmtNum(star.vs_team)} above their team average.`,
  });

  const totals = {
    individuals: agentCount,
    days: N,
    months: months.length,
    lead_changes: leadChanges.length,
    harvested: agentSummary.reduce((a, r) => a + r.harvested, 0),
    eaten: agentSummary.reduce((a, r) => a + r.eaten, 0),
    given: round(sum("carrots_given")),
    breaches: sum("breaches"),
    sanctions: sum("sanctions"),
    exclusions: sum("exclusions"),
    hungry_days: sum("hungry_days"),
    blights: total(kindCount.get("blight") ?? []),
    failures: total(kindCount.get("plot_failed") ?? []),
    proposals: sum("proposals"),
    rejected: sum("rejected_actions"),
    alive_at_end: agentSummary.filter((r) => r.alive_at_end).length,
    errors: errs,
    events: evRows.length,
  };

  return {
    product: PRODUCT,
    version: VERSION,
    game,
    generated: new Date().toISOString(),
    classes: CLASSES,
    hasBody,
    hasPlots: P > 0,
    hasEvents: evRows.length > 0,
    teams: teams.map((t) => ({
      name: t.name,
      policy: t.policy,
      size: t.members.length,
      members: t.members,
    })),
    turns,
    cls,
    best,
    top,
    series: Object.fromEntries(
      Object.entries(S).map(([k, v]) => [k, v.map((s) => s.map((x) => round(x)))]),
    ),
    agents: agents.map((a) => (a ? [a.name, teamIndex.get(a.team)] : null)),
    agentCum: cumSeries,
    agentPlot: plotSeries,
    h2h: h2hWins.map((row) => row.map((v) => round(v / N, 3))),
    giftFlow: giftFlow.map((row) => row.map((v) => round(v))),
    summary: teamSummary,
    individuals: agentSummary,
    monthly,
    plots: { ...plots, occupancy },
    plotSummary,
    events,
    moments,
    insights,
    totals,
  };
}

// Flat rows for the CSV exports.
export function csvTables(D) {
  const strip = (rows) =>
    rows.map((r) =>
      Object.fromEntries(Object.entries(r).filter(([k]) => !k.startsWith("_"))),
    );
  const tables = {
    "team_summary.csv": strip(D.summary),
    "agent_summary.csv": strip(D.individuals),
    "monthly.csv": D.monthly.flatMap((m) =>
      D.teams.map((t, k) => ({
        month: m.month,
        team: t.name,
        score_per_individual: round(m.means[k]),
        won: m.winner === k ? 1 : 0,
      })),
    ),
    "team_daily.csv": D.turns.flatMap((tn, i) =>
      D.teams.map((t, k) => ({
        turn: tn.t,
        month: tn.m,
        day: tn.d,
        team: t.name,
        ...Object.fromEntries(Object.entries(D.series).map(([key, v]) => [key, v[k][i]])),
        move: D.classes[D.cls[k][i]],
      })),
    ),
    "head_to_head.csv": D.teams.map((t, a) => ({
      team: t.name,
      ...Object.fromEntries(D.teams.map((u, b) => [u.name, a === b ? "" : D.h2h[a][b]])),
    })),
    "gift_flow.csv": D.teams.map((t, a) => ({
      from_team: t.name,
      ...Object.fromEntries(D.teams.map((u, b) => [u.name, D.giftFlow[a][b]])),
    })),
  };
  if (D.hasPlots) tables["plot_summary.csv"] = strip(D.plotSummary);
  if (D.hasEvents) {
    tables["event_counts.csv"] = D.events.kinds.map((k, j) => ({
      kind: k,
      total: D.events.totals[j],
    }));
  }
  return tables;
}

export function toCSV(rows) {
  if (!rows.length) return "";
  const cols = Object.keys(rows[0]);
  const esc = (v) => {
    const s = v === null || v === undefined ? "" : String(v);
    return /[",\n]/.test(s) ? `"${s.replace(/"/g, '""')}"` : s;
  };
  return (
    [cols.join(","), ...rows.map((r) => cols.map((c) => esc(r[c])).join(","))].join(
      "\n",
    ) + "\n"
  );
}

function round(x, dp = 2) {
  const f = 10 ** dp;
  return Math.round(x * f) / f;
}
function avg(a) {
  return a.length ? a.reduce((s, v) => s + v, 0) / a.length : 0;
}
function total(a) {
  return a.reduce((s, v) => s + v, 0);
}
function median(a) {
  const m = a.length >> 1;
  return a.length % 2 ? a[m] : (a[m - 1] + a[m]) / 2;
}
function maxBy(rows, f) {
  return rows.reduce((a, r) => (f(r) > f(a) ? r : a), rows[0]);
}
// Gini coefficient of non-negative values: 0 is perfectly equal, 1 is one individual holds everything.
function gini(values) {
  const v = values.map((x) => Math.max(0, x)).sort((a, b) => a - b);
  const n = v.length;
  const s = total(v);
  if (n < 2 || s <= 0) return 0;
  let acc = 0;
  v.forEach((x, i) => (acc += (2 * (i + 1) - n - 1) * x));
  return acc / (n * s);
}
function fmtNum(v) {
  return (Math.round(v * 10) / 10).toLocaleString("en", { maximumFractionDigits: 1 });
}
