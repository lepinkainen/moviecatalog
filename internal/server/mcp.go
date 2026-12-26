package server

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/text/unicode/norm"

	"github.com/lepinkainen/moviecatalog/internal/db"
	"github.com/lepinkainen/moviecatalog/internal/series"
)

// The MCP endpoint lets an AI assistant answer questions about the collection.
// It is read only: every tool only looks things up, and tools that change the
// catalogue or the wishlist do not belong here.

const (
	// Result sizes are capped to keep answers small enough for a model's context.
	mcpMaxMatches = 25
	mcpMaxSeries  = 5
	mcpPageSize   = 100
	// mcpTMDBResults is how many TMDB hits per media type are checked for
	// ownership when no owned title matches by name.
	mcpTMDBResults = 5
)

const mcpInstructions = `Read-only access to the user's collection of movies and TV series on physical disc (DVD, Blu-ray, UHD).
Use search_collection for "do I own X" and "do I have the whole X series", search_by_person for actors, directors and writers, and list_collection to browse or count.
Only discs are covered, not streaming or digital copies.`

type mcpSearchInput struct {
	Query string `json:"query" jsonschema:"movie, TV series or movie series name, optionally with a release year; leave out words like 'series' or 'collection'"`
}

type mcpSearchOutput struct {
	// Matches are owned titles only.
	Matches      []mcpTitle  `json:"matches" jsonschema:"owned titles matching the query; empty when none are owned"`
	TotalMatches int         `json:"total_matches"`
	Series       []mcpSeries `json:"series" jsonschema:"for each series among the matches, what is owned and what is missing"`
	Notes        []string    `json:"notes,omitempty" jsonschema:"caveats about this result"`
}

type mcpListInput struct {
	MediaType string `json:"media_type,omitempty" jsonschema:"movie or tv; omit for both"`
	Format    string `json:"format,omitempty" jsonschema:"DVD, Blu-ray or UHD (4K); omit for all"`
	YearFrom  int    `json:"year_from,omitempty" jsonschema:"earliest release year"`
	YearTo    int    `json:"year_to,omitempty" jsonschema:"latest release year"`
	Limit     int    `json:"limit,omitempty" jsonschema:"titles to return, at most 100 (the default)"`
	Offset    int    `json:"offset,omitempty" jsonschema:"titles to skip, for the next page"`
}

type mcpListOutput struct {
	Total  int        `json:"total" jsonschema:"how many owned titles match the filters, on all pages"`
	Titles []mcpTitle `json:"titles"`
	Notes  []string   `json:"notes,omitempty"`
}

// mcpTitle is an owned movie or TV series.
type mcpTitle struct {
	Title         string   `json:"title"`
	OriginalTitle string   `json:"original_title,omitempty"`
	Year          int      `json:"year,omitempty"`
	MediaType     string   `json:"media_type"`
	Formats       []string `json:"formats" jsonschema:"formats owned, best first"`
	Discs         int      `json:"discs" jsonschema:"how many separate releases on the shelf hold it"`
	Series        string   `json:"series,omitempty"`
	Seasons       []int    `json:"seasons,omitempty" jsonschema:"seasons owned, for TV series"`

	id       int64
	tmdbID   *int64
	seriesID int64
}

// mcpSeries says how complete a movie series or TV series is.
type mcpSeries struct {
	Name      string `json:"name"`
	MediaType string `json:"media_type"`
	Status    string `json:"status" jsonschema:"complete, incomplete, or unknown when it could not be determined"`
	// Owned, Missing and Upcoming are in release order.
	Owned    []mcpPart `json:"owned,omitempty"`
	Missing  []mcpPart `json:"missing,omitempty" jsonschema:"released but not owned"`
	Upcoming []mcpPart `json:"upcoming,omitempty" jsonschema:"announced but not released; does not count as missing"`
	Note     string    `json:"note,omitempty"`
}

// mcpPart is a movie of a series or a season of a show.
type mcpPart struct {
	Title   string   `json:"title"`
	Year    int      `json:"year,omitempty"`
	Formats []string `json:"formats,omitempty"`
}

