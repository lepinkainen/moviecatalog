package export

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/lepinkainen/moviecatalog/internal/db"
	"github.com/lepinkainen/moviecatalog/internal/identify"
)

var testAssets = fstest.MapFS{
	"export.html":         {Data: []byte("<!doctype html><title>Movie collection</title>")},
	"assets/export-1.js":  {Data: []byte("js")},
	"assets/export-1.css": {Data: []byte("css")},
	".gitkeep":            {},
}

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

type fakeTMDB struct {
	collections map[int64]*identify.Collection
	shows       map[int64]*identify.Show
}

func (f fakeTMDB) Collection(_ context.Context, id int64) (*identify.Collection, error) {
	if c, ok := f.collections[id]; ok {
		return c, nil
	}
	return nil, identify.ErrNotFound
}

func (f fakeTMDB) Show(_ context.Context, id int64) (*identify.Show, error) {
	if s, ok := f.shows[id]; ok {
		return s, nil
	}
	return nil, identify.ErrNotFound
}

func openStore(t *testing.T) *db.Store {
	t.Helper()
	store, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func newItem(t *testing.T, store *db.Store) *db.Item {
	t.Helper()
	item, err := store.CreateItem(context.Background(), time.Now(), func(int64) ([]db.NewImage, error) {
		return []db.NewImage{{Kind: db.KindFront, Path: "images/front.jpg", ContentType: "image/jpeg"}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return item
}

func ptr[T any](v T) *T { return &v }

// seed stores Raiders on UHD (identified by the worker, with a barcode and
// notes) and on DVD (reviewed by hand), Temple of Doom still in review, one
// disc still waiting, and a hand-typed title whose name tries to break out of
// the page.
func seed(t *testing.T, store *db.Store) {
	t.Helper()
	ctx := context.Background()
	raiders := db.TitleInput{TMDBID: ptr(int64(85)), MediaType: db.MediaMovie, Title: "Raiders of the Lost Ark",
		Year: ptr(1981), PosterPath: ptr("/r.jpg")}

	uhd := newItem(t, store)
	if err := store.SaveIdentification(ctx, uhd.ID, uhd.Revision, db.Identification{
		Format: "UHD", Barcode: "5051892000001", Confidence: "high", Notes: "secret shelf note",
		Titles: []db.TitleInput{raiders},
	}); err != nil {
		t.Fatal(err)
	}

	dvd := newItem(t, store)
	if err := store.ApplyReview(ctx, dvd.ID, db.ItemEdit{Format: ptr("DVD"), Notes: ptr("another note"),
		Titles: &[]db.TitleInput{raiders}}); err != nil {
		t.Fatal(err)
	}

	review := newItem(t, store)
	if err := store.SaveIdentification(ctx, review.ID, review.Revision, db.Identification{
		Format: "Blu-ray", Confidence: "low", ReviewReasons: []string{"low confidence"},
		Titles: []db.TitleInput{{TMDBID: ptr(int64(87)), MediaType: db.MediaMovie, Title: "Indiana Jones and the Temple of Doom"}},
	}); err != nil {
		t.Fatal(err)
	}

	newItem(t, store) // waiting for identification

	// Veronica Mars season 1.
	vm := newItem(t, store)
	if err := store.ApplyReview(ctx, vm.ID, db.ItemEdit{Format: ptr("DVD"),
		Titles: &[]db.TitleInput{{TMDBID: ptr(int64(1432)), MediaType: db.MediaTV, Title: "Veronica Mars", Seasons: []int{1}}}}); err != nil {
		t.Fatal(err)
	}

	odd := newItem(t, store)
	if err := store.ApplyReview(ctx, odd.ID, db.ItemEdit{Format: ptr("Blu-ray"),
		Titles: &[]db.TitleInput{{MediaType: db.MediaMovie, Title: "</script><script>alert(1)</script>"}}}); err != nil {
		t.Fatal(err)
	}

	// The details finder has filed every Raiders title under Indiana Jones.
	all, err := store.ListItems(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range all {
		for _, ti := range it.Titles {
			if ti.TMDBID != nil && *ti.TMDBID == 85 {
				if err := store.SaveDetails(ctx, ti.ID, db.TitleDetails{Series: &db.Series{ID: 84, Name: "Indiana Jones"}}, time.Now()); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}

var indy = fakeTMDB{
	collections: map[int64]*identify.Collection{84: {ID: 84, Name: "Indiana Jones Collection", Parts: []identify.CollectionPart{
		{ID: 87, Title: "Indiana Jones and the Temple of Doom", ReleaseDate: "1984-05-23", Year: ptr(1984)},
		{ID: 85, Title: "Raiders of the Lost Ark", ReleaseDate: "1981-06-12", Year: ptr(1981)},
	}}},
	shows: map[int64]*identify.Show{1432: {ID: 1432, Name: "Veronica Mars", Status: "Ended", Seasons: []identify.ShowSeason{
		{Number: 1, Name: "Season 1", AirDate: "2004-09-22"},
		{Number: 2, Name: "Season 2", AirDate: "2005-09-28"},
	}}},
}

func readData(t *testing.T, dir string) (Data, string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, dataFile))
	if err != nil {
		t.Fatal(err)
	}
	var data Data
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	return data, string(raw)
}

func TestRun(t *testing.T) {
	store := openStore(t)
	seed(t, store)
	dir := filepath.Join(t.TempDir(), "site")
	now := time.Date(2026, 11, 12, 12, 0, 0, 0, time.UTC)

	sum, err := Run(context.Background(), store, testAssets,
		Options{Dir: dir, Title: "My discs", TMDB: indy, Now: now}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	page, err := os.ReadFile(filepath.Join(dir, indexFile))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), `property="og:title" content="My discs"`) {
		t.Fatal("export did not write preview metadata")
	}
	if sum != (Summary{Items: 4, Titles: 3, Series: 1, Shows: 1}) {
		t.Errorf("summary = %+v", sum)
	}

	for _, name := range []string{"index.html", "data.json", "assets/export-1.js", "assets/export-1.css"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, name := range []string{"export.html", ".gitkeep"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			t.Errorf("%s should not be written", name)
		}
	}

	data, raw := readData(t, dir)
	if data.Title != "My discs" || data.GeneratedAt != "2026-11-12T12:00:00Z" {
		t.Errorf("title, generated_at = %q, %q", data.Title, data.GeneratedAt)
	}
	// Only identified discs: both Raiders, Veronica Mars and the hand-typed one.
	if len(data.Items) != 4 {
		t.Fatalf("items = %+v, want 4", data.Items)
	}
	for _, it := range data.Items {
		if it.Status != db.StatusIdentified {
			t.Errorf("item %d status = %q", it.ID, it.Status)
		}
		if len(it.CapturedAt) != len("2006-01-02") {
			t.Errorf("captured_at = %q, want a date only", it.CapturedAt)
		}
	}
	for _, leak := range []string{"5051892000001", "secret shelf note", "another note", "images/",
		"barcode", "notes", "confidence", "review_reason", "\"images\"", "\"wanted\":true"} {
		if strings.Contains(raw, leak) {
			t.Errorf("data.json contains %q:\n%s", leak, raw)
		}
	}
	// Go's encoder escapes <, > and &, so nothing in the data reads as markup.
	if strings.Contains(raw, "<") {
		t.Errorf("data.json has an unescaped <:\n%s", raw)
	}

	s, ok := data.Series[84]
	if !ok {
		t.Fatalf("series = %+v, want 84", data.Series)
	}
	if s.Name != "Indiana Jones" || len(s.Parts) != 2 || s.Parts[0].TMDBID != 85 {
		t.Fatalf("series 84 = %+v", s)
	}
	if len(s.Parts[0].Copies) != 2 || s.Parts[0].TitleID == nil {
		t.Errorf("Raiders = %+v, want two copies and a title", s.Parts[0])
	}
	// Temple of Doom is in review, so the site says it is not owned.
	if temple := s.Parts[1]; len(temple.Copies) != 0 || temple.TitleID != nil {
		t.Errorf("Temple of Doom = %+v, want no copies", temple)
	}

	// The seasons come along.
	var seasons []int
	for _, it := range data.Items {
		for _, ti := range it.Titles {
			if ti.MediaType == db.MediaTV {
				seasons = ti.Seasons
			}
		}
	}
	if len(seasons) != 1 || seasons[0] != 1 {
		t.Errorf("Veronica Mars seasons = %v, want [1]", seasons)
	}
	show, ok := data.Shows[1432]
	if !ok || len(show.Seasons) != 2 || len(show.Seasons[0].Copies) != 1 || len(show.Seasons[1].Copies) != 0 {
		t.Errorf("shows = %+v, want Veronica Mars with season 1 owned", data.Shows)
	}
}

func TestRunWithoutTMDB(t *testing.T) {
	store := openStore(t)
	seed(t, store)
	dir := t.TempDir()

	sum, err := Run(context.Background(), store, testAssets, Options{Dir: dir, Now: time.Now()}, quiet)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Series != 0 {
		t.Errorf("series = %d, want 0", sum.Series)
	}
	data, _ := readData(t, dir)
	// Series names still come along for grouping and search.
	named := false
	for _, it := range data.Items {
		for _, ti := range it.Titles {
			named = named || (ti.Series != nil && ti.Series.Name == "Indiana Jones")
		}
	}
	if !named {
		t.Errorf("no title carries the series name: %+v", data.Items)
	}
}

func TestRunReplacesEarlierExport(t *testing.T) {
	store := openStore(t)
	dir := t.TempDir()
	write := func(name string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("index.html")
	write("data.json")
	write("assets/export-old.js")
	write("CNAME")
	write("robots.txt")

	if _, err := Run(context.Background(), store, testAssets, Options{Dir: dir, Now: time.Now()}, quiet); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "assets/export-old.js")); err == nil {
		t.Error("old asset was kept")
	}
	for _, name := range []string{"CNAME", "robots.txt"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s was removed: %v", name, err)
		}
	}
}

func TestRunRefusesForeignSite(t *testing.T) {
	store := openStore(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("someone else's"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Run(context.Background(), store, testAssets, Options{Dir: dir, Now: time.Now()}, quiet)
	if err == nil {
		t.Fatal("export overwrote a page it did not write")
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "index.html")); string(got) != "someone else's" {
		t.Errorf("index.html = %q", got)
	}
}

func TestRunNeedsBuiltPage(t *testing.T) {
	store := openStore(t)
	_, err := Run(context.Background(), store, fstest.MapFS{".gitkeep": {}}, Options{Dir: t.TempDir(), Now: time.Now()}, quiet)
	if err == nil || !strings.Contains(err.Error(), "not built") {
		t.Errorf("err = %v, want a not-built error", err)
	}
}

func TestPreviewHTML(t *testing.T) {
	poster := "/poster.jpg"
	data := &Data{Title: "My <discs> & movies", Items: []Item{{Titles: []Title{{Title: "A movie", MediaType: db.MediaMovie, PosterPath: &poster}}}}}
	page := previewHTML([]byte("<head><title>Movie collection</title></head>"), data, "https://example.com/movies/?a=1&b=2")
	for _, want := range []string{
		"<title>My &lt;discs&gt; &amp; movies</title>",
		`property="og:title" content="My &lt;discs&gt; &amp; movies"`,
		`property="og:url" content="https://example.com/movies/?a=1&amp;b=2"`,
		`property="og:image" content="https://image.tmdb.org/t/p/w500/poster.jpg"`,
		"collection of 1 discs",
	} {
		if !strings.Contains(string(page), want) {
			t.Errorf("missing %q in %s", want, page)
		}
	}
	empty := string(previewHTML([]byte("<title>Movie collection</title>"), &Data{Title: "Empty"}, ""))
	if strings.Contains(empty, "og:image") || strings.Contains(empty, "og:url") {
		t.Fatal("empty collection has image or URL metadata")
	}
	if !strings.Contains(empty, "collection of 0 discs") {
		t.Fatal("missing empty collection description")
	}
}

func TestInvalidPreviewURL(t *testing.T) {
	for _, u := range []string{"relative/path", "javascript:alert(1)", "https://example.com/#movie", "https://user:pass@example.com"} {
		_, err := Run(context.Background(), nil, testAssets, Options{URL: u}, quiet)
		if err == nil {
			t.Errorf("accepted %q", u)
		}
	}
}

func TestRandomPoster(t *testing.T) {
	a, b, tv, invalid := "/a.jpg", "/b.jpg", "/tv.jpg", "/"
	data := &Data{Items: []Item{{Titles: []Title{
		{Title: "A", MediaType: db.MediaMovie, PosterPath: &a},
		{Title: "A duplicate", MediaType: db.MediaMovie, PosterPath: &a},
		{Title: "TV", MediaType: db.MediaTV, PosterPath: &tv},
		{Title: "Missing", MediaType: db.MediaMovie},
		{Title: "Invalid", MediaType: db.MediaMovie, PosterPath: &invalid},
		{Title: "B", MediaType: db.MediaMovie, PosterPath: &b},
	}}}}
	for index, want := range []string{"A", "B"} {
		got := randomPoster(data, func(n int) int {
			if n != 2 {
				t.Fatalf("candidate count = %d, want 2", n)
			}
			return index
		})
		if got == nil || got.Title != want {
			t.Fatalf("choice %d = %v, want %s", index, got, want)
		}
	}
	if got := randomPoster(&Data{}, func(int) int { t.Fatal("random called without posters"); return 0 }); got != nil {
		t.Fatal("empty collection returned a poster")
	}
}
