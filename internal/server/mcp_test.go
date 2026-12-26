package server

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lepinkainen/moviecatalog/internal/db"
	"github.com/lepinkainen/moviecatalog/internal/identify"
)

// mcpFixture is a server with an MCP client connected over HTTP.
type mcpFixture struct {
	t       *testing.T
	store   *db.Store
	session *mcp.ClientSession
}

func newMCP(t *testing.T, tmdb http.HandlerFunc) *mcpFixture {
	t.Helper()
	dataDir := t.TempDir()
	store, err := db.Open(filepath.Join(dataDir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	srv := New(store, dataDir, testUI, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if tmdb != nil {
		fake := httptest.NewServer(tmdb)
		t.Cleanup(fake.Close)
		srv.SetTMDB(&identify.TMDB{APIKey: "k", BaseURL: fake.URL, HTTP: fake.Client()})
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { session.Close() })
	return &mcpFixture{t, store, session}
}

// own adds a disc; an empty format leaves it waiting for identification.
func (f *mcpFixture) own(format string, title db.TitleInput) {
	f.t.Helper()
	ctx := context.Background()
	item, err := f.store.CreateItem(ctx, time.Now(), func(int64) ([]db.NewImage, error) { return nil, nil })
	if err != nil {
		f.t.Fatal(err)
	}
	if format == "" {
		return
	}
	titles := []db.TitleInput{title}
	if err := f.store.ApplyReview(ctx, item.ID, db.ItemEdit{Format: &format, Titles: &titles}); err != nil {
		f.t.Fatal(err)
	}
}

// inSeries records the TMDB collection of an owned movie, as DetailsFinder does.
func (f *mcpFixture) inSeries(tmdbID int64, s db.Series) {
	f.t.Helper()
	copies, err := f.store.OwnedCopies(context.Background(), []int64{tmdbID})
	if err != nil || len(copies) == 0 {
		f.t.Fatalf("copies of %d = %v, %v", tmdbID, copies, err)
	}
	if err := f.store.SaveDetails(context.Background(), copies[0].TitleID, db.TitleDetails{Series: &s}, time.Now()); err != nil {
		f.t.Fatal(err)
	}
}

func callMCP[T any](f *mcpFixture, tool string, args map[string]any) T {
	f.t.Helper()
	res, err := f.session.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		f.t.Fatal(err)
	}
	if res.IsError {
		f.t.Fatalf("%s(%v) failed: %+v", tool, args, res.Content[0])
	}
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		f.t.Fatal(err)
	}
	var out T
	if err := json.Unmarshal(b, &out); err != nil {
		f.t.Fatal(err)
	}
	return out
}

func movie(id int64, title string, year int) db.TitleInput {
	return db.TitleInput{TMDBID: &id, MediaType: db.MediaMovie, Title: title, Year: &year}
}

func partNames(parts []mcpPart) string {
	var names []string
	for _, p := range parts {
		names = append(names, p.Title)
	}
	return strings.Join(names, ", ")
}

func dieHardTMDB(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/collection/1570":
		json.NewEncoder(w).Encode(map[string]any{"id": 1570, "name": "Die Hard Collection", "parts": []map[string]any{
			{"id": 1573, "title": "Die Hard 2", "release_date": "1990-07-02"},
			{"id": 562, "title": "Die Hard", "release_date": "1988-07-15"},
			{"id": 9999, "title": "Die Hard 6", "release_date": ""},
		}})
	case "/search/movie":
		results := []map[string]any{}
		if r.URL.Query().Get("query") == "Vain kuolleen ruumiini yli" {
			results = append(results, map[string]any{"id": 562, "title": "Die Hard"})
		}
		json.NewEncoder(w).Encode(map[string]any{"results": results})
	case "/search/tv":
		json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
	default:
		http.NotFound(w, r)
	}
}

func TestMCPToolsAreReadOnly(t *testing.T) {
	f := newMCP(t, nil)
	res, err := f.session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("%s is not marked read only", tool.Name)
		}
	}
	slices.Sort(names)
	if want := []string{"list_collection", "search_by_person", "search_collection"}; !slices.Equal(names, want) {
		t.Errorf("tools = %v, want %v", names, want)
	}
}