// mcpHandler serves the MCP tools over streamable HTTP. It is stateless, so
// clients survive a restart of this server.
func (s *Server) mcpHandler() http.Handler {
	srv := mcp.NewServer(&mcp.Implementation{Name: "moviecatalog", Version: "1.0.0"},
		&mcp.ServerOptions{Instructions: mcpInstructions})
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}
	mcp.AddTool(srv, &mcp.Tool{
		Name: "search_collection",
		Description: "Check whether the user owns a movie, TV series or movie series on disc. " +
			"Returns owned titles with their formats and, for each series they belong to, which movies or seasons are owned and missing. " +
			"No matches means it is not owned; if the name may differ, try a shorter or the original title before saying so.",
		Annotations: readOnly,
	}, s.mcpSearch)
	mcp.AddTool(srv, &mcp.Tool{
		Name: "list_collection",
		Description: "List or count the movies and TV series the user owns on disc, in title order, " +
			"filtered by format, type and release year. To look for a name, use search_collection.",
		Annotations: readOnly,
	}, s.mcpList)
	mcp.AddTool(srv, &mcp.Tool{
		Name: "search_by_person",
		Description: "Find the movies and TV series the user owns on disc by actor, director or writer. " +
			"Give the same name as actor and director for titles someone both directed and acted in. " +
			"Returns each title with its formats and the person's part in it.",
		Annotations: readOnly,
	}, s.mcpPeople)
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, Logger: s.log})
}

func (s *Server) mcpSearch(ctx context.Context, _ *mcp.CallToolRequest, in mcpSearchInput) (*mcp.CallToolResult, mcpSearchOutput, error) {
	out := mcpSearchOutput{Matches: []mcpTitle{}, Series: []mcpSeries{}}
	if len(searchWords(in.Query)) == 0 {
		return nil, out, fmt.Errorf("query must contain a title")
	}
	titles, notes, err := s.ownedTitles(ctx)
	if err != nil {
		return nil, out, err
	}
	out.Notes = notes

	matches := matchTitles(titles, in.Query)
	if len(matches) == 0 && s.tmdb != nil {
		// TMDB also knows translated and alternative titles.
		matches, err = s.matchThroughTMDB(ctx, titles, in.Query)
		if err != nil {
			s.log.Warn("mcp: tmdb search", "error", err)
			out.Notes = append(out.Notes, "Alternative and translated titles could not be checked (TMDB search failed).")
		} else if len(matches) > 0 {
			out.Notes = append(out.Notes, "No owned title has this name. The matches come from a TMDB search and may be a different movie or series.")
		}
	}
	out.TotalMatches = len(matches)

	type key struct {
		mediaType string
		id        int64
	}
	seen := map[key]bool{}
	for _, t := range matches {
		k := key{t.MediaType, t.seriesID}
		if t.MediaType == db.MediaTV && t.tmdbID != nil {
			k.id = *t.tmdbID
		}
		if k.id == 0 || seen[k] {
			continue
		}
		seen[k] = true
		if len(out.Series) == mcpMaxSeries {
			continue
		}
		if t.MediaType == db.MediaTV {
			out.Series = append(out.Series, s.mcpShow(ctx, k.id, t.Title))
		} else {
			out.Series = append(out.Series, s.mcpMovieSeries(ctx, k.id, t.Series))
		}
	}
	if n := len(seen) - len(out.Series); n > 0 {
		out.Notes = append(out.Notes, fmt.Sprintf("%d more series are not shown; use a more specific query.", n))
	}
	if len(matches) > mcpMaxMatches {
		matches = matches[:mcpMaxMatches]
		out.Notes = append(out.Notes, fmt.Sprintf("Only the first %d matches are shown; use a more specific query.", mcpMaxMatches))
	}
	out.Matches = append(out.Matches, matches...)
	return nil, out, nil
}

func (s *Server) mcpList(ctx context.Context, _ *mcp.CallToolRequest, in mcpListInput) (*mcp.CallToolResult, mcpListOutput, error) {
	out := mcpListOutput{Titles: []mcpTitle{}}
	filter, err := newMCPFilter(in.MediaType, in.Format)
	if err != nil {
		return nil, out, err
	}
	if in.Limit < 0 || in.Offset < 0 {
		return nil, out, fmt.Errorf("limit and offset must not be negative")
	}
	if in.Limit == 0 || in.Limit > mcpPageSize {
		in.Limit = mcpPageSize
	}
	titles, notes, err := s.ownedTitles(ctx)
	if err != nil {
		return nil, out, err
	}
	out.Notes = notes
	titles = slices.DeleteFunc(titles, func(t mcpTitle) bool {
		return !filter.matches(t) ||
			in.YearFrom != 0 && t.Year < in.YearFrom ||
			in.YearTo != 0 && (t.Year == 0 || t.Year > in.YearTo)
	})
	out.Total = len(titles)
	start := min(in.Offset, len(titles))
	end := start + min(in.Limit, len(titles)-start)
	out.Titles = append(out.Titles, titles[start:end]...)
	return nil, out, nil
}

