ALTER TABLE insider_publications
  DROP CONSTRAINT insider_publications_series_check,
  ADD CONSTRAINT insider_publications_series_check CHECK (series IN (
    'articles', 'last-week-in-bitcoin', 'bitcoin-core', 'deep-dives',
    'interviews', 'podcasts', 'friday-show'
  )),
  ALTER COLUMN series SET DEFAULT 'articles';
