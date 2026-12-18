-- +goose Up
-- Acquired Taste: the catalogue. One row per game (an IGDB game), one row per copy (a Playnite
-- entry: the same game bought on Steam and on Epic is two copies of one game). Filled by the service's
-- catalogue (internal/catalogue) after each export and every night.

-- A title reduced to what tells games apart: lower case, no symbols or spaces, and no trailing
-- edition (IGDB files those under the game itself). Two rules, cautious on purpose:
-- - after a separator, a last part ending in "Edition" goes ("Dark Souls: Prepare To Die
--   Edition", "The Witcher 3 - Game of the Year Edition");
-- - without one, only known qualifiers before "Edition" go ("Sea of Thieves 2023 Edition"),
--   so "Anthem Legion of Dawn Edition" keeps its words rather than losing the title.
-- "Remastered", "Director's Cut" and the like stay: they're often separate games in IGDB.
-- +goose StatementBegin
create or replace function normalize_title(t text) returns text
language plpgsql immutable as $$
declare
  s text := lower(coalesce(t, ''));
begin
  s := replace(s, '&', ' and ');
  s := regexp_replace(s, '\s*-\s*ce$', '');                    -- Amazon's "- CE" = Collector's Edition
  s := regexp_replace(s, '\s*[-:–—]\s*[^-:–—]*edition$', '');
  s := regexp_replace(s, '\s+((game of the year|goty|definitive|complete|deluxe|ultimate|gold|special|enhanced|standard|premium|anniversary|remastered|maximum|collector''s|collectors|[0-9]{4})\s+)+edition$', '');
  -- Roman numerals II..VIII as whole words (not X or I: Mega Man X, "I Am Bread")
  s := regexp_replace(s, '\mviii\M', '8', 'g');
  s := regexp_replace(s, '\mvii\M', '7', 'g');
  s := regexp_replace(s, '\mvi\M', '6', 'g');
  s := regexp_replace(s, '\miv\M', '4', 'g');
  s := regexp_replace(s, '\mv\M', '5', 'g');
  s := regexp_replace(s, '\miii\M', '3', 'g');
  s := regexp_replace(s, '\mii\M', '2', 'g');
  return regexp_replace(s, '[^a-z0-9]+', '', 'g');
end
$$;
-- +goose StatementEnd

-- Every copy in the newest export, flattened. The catalogue works from here.
create or replace view latest_copies as
select (g->>'Id')::uuid                      as copy_id,
       g->>'Name'                            as name,
       normalize_title(g->>'Name')           as norm_name,
       g->>'Source'                          as source,
       g->>'StoreId'                         as store_id,
       (g->>'Hidden')::bool                  as hidden,
       (g->>'PlaytimeSeconds')::bigint       as playtime_seconds,
       (g->>'PlayCount')::bigint             as play_count,
       (g->>'LastActivity')::timestamptz     as last_activity,
       (g->>'Added')::timestamptz            as added,
       g->>'CompletionStatus'                as completion_status,
       (g->>'UserScore')::int                as user_score,
       g->'Sessions'                         as sessions,
       g->'Achievements'                     as achievements
from library_exports e, jsonb_array_elements(e.payload->'Games') g
where e.id = (select max(id) from library_exports);

create table if not exists games (
    igdb_id                 bigint primary key,
    name                    text not null,
    slug                    text,
    url                     text,
    game_type               text,          -- main game, remaster, expansion, bundle…
    parent_game             bigint,
    version_parent          bigint,
    first_release_date      date,
    summary                 text,
    genres                  text[],
    themes                  text[],
    game_modes              text[],
    player_perspectives     text[],
    keywords                text[],
    franchises              text[],
    collections             text[],
    developers              text[],
    publishers              text[],
    similar_games           bigint[],
    aggregated_rating       real,          -- critics
    aggregated_rating_count int,
    rating                  real,          -- IGDB users
    rating_count            int,
    cover_image_id          text,
    fetched_at              timestamptz not null default now()
);

create table if not exists copies (
    copy_id     uuid primary key,          -- Playnite's ID for the copy
    source      text,
    store_id    text,
    name        text,
    igdb_id     bigint,                    -- null: not matched (yet)
    -- How it was matched: store-id (IGDB knows the store's ID), library-name (same title as a
    -- copy already matched), igdb-search (IGDB's search, exact title), manual.
    method      text,
    confidence  real,
    candidates  jsonb,                     -- what the search offered, when nothing was taken
    tried_at    timestamptz not null default now()
);
create index if not exists copies_igdb_id on copies (igdb_id);

-- The library as games rather than copies: playtime summed across stores, the judgement taken
-- from whichever copy carries one.
create or replace view library_games as
select c.igdb_id,
       g.name,
       count(*)                                         as copies,
       array_agg(distinct l.source)                     as sources,
       sum(l.playtime_seconds)                          as playtime_seconds,
       sum(l.play_count)                                as play_count,
       max(l.last_activity)                             as last_activity,
       min(l.added)                                     as added,
       max(l.user_score)                                as user_score,
       array_agg(distinct l.completion_status)          as completion_statuses,
       bool_and(l.hidden)                               as hidden
from latest_copies l
join copies c using (copy_id)
left join games g on g.igdb_id = c.igdb_id
where c.igdb_id is not null
group by c.igdb_id, g.name;