// mcpFilter selects titles by media type and format; empty fields match all.
type mcpFilter struct{ mediaType, format string }

// newMCPFilter checks the arguments, accepting spellings such as "bluray" and "4K".
func newMCPFilter(mediaType, format string) (mcpFilter, error) {
	if mediaType != "" && mediaType != db.MediaMovie && mediaType != db.MediaTV {
		return mcpFilter{}, fmt.Errorf("media_type must be %s or %s", db.MediaMovie, db.MediaTV)
	}
	if format != "" {
		plain := func(s string) string { return strings.Join(searchWords(s), "") }
		want := plain(format)
		if want == "4k" {
			want = "uhd"
		}
		i := slices.IndexFunc(db.Formats, func(f string) bool { return plain(f) == want })
		if i < 0 {
			return mcpFilter{}, fmt.Errorf("format must be one of %s", strings.Join(db.Formats, ", "))
		}
		format = db.Formats[i]
	}
	return mcpFilter{mediaType, format}, nil
}

func (f mcpFilter) matches(t mcpTitle) bool {
	return (f.mediaType == "" || t.MediaType == f.mediaType) &&
		(f.format == "" || slices.Contains(t.Formats, f.format))
}

// ownedTitles returns every title on the shelf once, in title order. Items
// still waiting for identification are left out, as in the library, and
// counted in a note.
func (s *Server) ownedTitles(ctx context.Context) ([]mcpTitle, []string, error) {
	items, err := s.store.ListItems(ctx)
	if err != nil {
		s.log.Error("mcp: list items", "error", err)
		return nil, nil, fmt.Errorf("could not read the collection")
	}
	byID := map[int64]*mcpTitle{}
	waiting := 0
	for _, item := range items {
		if item.Status == db.StatusCaptured {
			waiting++
			continue
		}
		for _, t := range item.Titles {
			o := byID[t.ID]
			if o == nil {
				o = &mcpTitle{Title: t.Title, Year: deref(t.Year), MediaType: t.MediaType, Formats: []string{},
					id: t.ID, tmdbID: t.TMDBID}
				if orig := deref(t.OriginalTitle); orig != t.Title {
					o.OriginalTitle = orig
				}
				if t.Series != nil {
					o.Series, o.seriesID = t.Series.Name, t.Series.ID
				}
				byID[t.ID] = o
			}
			o.Discs++
			o.Formats = addFormat(o.Formats, item.Format)
			o.Seasons = append(o.Seasons, t.Seasons...)
		}
	}
	titles := make([]mcpTitle, 0, len(byID))
	for _, t := range byID {
		slices.Sort(t.Seasons)
		t.Seasons = slices.Compact(t.Seasons)
		titles = append(titles, *t)
	}
	slices.SortFunc(titles, func(a, b mcpTitle) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)),
			cmp.Compare(a.Year, b.Year), cmp.Compare(a.id, b.id))
	})
	var notes []string
	if waiting > 0 {
		notes = append(notes, fmt.Sprintf("Discs not identified yet, so not included: %d.", waiting))
	}
	return titles, notes, nil
}

// matchThroughTMDB returns the owned titles among TMDB's best hits for a query.
func (s *Server) matchThroughTMDB(ctx context.Context, titles []mcpTitle, query string) ([]mcpTitle, error) {
	var matches []mcpTitle
	for _, mediaType := range []string{db.MediaMovie, db.MediaTV} {
		found, err := s.tmdb.Search(ctx, mediaType, query, nil)
		if err != nil {
			return nil, err
		}
		for _, c := range found[:min(len(found), mcpTMDBResults)] {
			for _, t := range titles {
				if t.MediaType == mediaType && t.tmdbID != nil && *t.tmdbID == c.ID {
					matches = append(matches, t)
				}
			}
		}
	}
	return matches, nil
}

// mcpMovieSeries says which movies of a TMDB collection are owned.
func (s *Server) mcpMovieSeries(ctx context.Context, id int64, name string) mcpSeries {
	out := mcpSeries{Name: name, MediaType: db.MediaMovie, Status: "unknown"}
	if s.tmdb == nil {
		out.Note = "The movies of the series are not known (TMDB is not configured)."
		return out
	}
	now := time.Now()
	collection, err := s.series.get(ctx, id, now, s.tmdb.Collection)
	var built series.Series
	if err == nil {
		built, err = series.Build(ctx, s.store, collection, now)
	}
	if err != nil {
		s.log.Error("mcp: series", "id", id, "error", err)
		out.Note = "The movies of the series could not be loaded."
		return out
	}
	for _, p := range built.Parts {
		out.add(p.Title, p.Year, p.Released, p.Copies)
	}
	out.setStatus()
	return out
}

