# Acquired Taste

A personal taste engine for video games: given any game (a free giveaway, a discount, a new
release), how likely am I to like it, and why.

It learns from what I actually play, across every platform, and from explicit feedback, rather than
from what a store wants to sell. Generic recommenders treat a library as one taste; mine is several
(programming puzzles, cozy sims, soulslikes, JRPGs, narrative games) and a model that averages them
recommends nothing I'd want.

## Pieces

| Piece | What it does | State |
|---|---|---|
| `playnite-exporter/` | Playnite extension: sends the whole library (every store, hidden games included) with playtime, play count, completion status, score, GameActivity's sessions and SuccessStory's achievements to a receiver, as JSON | 0.1.0, in use |
| receiver | n8n webhook → Postgres `acquired_taste.library_exports`, every export kept whole (`receiver/schema.sql`) | in use |
| catalogue | One entry per game, joined across stores through IGDB | to do |
| model | Personal, calibrated probability of liking a game, plus an LLM-written explanation | to do |
| consumers | Free games (Home Assistant's Epic calendar), discounts (IsThereAnyDeal), new releases (IGDB) → Node-RED notification above a threshold, with 👍/👎 feeding back | to do |

## The Playnite exporter

Build and pack without .NET on the host (Docker is enough):

```sh
scripts/pack-playnite.sh   # → dist/AcquiredTasteExporter_<version>.pext
```

Install the `.pext` by double-clicking it on the PC, restart Playnite, then set the endpoint URL
and token under **Add-ons → Extension settings → Acquired Taste Exporter**. The main menu
(**Acquired Taste**) can send the library at once or save the export to a file, to look at it
before any receiver exists.

It sends a full export, never deltas: a couple of minutes after Playnite starts, two minutes after
a game stops (once GameActivity has written the session) and once a day. The schema is documented
in `ExportModel.cs`.
