package server

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lepinkainen/moviecatalog/internal/db"
)

const (
	mcpMaxPersonTitles = 50
	// mcpMaxPeople is how many people one incomplete name may stand for.
	mcpMaxPeople = 5
)

type mcpPeopleInput struct {
	Actor     string `json:"actor,omitempty" jsonschema:"full name of someone in the cast; separate several with commas to require all of them"`
	Director  string `json:"director,omitempty" jsonschema:"full name of the director; separate several with commas to require all of them"`
	Writer    string `json:"writer,omitempty" jsonschema:"full name of a writer, including the author of the source novel or comic; separate several with commas to require all of them"`
	MediaType string `json:"media_type,omitempty" jsonschema:"movie or tv; omit for both"`
	Format    string `json:"format,omitempty" jsonschema:"DVD, Blu-ray or UHD (4K); omit for all"`
}

type mcpPeopleOutput struct {
	People       []mcpPerson      `json:"people" jsonschema:"who the names were taken to mean"`
	Matches      []mcpPersonTitle `json:"matches" jsonschema:"owned titles where every given person has the given role"`
	TotalMatches int              `json:"total_matches"`
	Notes        []string         `json:"notes,omitempty" jsonschema:"caveats about this result"`
}

type mcpPerson struct {
	Name   string `json:"name"`
	Role   string `json:"role"`
	TMDBID int64  `json:"tmdb_id"`
}

type mcpPersonTitle struct {
	mcpTitle
	Credits []mcpCredit `json:"credits" jsonschema:"the given people's roles in this title"`
}

type mcpCredit struct {
	Person   string `json:"person"`
	PersonID int64  `json:"person_tmdb_id"`
	Role     string `json:"role"`
	Detail   string `json:"detail,omitempty" jsonschema:"the character played, or the writing jobs"`
	Billing  int    `json:"billing,omitempty" jsonschema:"for actors: place in the cast list, 1 is the lead; high numbers are small parts"`
	Episodes int    `json:"episodes,omitempty" jsonschema:"for TV series: number of episodes"`
}

func (s *Server) mcpPeople(ctx context.Context, _ *mcp.CallToolRequest, in mcpPeopleInput) (*mcp.CallToolResult, mcpPeopleOutput, error) {
	out := mcpPeopleOutput{People: []mcpPerson{}, Matches: []mcpPersonTitle{}}
	filter, err := newMCPFilter(in.MediaType, in.Format)
	if err != nil {
		return nil, out, err
	}

	// credits holds, for the titles matching every name so far, the credits found.
	var credits map[int64][]mcpCredit
	for _, q := range []struct{ role, names string }{
		{db.RoleDirector, in.Director}, {db.RoleActor, in.Actor}, {db.RoleWriter, in.Writer},
	} {
		var people []db.Person
		for _, name := range strings.Split(q.names, ",") {
			if len(searchWords(name)) == 0 {
				continue
			}
			if people == nil {
				if people, err = s.store.PeopleInRole(ctx, q.role); err != nil {
					return nil, out, s.mcpInternal("people", err)
				}
			}
			found, note, err := findPeople(people, strings.TrimSpace(name), q.role)
			if err != nil {
				return nil, out, err
			}
			if note != "" {
				out.Notes = append(out.Notes, note)
			}
			byTitle := map[int64][]mcpCredit{}
			for _, p := range found {
				out.People = append(out.People, mcpPerson{Name: p.Name, Role: q.role, TMDBID: p.ID})
				theirs, err := s.store.CreditsOf(ctx, p.ID, q.role)
				if err != nil {
					return nil, out, s.mcpInternal("credits", err)
				}
				for titleID, c := range theirs {
					credit := mcpCredit{Person: c.Name, PersonID: c.PersonID, Role: c.Role, Detail: c.Detail, Episodes: deref(c.Episodes)}
					if c.Role == db.RoleActor {
						credit.Billing = c.Position + 1
					}
					byTitle[titleID] = append(byTitle[titleID], credit)
				}
			}
			if credits != nil {
				for titleID, more := range byTitle {
					if have, ok := credits[titleID]; ok {
						byTitle[titleID] = append(slices.Clone(have), more...)
					} else {
						delete(byTitle, titleID)
					}
				}
			}
			credits = byTitle
		}
	}
	if credits == nil {
		return nil, out, fmt.Errorf("give at least one of actor, director or writer")
	}

	titles, notes, err := s.ownedTitles(ctx)
	if err != nil {
		return nil, out, err
	}
	out.Notes = append(out.Notes, notes...)
	unchecked, err := s.store.UncheckedOwned(ctx)
	if err != nil {
		return nil, out, s.mcpInternal("unchecked titles", err)
	}
	if unchecked > 0 {
		out.Notes = append(out.Notes, fmt.Sprintf("Owned titles whose cast and crew are not known yet, so may be missing here: %d.", unchecked))
	}
	for _, t := range titles {
		if c, ok := credits[t.id]; ok && filter.matches(t) {
			out.Matches = append(out.Matches, mcpPersonTitle{t, c})
		}
	}
	out.TotalMatches = len(out.Matches)
	if len(out.Matches) > mcpMaxPersonTitles {
		out.Matches = out.Matches[:mcpMaxPersonTitles]
		out.Notes = append(out.Notes, fmt.Sprintf("Only the first %d matches are shown; filter by format or media_type.", mcpMaxPersonTitles))
	}
	return nil, out, nil
}