// mcpShow says which seasons of a TV series are owned.
func (s *Server) mcpShow(ctx context.Context, id int64, name string) mcpSeries {
	out := mcpSeries{Name: name, MediaType: db.MediaTV, Status: "unknown"}
	if s.tmdb == nil {
		out.Note = "The seasons of the series are not known (TMDB is not configured)."
		return out
	}
	now := time.Now()
	show, err := s.shows.get(ctx, id, now, s.tmdb.Show)
	var built series.Show
	if err == nil {
		built, err = series.BuildShow(ctx, s.store, show, now)
	}
	if err != nil {
		s.log.Error("mcp: show", "id", id, "error", err)
		out.Note = "The seasons of the series could not be loaded."
		return out
	}
	for _, season := range built.Seasons {
		title := fmt.Sprintf("Season %d", season.Number)
		if season.Number == 0 {
			title = "Specials"
		}
		out.add(title, season.Year, season.Released, season.Copies)
	}
	out.setStatus()
	if len(built.Unsorted) > 0 && len(out.Missing) > 0 {
		// The seasons listed as missing may be on those discs.
		out.Status = "unknown"
		out.Note = fmt.Sprintf("Owned discs that do not say which seasons they hold: %d. Seasons listed as missing may be on them.", len(built.Unsorted))
	}
	return out
}

func (m *mcpSeries) add(title string, year *int, released bool, copies []db.OwnedCopy) {
	part := mcpPart{Title: title, Year: deref(year)}
	for _, c := range copies {
		part.Formats = addFormat(part.Formats, c.Format)
	}
	switch {
	case len(copies) > 0:
		m.Owned = append(m.Owned, part)
	case released:
		m.Missing = append(m.Missing, part)
	default:
		m.Upcoming = append(m.Upcoming, part)
	}
}

func (m *mcpSeries) setStatus() {
	m.Status = "complete"
	if len(m.Missing) > 0 {
		m.Status = "incomplete"
	}
}

// addFormat adds a disc's format to a list without duplicates, best first.
func addFormat(formats []string, format *string) []string {
	if format == nil || slices.Contains(formats, *format) {
		return formats
	}
	formats = append(formats, *format)
	// db.Formats goes from worst to best.
	slices.SortFunc(formats, func(a, b string) int {
		return slices.Index(db.Formats, b) - slices.Index(db.Formats, a)
	})
	return formats
}

// matchTitles returns the titles matching a query, exact names first and
// otherwise in the given order. Every word of the query must start a word of
// the title, original title, series name or year. Spacing and punctuation may
// also differ ("spiderman" finds "Spider-Man").
func matchTitles(titles []mcpTitle, query string) []mcpTitle {
	words := searchWords(query)
	joined := strings.Join(words, "")
	var exact, rest []mcpTitle
	for _, t := range titles {
		var have []string
		isExact, runTogether := false, false
		for _, name := range []string{t.Title, t.OriginalTitle, t.Series} {
			nameWords := searchWords(name)
			have = append(have, nameWords...)
			nameJoined := strings.Join(nameWords, "")
			isExact = isExact || nameJoined == joined
			runTogether = runTogether || strings.HasPrefix(nameJoined, joined)
		}
		if t.Year != 0 {
			have = append(have, fmt.Sprint(t.Year))
		}
		all := !slices.ContainsFunc(words, func(w string) bool {
			return !slices.ContainsFunc(have, func(h string) bool { return strings.HasPrefix(h, w) })
		})
		switch {
		case isExact:
			exact = append(exact, t)
		case all || runTogether:
			rest = append(rest, t)
		}
	}
	return append(exact, rest...)
}

// searchWords splits a name into lower-case words without accents.
func searchWords(s string) []string {
	var b strings.Builder
	for _, r := range norm.NFD.String(strings.ToLower(strings.ReplaceAll(s, "&", " and "))) {
		// Accents are separate marks after NFD; apostrophes do not split words.
		if !unicode.Is(unicode.Mn, r) && r != '\'' && r != '’' {
			b.WriteRune(r)
		}
	}
	return strings.FieldsFunc(b.String(), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func deref[T any](p *T) T {
	if p == nil {
		var zero T
		return zero
	}
	return *p
}
