-- +goose Up
-- Interest ("would I play it?", for games not played) lives in Playnite as a tag, since Playnite
-- has no field for it: the extension writes it there, and from then on the tag is the source of
-- truth, like status and score. These are the tags, in Italian like the rest of Davide's Playnite;
-- the prefix keeps them together in Playnite's filter list.
create or replace view interest_tags (interest, tag) as
values ('yes', 'Interesse: sì'), ('maybe', 'Interesse: boh'), ('no', 'Interesse: no');

-- +goose StatementBegin
create or replace function playnite_interest(tags jsonb) returns text
language sql stable as $$
  select t.interest from interest_tags t
  where tags ? t.tag
  order by array_position(array['no', 'maybe', 'yes'], t.interest)
  limit 1
$$;
-- +goose StatementEnd

-- Interest appended (a replaced view may only add columns at the end).
create or replace view playnite_labels as
select distinct on (c.igdb_id)
       c.igdb_id,
       playnite_status(l.completion_status) as status,
       l.user_score                          as score,
       playnite_interest(l.tags)             as interest
from latest_copies l
join copies c using (copy_id)
where c.igdb_id is not null
order by c.igdb_id,
         (l.user_score is not null) desc,
         (coalesce(playnite_status(l.completion_status), 'not_played') <> 'not_played') desc,
         l.playtime_seconds desc nulls last;

create or replace view labels as
select igdb_id,
       x.from_web,
       case when x.from_web then r.status   else p.status   end as status,
       case when x.from_web then r.score    else p.score    end as score,
       case when x.from_web then r.interest else p.interest end as interest,
       r.played_on,
       r.updated_at,
       r.igdb_id is not null and r.synced_at is null and p.igdb_id is not null as pending
from ratings r
full join playnite_labels p using (igdb_id)
cross join lateral (
  select r.igdb_id is not null and (r.synced_at is null or p.igdb_id is null) as from_web
) x;
