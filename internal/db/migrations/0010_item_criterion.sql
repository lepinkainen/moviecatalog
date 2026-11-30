-- criterion_edition marks a disc that is itself a Criterion Collection
-- release, read off the case by identification or set by hand. Discs
-- whose notes already say so (written by identification before this
-- column existed) start marked.
ALTER TABLE items ADD COLUMN criterion_edition INTEGER NOT NULL DEFAULT 0;
UPDATE items SET criterion_edition = 1 WHERE notes LIKE '%criterion%';
