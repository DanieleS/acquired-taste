package catalogue

import "testing"

func gt(t string) *struct {
	Type string `json:"type"`
} {
	return &struct {
		Type string `json:"type"`
	}{t}
}

func TestPickPrefersTheGameItself(t *testing.T) {
	parent := int64(1)
	early, late := int64(1000), int64(2000)
	res := []searchResult{
		{ID: 10, Name: "Alan Wake II: Deluxe Edition", GameType: gt("Bundle")},
		{ID: 11, Name: "Alan Wake II", GameType: gt("Port"), VersionParent: &parent},
		{ID: 12, Name: "Alan Wake II", GameType: gt("Main Game"), FirstReleaseDate: &late},
		{ID: 13, Name: "Alan Wake II", GameType: gt("Main Game"), FirstReleaseDate: &early},
		{ID: 14, Name: "Alan Wake", GameType: gt("Main Game")},
	}
	normOf := map[string]string{
		"Alan Wake II: Deluxe Edition": "alanwake2",
		"Alan Wake II":                 "alanwake2",
		"Alan Wake":                    "alanwake",
	}
	id, ok := pick("alanwake2", res, normOf)
	if !ok || id != 13 {
		t.Fatalf("got %d %v, want the oldest main game (13)", id, ok)
	}
}

func TestPickTakesNothingWithoutAnExactTitle(t *testing.T) {
	res := []searchResult{{ID: 1, Name: "Crash Bandicoot 4: It's About Time", GameType: gt("Main Game")}}
	normOf := map[string]string{"Crash Bandicoot 4: It's About Time": "crashbandicoot4itsabouttime"}
	if id, ok := pick("crashbandicoot4", res, normOf); ok {
		t.Fatalf("took %d for a title that only starts the same", id)
	}
}
