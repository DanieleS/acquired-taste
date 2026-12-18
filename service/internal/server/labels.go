package server

import (
	"net/http"
)

// pendingLabels tells the Playnite extension what to write into Playnite: the web ratings of
// games it holds that Playnite doesn't show yet, one entry per Playnite copy of each game.
//
// Status and score are left as Playnite has them when the rating doesn't say (a game judged only
// by interest keeps its "Non giocato"); interest is always written, as one of interest_tags or as
// none of them. The names to write come from here, so the extension knows no vocabulary: each
// status as Playnite already calls it in the latest export (its most used name), else the Italian
// default.
func (s *Server) pendingLabels(w http.ResponseWriter, r *http.Request) {
	type label struct {
		GameID      string  `json:"game_id"`
		Name        string  `json:"name"`
		Status      *string `json:"status"`       // Playnite completion status name; null: leave it
		Score       *int    `json:"score"`        // 0-100; null: leave it
		InterestTag *string `json:"interest_tag"` // null: none of interest_tags
	}
	rows, err := s.db.Query(r.Context(), `
with defaults (status, name) as (
  values ('not_played', 'Non giocato'), ('tried', 'Provato'), ('playing', 'In corso'),
         ('finished', 'Finito'), ('abandoned', 'Abbandonato')
),
in_use as (
  select distinct on (playnite_status(completion_status))
         playnite_status(completion_status) as status, completion_status as name
  from latest_copies
  where playnite_status(completion_status) is not null
  group by completion_status
  order by playnite_status(completion_status), count(*) desc
),
names as (
  select d.status, coalesce(u.name, d.name) as name from defaults d left join in_use u using (status)
)
select l.copy_id::text, l.name, n.name, r.score, t.tag
from ratings r
join copies c using (igdb_id)
join latest_copies l using (copy_id)
left join names n on n.status = r.status
left join interest_tags t on t.interest = r.interest
where r.synced_at is null
order by r.updated_at, l.name`)
	if err != nil {
		serverError(w, "pending labels", err)
		return
	}
	defer rows.Close()
	out := []label{}
	for rows.Next() {
		var l label
		if err := rows.Scan(&l.GameID, &l.Name, &l.Status, &l.Score, &l.InterestTag); err != nil {
			serverError(w, "pending labels", err)
			return
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		serverError(w, "pending labels", err)
		return
	}
	var tags []string
	trows, err := s.db.Query(r.Context(), `select tag from interest_tags order by tag`)
	if err != nil {
		serverError(w, "interest tags", err)
		return
	}
	defer trows.Close()
	for trows.Next() {
		var t string
		if err := trows.Scan(&t); err != nil {
			serverError(w, "interest tags", err)
			return
		}
		tags = append(tags, t)
	}
	writeJSON(w, http.StatusOK, map[string]any{"labels": out, "interest_tags": tags})
}
