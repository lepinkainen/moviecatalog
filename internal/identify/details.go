package identify

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/lepinkainen/moviecatalog/internal/db"
)

// detailsErrorDelay spaces out lookups after a failure that is not an outage,
// such as a rejected API key, so it is logged now and then rather than in a loop.
const detailsErrorDelay = 10 * time.Minute

// DetailsFinder looks up the TMDB collection (for movies) and the credits of
// each matched title, in the background. It covers titles saved by the worker,
// by hand and from the wishlist alike, and fills in titles saved before these
// were recorded.
type DetailsFinder struct {
	store *db.Store
	tmdb  *TMDB
	log   *slog.Logger
	wake  chan struct{}
}

// NewDetailsFinder creates a details finder.
func NewDetailsFinder(store *db.Store, tmdb *TMDB, log *slog.Logger) *DetailsFinder {
	return &DetailsFinder{store: store, tmdb: tmdb, log: log, wake: make(chan struct{}, 1)}
}

// Notify tells the finder there may be new titles to look up.
func (f *DetailsFinder) Notify() {
	select {
	case f.wake <- struct{}{}:
	default:
	}
}

// Run looks up titles until ctx is cancelled.
func (f *DetailsFinder) Run(ctx context.Context) {
	for ctx.Err() == nil {
		processed, err := f.ProcessNext(ctx)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil && isTransient(err):
			f.log.Warn("title details lookup failed, retrying", "error", err)
			sleep(ctx, retryDelay)
		case err != nil:
			f.log.Error("title details lookup failed", "error", err)
			sleep(ctx, detailsErrorDelay)
		case !processed:
			select {
			case <-ctx.Done():
			case <-f.wake:
			}
		}
	}
}

// ProcessNext looks up the details of one title. It reports whether there was one.
func (f *DetailsFinder) ProcessNext(ctx context.Context) (bool, error) {
	t, err := f.store.NextUncheckedTitle(ctx)
	if errors.Is(err, db.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	lookup := f.tmdb.Movie
	if t.MediaType == db.MediaTV {
		lookup = f.tmdb.ShowDetails
	}
	details, err := lookup(ctx, t.TMDBID)
	if errors.Is(err, ErrNotFound) {
		// Removed from TMDB: there is nothing to find, now or later.
		details, err = db.TitleDetails{}, nil
	}
	if err != nil {
		return true, err
	}
	if err := f.store.SaveDetails(ctx, t.TitleID, details, time.Now()); err != nil {
		return true, err
	}
	series := ""
	if details.Series != nil {
		series = db.SeriesName(details.Series.Name)
	}
	f.log.Info("title details saved", "media_type", t.MediaType, "tmdb_id", t.TMDBID,
		"series", series, "credits", len(details.Credits))
	return true, nil
}
