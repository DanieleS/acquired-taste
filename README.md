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
| `playnite-exporter/` | Playnite extension "Acquired Taste": sends the whole library (every store, hidden games included) with playtime, play count, completion status, score, tags, GameActivity's sessions and SuccessStory's achievements to the service, as JSON; writes into Playnite the ratings given from the web app | 0.2.0 |
| `service/` | Go service and web app: receives the exports into Postgres (`library_exports`, every export kept whole) and keeps the catalogue: every copy matched to an IGDB game (store ID, then a title already matched, then IGDB search with an identical title only) and every game described (genres, themes, modes, companies, ratings, similar games) | in use (taste.davidespecchia.com) |
| model | Personal, calibrated probability of liking a game, plus an LLM-written explanation | to do |
| consumers | Free games (Home Assistant's Epic calendar), discounts (IsThereAnyDeal), new releases (IGDB) → Node-RED notification above a threshold, with 👍/👎 feeding back | to do |

## The Playnite extension

Build and pack without .NET on the host (Docker is enough):

```sh
scripts/pack-playnite.sh   # → dist/AcquiredTaste_<version>.pext
```

Install the `.pext` by double-clicking it on the PC, restart Playnite, then set the endpoint URL
and token under **Add-ons → Extension settings → Acquired Taste** (it was called "Acquired Taste
Exporter" up to 0.1: same id, so it updates in place). The main menu (**Acquired Taste**) can sync
at once or save the export to a file.

It sends a full export, never deltas: a couple of minutes after Playnite starts, two minutes after
a game stops (once GameActivity has written the session) and once a day. The schema is documented
in `ExportModel.cs`.

Ratings given from the web app to games in Playnite travel the other way: every 15 minutes and
before each export, the extension asks the service (`GET /api/library/labels`) for the ones Playnite
doesn't show yet and writes them on every copy of the game: completion status (named as in
Playnite), user score and, for interest, one of the tags `Interesse: sì`, `Interesse: boh`,
`Interesse: no`. A rating that doesn't say a status or a score leaves Playnite's. If it wrote
anything, an export follows at once; once the service sees Playnite holding the rating, Playnite
is the source of truth for that game again, tags included.

## The service

One static binary, no runtime around it; it applies its own migrations (`service/internal/migrations`)
on start. Settings come from the environment:

| Variable | |
|---|---|
| `ACQUIRED_TASTE_DB_PASSWORD` | password of the `acquired_taste` role; the URL is built for `postgres:5432/acquired_taste` (`ACQUIRED_TASTE_DB_HOST` to change the host, or `DATABASE_URL` whole) |
| `ACQUIRED_TASTE_INGEST_TOKEN` | bearer token the extension sends |
| `IGDB_CLIENT_ID`, `IGDB_CLIENT_SECRET` | a Twitch application's credentials; without them no catalogue |
| `CATALOGUE_EVERY` | how often the catalogue runs besides after each export, default `24h` |
| `LISTEN_ADDR` | default `:8080` |

Endpoints for the extension, with the bearer token: `POST /api/library` (the export, JSON, gzip
allowed), `GET /api/library/labels` (the web's ratings to write into Playnite), `POST
/api/catalogue/run` (a catalogue pass now); and `GET /healthz`.

Everything else is the web app (`service/internal/web/static`: plain HTML, CSS and JavaScript, no
framework, no build) and its JSON API. It has no login of its own: the reverse proxy puts one in
front of every path but the extension's. It judges one game at a time: the library's games still
without a judgement (played ones first), a console's best-known games to rebuild years of history by
recognition, and any game found by name. Judgements land in `ratings`, one per IGDB game; for a game
in Playnite a web judgement is pending until an export shows Playnite holding it, after which
Playnite is the source of truth again (view `labels`).

The image is built by CI and published as `ghcr.io/danieles/acquired-taste` (`latest` and
`sha-<commit>`), for amd64 and arm64.
