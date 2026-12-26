-- The cast, directors and writers of a title, from TMDB. Filled in the
-- background together with the series.
CREATE TABLE people (
    id   INTEGER PRIMARY KEY, -- TMDB person id
    name TEXT NOT NULL
);

CREATE TABLE title_credits (
    title_id  INTEGER NOT NULL REFERENCES titles (id) ON DELETE CASCADE,
    person_id INTEGER NOT NULL REFERENCES people (id),
    role      TEXT NOT NULL, -- actor, director or writer
    -- The character played, or the writing jobs ("Screenplay, Novel").
    detail    TEXT NOT NULL DEFAULT '',
    -- Order within the role; for actors the billing order, 0 is the lead.
    position  INTEGER NOT NULL,
    -- How many episodes of a TV series; NULL for movies.
    episodes  INTEGER,
    PRIMARY KEY (title_id, role, person_id)
) WITHOUT ROWID;

CREATE INDEX title_credits_person ON title_credits (person_id);

-- Look every title up again to fetch its credits.
UPDATE titles SET details_checked_at = NULL;
