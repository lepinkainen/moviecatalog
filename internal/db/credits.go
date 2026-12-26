package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Roles of a credit.
const (
	RoleActor    = "actor"
	RoleDirector = "director"
	RoleWriter   = "writer"
)

// Credit is one person's role in a title.
type Credit struct {
	PersonID int64 // TMDB person id
	Name     string
	Role     string
	// Detail is the character played, or the writing jobs.
	Detail string
	// Position orders the credits of a role; for actors 0 is the lead.
	Position int
	// Episodes is how many episodes of a TV series; nil for movies.
	Episodes *int
}

// TitleDetails is what TMDB knows about a title beyond its search result.
type TitleDetails struct {
	// Series is nil when a movie is in no collection, and for TV series.
	Series *Series
	// Credits holds at most one credit per person and role.
	Credits []Credit
}

// UncheckedTitle is a matched title whose TMDB details have not been looked up yet.
type UncheckedTitle struct {
	TitleID   int64
	TMDBID    int64
	MediaType string
}

// NextUncheckedTitle returns a matched title whose details have not been
// looked up yet, or ErrNotFound when there is none.
func (s *Store) NextUncheckedTitle(ctx context.Context) (*UncheckedTitle, error) {
	var t UncheckedTitle
	err := s.db.QueryRowContext(ctx,
		`SELECT id, tmdb_id, media_type FROM titles
		  WHERE tmdb_id IS NOT NULL AND details_checked_at IS NULL
		  ORDER BY id LIMIT 1`).Scan(&t.TitleID, &t.TMDBID, &t.MediaType)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("next unchecked title: %w", err)
	}
	return &t, nil
}

// SaveDetails replaces the series and credits of a title and marks it as
// looked up.
func (s *Store) SaveDetails(ctx context.Context, titleID int64, details TitleDetails, now time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("save details: %w", err)
	}
	defer tx.Rollback()

	var seriesID *int64
	var seriesName *string
	if details.Series != nil {
		seriesID, seriesName = &details.Series.ID, &details.Series.Name
	}
	res, err := tx.ExecContext(ctx,
		`UPDATE titles SET collection_id = ?, collection_name = ?, details_checked_at = ? WHERE id = ?`,
		seriesID, seriesName, now.UTC().Format(time.RFC3339), titleID)
	if err != nil {
		return fmt.Errorf("save details: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("save details: %w", err)
	} else if n == 0 {
		return nil // the title was deleted during the lookup
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM title_credits WHERE title_id = ?`, titleID); err != nil {
		return fmt.Errorf("save details: %w", err)
	}
	for _, c := range details.Credits {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO people (id, name) VALUES (?, ?)
			 ON CONFLICT (id) DO UPDATE SET name = excluded.name WHERE name != excluded.name`,
			c.PersonID, c.Name); err != nil {
			return fmt.Errorf("save person: %w", err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO title_credits (title_id, person_id, role, detail, position, episodes) VALUES (?, ?, ?, ?, ?, ?)`,
			titleID, c.PersonID, c.Role, c.Detail, c.Position, c.Episodes); err != nil {
			return fmt.Errorf("save credit: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("save details: %w", err)
	}
	return nil
}

// Person is someone credited in a title.
type Person struct {
	ID   int64 // TMDB person id
	Name string
}

// PeopleInRole returns everyone credited in a role of any title, by name.
func (s *Store) PeopleInRole(ctx context.Context, role string) ([]Person, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name FROM people
		  WHERE id IN (SELECT person_id FROM title_credits WHERE role = ?) ORDER BY name, id`, role)
	if err != nil {
		return nil, fmt.Errorf("people in role: %w", err)
	}
	defer rows.Close()
	var people []Person
	for rows.Next() {
		var p Person
		if err := rows.Scan(&p.ID, &p.Name); err != nil {
			return nil, fmt.Errorf("people in role: %w", err)
		}
		people = append(people, p)
	}
	return people, rows.Err()
}

// CreditsOf returns a person's credits in a role, by title id.
func (s *Store) CreditsOf(ctx context.Context, personID int64, role string) (map[int64]Credit, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT c.title_id, p.id, p.name, c.role, c.detail, c.position, c.episodes
		   FROM title_credits c JOIN people p ON p.id = c.person_id
		  WHERE c.person_id = ? AND c.role = ?`, personID, role)
	if err != nil {
		return nil, fmt.Errorf("credits: %w", err)
	}
	defer rows.Close()
	credits := map[int64]Credit{}
	for rows.Next() {
		var titleID int64
		var c Credit
		if err := rows.Scan(&titleID, &c.PersonID, &c.Name, &c.Role, &c.Detail, &c.Position, &c.Episodes); err != nil {
			return nil, fmt.Errorf("credits: %w", err)
		}
		credits[titleID] = c
	}
	return credits, rows.Err()
}

// UncheckedOwned counts the owned titles whose details, and so credits, have
// not been looked up yet, and those that cannot be for lack of a TMDB match.
func (s *Store) UncheckedOwned(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx,
		`SELECT count(DISTINCT t.id) FROM titles t
		   JOIN item_titles it ON it.title_id = t.id
		   JOIN items i ON i.id = it.item_id
		  WHERE t.details_checked_at IS NULL AND i.status != ?`, StatusCaptured).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count unchecked titles: %w", err)
	}
	return n, nil
}
