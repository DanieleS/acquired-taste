-- +goose Up
-- Ratings: one judgement per game (an IGDB game), wherever it was played. Playnite stays the
-- source of truth for the games in Playnite; this table holds what the web app records: games
-- played elsewhere (consoles, years ago), and labels given from the web to games in Playnite,
-- which the extension then writes into Playnite.
--
-- A web rating of a game in Playnite is pending (synced_at null) until an export shows Playnite
-- holding the same values; from then on Playnite wins, so a later change made in Playnite counts.
-- No timestamps compared: Playnite's Modified moves whenever a game is played, not only when it's
-- rated.

-- The copy's Playnite tags, appended to the view (a replaced view may only add columns at the end).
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
       g->'Achievements'                     as achievements,
       g->'Tags'                             as tags
from library_exports e, jsonb_array_elements(e.payload->'Games') g
where e.id = (select max(id) from library_exports);

create table if not exists ratings (
    igdb_id    bigint primary key,
    status     text check (status in ('not_played', 'tried', 'playing', 'finished', 'abandoned')),
    score      int  check (score between 0 and 100),
    interest   text check (interest in ('yes', 'maybe', 'no')),   -- for games not played
    played_on  text,                                              -- IGDB platform, when known
    updated_at timestamptz not null default now(),
    synced_at  timestamptz                                        -- seen in Playnite; null = pending
);

-- Playnite's completion statuses are names the user picks; these are the ones in use, in Italian
-- and in Playnite's English defaults. Anything else (e.g. "Plan to Play") counts as no status.
-- +goose StatementBegin
create or replace function playnite_status(name text) returns text
language sql immutable as $$
  select case lower(trim(coalesce(name, '')))
    when 'non giocato' then 'not_played'  when 'not played' then 'not_played'
    when 'provato'     then 'tried'       when 'played'     then 'tried'
    when 'in corso'    then 'playing'     when 'playing'    then 'playing'     when 'on hold' then 'playing'
    when 'finito'      then 'finished'    when 'beaten'     then 'finished'    when 'completed' then 'finished'
    when 'abbandonato' then 'abandoned'   when 'abandoned'  then 'abandoned'
  end
$$;
-- +goose StatementEnd

-- Playnite's judgement of each game: from the copy that says the most (a score, then a real
-- status, then the most played).
create or replace view playnite_labels as
select distinct on (c.igdb_id)
       c.igdb_id,
       playnite_status(l.completion_status) as status,
       l.user_score                          as score
from latest_copies l
join copies c using (copy_id)
where c.igdb_id is not null
order by c.igdb_id,
         (l.user_score is not null) desc,
         (coalesce(playnite_status(l.completion_status), 'not_played') <> 'not_played') desc,
         l.playtime_seconds desc nulls last;

-- The judgement that counts, per game.
create or replace view labels as
select igdb_id,
       x.from_web,
       case when x.from_web then r.status else p.status end as status,
       case when x.from_web then r.score  else p.score  end as score,
       r.interest,
       r.played_on,
       r.updated_at,
       r.igdb_id is not null and r.synced_at is null and p.igdb_id is not null as pending
from ratings r
full join playnite_labels p using (igdb_id)
cross join lateral (
  select r.igdb_id is not null and (r.synced_at is null or p.igdb_id is null) as from_web
) x;

-- Whether a label says anything: "not played" alone, Playnite's default, says nothing.
-- +goose StatementBegin
create or replace function is_labeled(status text, score int, interest text) returns bool
language sql immutable as $$
  select coalesce(status, 'not_played') <> 'not_played' or score is not null or interest is not null
$$;
-- +goose StatementEnd
