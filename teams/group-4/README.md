# The Organisation: Dicty v8, the plastic social amoeba

Our amoebae are *Dictyostelium discoideum*, the social amoeba. Each cell feeds alone while food lasts and organises when
starvation threatens; stalk cells give up their food so that others survive. Aggregation is **plastic**: a cell learns how
harsh its world is and invests in the organisation to match. And the colony's store is always held by one of our own cells.

The team's dials are genes, named after the mechanism each mirrors (old names in brackets):

- **pacemaker** 0.1 [entrepreneurial]: found a government, elect a Trade rep, switch to ranked harvest. Each of us proposes and votes for these only 10% of the time. One Yes is enough to pass, and with about 8 of us per plot that means roughly one volunteer per plot per day. The rest keep their mind for thinking.
- **kin**: whoever proposes a Trade election nominates itself, so Trade, which holds our donations and sends blight relief, is one of us. Real Dicty guard their stalk against non-kin cells the same way.
- **stalk** [generosity]: give part of any food above today's need to Trade. The share follows the blight rate (below).
- **psf**, the prestarvation factor, 0.4 [restraint]: once the field is at or below 85% of capacity, push for a quota of daily need + 2. Vote against tighter or looser quotas.
- **sporulation** [insured appetite]: once our Trade rep holds our share of the relief fund, eat part of what we hold above one day's reserve. The share follows the blight rate. Trade never eats extra, because its store is the relief fund. On the last day of the month everyone eats everything left, since stores are cleared at the reset.
- **forage**: harvest today's need plus our share of overnight regrowth, every day, never above the quota.

## What it senses (sense.go)

- **How often blight strikes.** At each day's close every cell counts the crop events on every plot (from day 4, when the
  engine starts drawing them) and keeps a Beta-posterior estimate of the daily blight chance in its private memory, across
  meteors. The prior is the default world's 4%, worth 50 plot-days.
- **How much to invest.** A reaction norm, fitted offline on training seeds, maps the believed blight rate to stalk and
  sporulation: give 60% of the surplus to Trade and eat the insured surplus while blight is at most 8%; give everything and
  eat nothing extra when it is common (10% or more), because there eating the surplus starves cells when the fund runs dry.
- **How big the fund must be.** Each Trade rep's target is its share of the relief needed on a bad day: the residents of the
  k largest other plots, where k concurrent blights are exceeded on at most 1% of days. With no blight there is no fund.
- **Whether there is a surplus.** Trade only builds the fund where a full field regrows more than its residents eat
  (K·r/(1+r) > need). Otherwise every carrot saved comes out of the field's capital and the plot starves.

## The relief plan

On a day with several blights, every Trade rep sending relief to the neediest plot gives one plot far more than it needs
while the others are lost. Instead every Dicty Trade rep computes the same plan from the public view (which plots are
blighted, what each needs, every rep's last public balance): the assignment of reps to blighted plots that saves the most
residents. Each rep sends its own part. No messages are needed, much as every Dicty cell responds to the same cAMP field.
`kin` is what makes this work among other teams: it raises our share of Trade reps from about a sixth to over 40%.

## Why our cells don't gather

Real Dicty aggregate into one body. Ours organise on the plot where they live and stay spread over every plot. Gathering
(every Dicty joining the largest plot not yet full) lost every mixed world we tried, by 43 points of survival in the default
one: other teams still settle there, so crowded fields starve, and only other plots can rescue a blighted one.

`knockout` is always "" here; `plasticity`, `norm`, `relief`, `aggregate` and the v8 genes select lab controls. Our
experiments (`experiments/group4` on the team fork's `group-4/lab` branch) switch off one mechanism at a time, like a lab strain.

## Versions

- **Dialists v5**: the team's tuned dials, insured appetite and the last-day feast.
- **Dicty v6.1**: sensing, the reaction norm and the shared relief plan.
- **Dialists v7** (Soong): stand for Trade, forage every day, the 85% quota trigger. Standing for Trade alone was worth
  8 to 10 points of survival.
- **Dicty v8**: v6.1 plus Soong's changes that mattered.

## Tested locally

Fresh seeds 141–160 (never used to build or choose anything), 50 of us among 50 each of Wardens, Locusts, Envoys, Barons
and Sunchasers. Our team's monthly survival / mean satisfaction per month:

| World                         | v5            | v6.1          | v7            | v8            |
| ----------------------------- | ------------- | ------------- | ------------- | ------------- |
| Default                       | 89.7% / 232.3 | 90.2% / 233.6 | 96.4% / 248.6 | 97.2% / 250.3 |
| Harsh (growth 35%, blight 5%) | 79.8% / 216.1 | 80.8% / 217.6 | 93.0% / 237.5 | 94.5% / 240.1 |

Over the lab's 40 blight × regrowth worlds, v8 keeps 90% monthly survival among other teams in 16 of them, against 11 for
v5 and v6.1. In worlds of Dictys only it gives some of that back at very high blight (79% against v6.1's 95% at 20%):
when every cell forages, the field drains into a relief fund nobody eats.