func TestMCPSearchMovieSeries(t *testing.T) {
	f := newMCP(t, dieHardTMDB)
	f.own("DVD", movie(562, "Die Hard", 1988))
	f.own("UHD", movie(562, "Die Hard", 1988))
	f.own("DVD", movie(1, "Hard Boiled", 1992))
	f.own("", db.TitleInput{})
	f.inSeries(562, db.Series{ID: 1570, Name: "Die Hard Collection"})

	for _, query := range []string{"Die Hard", "diehard", "die hard 1988", "Vain kuolleen ruumiini yli"} {
		got := callMCP[mcpSearchOutput](f, "search_collection", map[string]any{"query": query})
		if len(got.Matches) != 1 || got.TotalMatches != 1 {
			t.Fatalf("%q: matches = %+v, want only Die Hard", query, got.Matches)
		}
		m := got.Matches[0]
		if m.Title != "Die Hard" || m.Discs != 2 || !slices.Equal(m.Formats, []string{"UHD", "DVD"}) {
			t.Errorf("%q: match = %+v, want Die Hard on UHD and DVD", query, m)
		}
		if len(got.Series) != 1 {
			t.Fatalf("%q: series = %+v, want one", query, got.Series)
		}
		s := got.Series[0]
		if s.Status != "incomplete" || partNames(s.Owned) != "Die Hard" ||
			partNames(s.Missing) != "Die Hard 2" || partNames(s.Upcoming) != "Die Hard 6" {
			t.Errorf("%q: series = %+v", query, s)
		}
		if !strings.Contains(strings.Join(got.Notes, " "), "not identified yet") {
			t.Errorf("%q: notes = %v, want the unidentified disc mentioned", query, got.Notes)
		}
	}

	got := callMCP[mcpSearchOutput](f, "search_collection", map[string]any{"query": "Twilight"})
	if len(got.Matches) != 0 || len(got.Series) != 0 {
		t.Errorf("Twilight = %+v, want nothing", got)
	}

	f.own("DVD", movie(1573, "Die Hard 2", 1990))
	got = callMCP[mcpSearchOutput](f, "search_collection", map[string]any{"query": "Die Hard"})
	if got.Series[0].Status != "complete" {
		t.Errorf("series = %+v, want complete: the sequel is not released", got.Series[0])
	}
}

func TestMCPSeriesUnknownWhenTMDBFails(t *testing.T) {
	f := newMCP(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "down", http.StatusBadGateway) })
	f.own("DVD", movie(562, "Die Hard", 1988))
	f.inSeries(562, db.Series{ID: 1570, Name: "Die Hard Collection"})
	got := callMCP[mcpSearchOutput](f, "search_collection", map[string]any{"query": "Die Hard"})
	if len(got.Matches) != 1 || len(got.Series) != 1 || got.Series[0].Status != "unknown" || got.Series[0].Note == "" {
		t.Errorf("got %+v, want the owned movie and a series of unknown status", got)
	}
	got = callMCP[mcpSearchOutput](f, "search_collection", map[string]any{"query": "Twilight"})
	if len(got.Notes) == 0 {
		t.Error("a failed TMDB title search is not mentioned")
	}
}

func TestMCPSearchShow(t *testing.T) {
	f := newMCP(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/tv/1432" {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"id": 1432, "name": "Veronica Mars", "seasons": []map[string]any{
			{"season_number": 1, "air_date": "2004-09-22"},
			{"season_number": 2, "air_date": "2005-09-28"},
		}})
	})
	id := int64(1432)
	show := db.TitleInput{TMDBID: &id, MediaType: db.MediaTV, Title: "Veronica Mars", Seasons: []int{1}}
	f.own("DVD", show)
	search := func() mcpSeries {
		t.Helper()
		got := callMCP[mcpSearchOutput](f, "search_collection", map[string]any{"query": "veronica mars"})
		if len(got.Series) != 1 {
			t.Fatalf("series = %+v, want one", got.Series)
		}
		return got.Series[0]
	}
	if s := search(); s.Status != "incomplete" || partNames(s.Owned) != "Season 1" || partNames(s.Missing) != "Season 2" {
		t.Errorf("series = %+v, want season 2 missing", s)
	}
	show.Seasons = nil
	f.own("DVD", show)
	if s := search(); s.Status != "unknown" || s.Note == "" {
		t.Errorf("series = %+v, want unknown: a disc does not say its seasons", s)
	}
}