// mcpInternal logs an error and returns what the client is told about it.
func (s *Server) mcpInternal(what string, err error) error {
	s.log.Error("mcp: "+what, "error", err)
	return fmt.Errorf("could not read the collection")
}

// findPeople returns the people a name stands for: everyone with exactly that
// name, or else those whose name has all its words, or else the closest
// spelling. note says so when it is not one exact match.
func findPeople(people []db.Person, name, role string) (found []db.Person, note string, err error) {
	words := searchWords(name)
	joined := strings.Join(words, "")
	// A short name is a different name after two changes.
	best := 2
	if len([]rune(joined)) < 8 {
		best = 1
	}
	var partial, close []db.Person
	for _, p := range people {
		have := searchWords(p.Name)
		haveJoined := strings.Join(have, "")
		if haveJoined == joined {
			found = append(found, p)
			continue
		}
		if !slices.ContainsFunc(words, func(w string) bool { return !slices.Contains(have, w) }) {
			partial = append(partial, p)
		}
		if d := editDistance(joined, haveJoined, best); d < best {
			best, close = d, []db.Person{p}
		} else if d == best {
			close = append(close, p)
		}
	}
	switch {
	case len(found) == 1:
	case len(found) > 1:
		note = fmt.Sprintf("%d different people credited as %s are named %s; person_tmdb_id tells them apart.", len(found), role, name)
	case len(partial) > mcpMaxPeople:
		return nil, "", fmt.Errorf("%q could be any of %d people, such as %s; give the full name",
			name, len(partial), personNames(partial[:mcpMaxPeople]))
	case len(partial) > 0:
		found = partial
		note = fmt.Sprintf("%q was taken to mean %s.", name, personNames(found))
	case len(close) > 0 && len(close) <= mcpMaxPeople:
		found = close
		note = fmt.Sprintf("Nobody credited as %s is named %q; showing the closest name: %s.", role, name, personNames(found))
	default:
		note = fmt.Sprintf("Nobody credited as %s in the collection is named %q.", role, name)
	}
	return found, note, nil
}

func personNames(people []db.Person) string {
	names := make([]string, len(people))
	for i, p := range people {
		names[i] = p.Name
	}
	return strings.Join(names, ", ")
}

// editDistance returns the Levenshtein distance between two strings, or
// limit+1 when it is more than limit.
func editDistance(a, b string, limit int) int {
	x, y := []rune(a), []rune(b)
	if len(x)-len(y) > limit || len(y)-len(x) > limit {
		return limit + 1
	}
	row := make([]int, len(y)+1)
	for j := range row {
		row[j] = j
	}
	for i := range x {
		diagonal := row[0]
		row[0] = i + 1
		for j := range y {
			cost := diagonal
			if x[i] != y[j] {
				cost++
			}
			diagonal = row[j+1]
			row[j+1] = min(cost, row[j+1]+1, row[j]+1)
		}
	}
	return min(row[len(y)], limit+1)
}