func TestMCPList(t *testing.T) {
	f := newMCP(t, nil)
	f.own("DVD", movie(1, "Alien", 1979))
	f.own("UHD", movie(1, "Alien", 1979))
	f.own("Blu-ray", movie(2, "Brazil", 1985))
	f.own("DVD", movie(3, "Clue", 1985))

	tests := []struct {
		args  map[string]any
		total int
		want  string
	}{
		{map[string]any{}, 3, "Alien, Brazil, Clue"},
		{map[string]any{"format": "dvd"}, 2, "Alien, Clue"},
		{map[string]any{"format": "bluray"}, 1, "Brazil"},
		{map[string]any{"format": "4K"}, 1, "Alien"},
		{map[string]any{"year_from": 1980, "year_to": 1989}, 2, "Brazil, Clue"},
		{map[string]any{"media_type": "tv"}, 0, ""},
		{map[string]any{"limit": 1, "offset": 1}, 3, "Brazil"},
		{map[string]any{"offset": 10}, 3, ""},
	}
	for _, tt := range tests {
		got := callMCP[mcpListOutput](f, "list_collection", tt.args)
		var names []string
		for _, title := range got.Titles {
			names = append(names, title.Title)
		}
		if got.Total != tt.total || strings.Join(names, ", ") != tt.want {
			t.Errorf("%v = %d %v, want %d %s", tt.args, got.Total, names, tt.total, tt.want)
		}
	}

	res, err := f.session.CallTool(context.Background(),
		&mcp.CallToolParams{Name: "list_collection", Arguments: map[string]any{"format": "VHS"}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Error("an unknown format is accepted")
	}
}

func TestMCPSearchByPerson(t *testing.T) {
	f := newMCP(t, nil)
	const (
		costner   = 1269
		spielberg = 488
		ford      = 3
		otherFord = 9999
		king      = 3027
	)
	credit := func(id int64, name, role, detail string, position int) db.Credit {
		return db.Credit{PersonID: id, Name: name, Role: role, Detail: detail, Position: position}
	}
	own := func(format string, title db.TitleInput, credits ...db.Credit) {
		t.Helper()
		f.own(format, title)
		copies, err := f.store.OwnedCopies(context.Background(), []int64{*title.TMDBID})
		if err != nil || len(copies) == 0 {
			t.Fatalf("copies = %v, %v", copies, err)
		}
		if err := f.store.SaveDetails(context.Background(), copies[0].TitleID, db.TitleDetails{Credits: credits}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	own("Blu-ray", movie(581, "Dances with Wolves", 1990),
		credit(costner, "Kevin Costner", db.RoleDirector, "Director", 0),
		credit(costner, "Kevin Costner", db.RoleActor, "Dunbar", 0))
	own("DVD", movie(619, "The Bodyguard", 1992), credit(costner, "Kevin Costner", db.RoleActor, "Frank", 0))
	own("Blu-ray", movie(85, "Raiders of the Lost Ark", 1981),
		credit(spielberg, "Steven Spielberg", db.RoleDirector, "Director", 0),
		credit(ford, "Harrison Ford", db.RoleActor, "Indiana Jones", 0))
	own("DVD", movie(424, "Schindler's List", 1993), credit(spielberg, "Steven Spielberg", db.RoleDirector, "Director", 0))
	own("DVD", movie(77, "Silent Movie", 1920), credit(otherFord, "Harrison Ford", db.RoleActor, "", 4))
	own("DVD", movie(694, "The Shining", 1980), credit(king, "Stephen King", db.RoleWriter, "Novel", 0))
	f.own("DVD", movie(5, "Not Looked Up", 2000))

	tests := []struct {
		args  map[string]any
		want  string
		notes string // expected in the notes
	}{
		{map[string]any{"director": "steven spielberg", "format": "bluray"}, "Raiders of the Lost Ark", "not known yet"},
		{map[string]any{"director": "Spielberg"}, "Raiders of the Lost Ark, Schindler's List", "taken to mean Steven Spielberg"},
		{map[string]any{"director": "Kevin Costner", "actor": "Kevin Costner"}, "Dances with Wolves", ""},
		{map[string]any{"director": "Kevin Coster", "actor": "Kevin Coster"}, "Dances with Wolves", "closest name: Kevin Costner"},
		{map[string]any{"actor": "Kevin Costner"}, "The Bodyguard, Dances with Wolves", ""},
		{map[string]any{"director": "Steven Spielberg", "actor": "Harrison Ford"}, "Raiders of the Lost Ark", "2 different people"},
		{map[string]any{"actor": "Kevin Costner, Harrison Ford"}, "", ""},
		{map[string]any{"writer": "Stephen King"}, "The Shining", ""},
		{map[string]any{"actor": "Stephen King"}, "", "Nobody credited as actor"},
		{map[string]any{"director": "Steven Spielberg", "media_type": "tv"}, "", ""},
	}
	for _, tt := range tests {
		got := callMCP[mcpPeopleOutput](f, "search_by_person", tt.args)
		var names []string
		for _, m := range got.Matches {
			names = append(names, m.Title)
		}
		slices.Sort(names)
		want := strings.Split(tt.want, ", ")
		slices.Sort(want)
		if strings.Join(names, ", ") != strings.Join(want, ", ") || got.TotalMatches != len(names) {
			t.Errorf("%v = %v, want %s", tt.args, names, tt.want)
		}
		if !strings.Contains(strings.Join(got.Notes, " "), tt.notes) {
			t.Errorf("%v: notes = %v, want %q", tt.args, got.Notes, tt.notes)
		}
	}

	got := callMCP[mcpPeopleOutput](f, "search_by_person", map[string]any{"director": "Kevin Costner", "actor": "Kevin Costner"})
	if c := got.Matches[0].Credits; len(c) != 2 || c[1].Role != db.RoleActor || c[1].Detail != "Dunbar" || c[1].Billing != 1 {
		t.Errorf("credits = %+v, want director and lead actor", c)
	}

	res, err := f.session.CallTool(context.Background(), &mcp.CallToolParams{Name: "search_by_person", Arguments: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError {
		t.Error("a search without any name is accepted")
	}
}

func TestFindPeopleAsksForFullName(t *testing.T) {
	var people []db.Person
	for i, name := range []string{"Kevin A", "Kevin B", "Kevin C", "Kevin D", "Kevin E", "Kevin F"} {
		people = append(people, db.Person{ID: int64(i + 1), Name: name})
	}
	if _, _, err := findPeople(people, "Kevin", db.RoleActor); err == nil {
		t.Error("a name shared by many people is accepted")
	}
}

func TestMatchTitles(t *testing.T) {
	titles := []mcpTitle{
		{Title: "Amélie", OriginalTitle: "Le Fabuleux Destin d'Amélie Poulain", Year: 2001},
		{Title: "Spider-Man 2", Series: "Spider-Man", Year: 2004},
		{Title: "The Italian Job", Year: 1969},
		{Title: "Up", Year: 2009},
		{Title: "Upgrade", Year: 2018},
	}
	for query, want := range map[string]string{
		"amelie":      "Amélie",
		"spiderman":   "Spider-Man 2",
		"italian job": "The Italian Job",
		"up":          "Up, Upgrade",
		"job 2003":    "",
	} {
		var got []string
		for _, m := range matchTitles(titles, query) {
			got = append(got, m.Title)
		}
		if strings.Join(got, ", ") != want {
			t.Errorf("%q = %v, want %s", query, got, want)
		}
	}
}
