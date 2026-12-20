-- The app's first schema change. Each file in migrations/ runs once, in
-- the order of the names, before a deploy (`app migrate`, the stack's job
-- schema); a file once deployed is never edited: the next change is
-- 0002_<what>.sql. Write them so the version before still runs on the new
-- schema (add a column, then use it; stop using one, then drop it later).
CREATE TABLE IF NOT EXISTS app_info (
  key text PRIMARY KEY,
  value text NOT NULL
);
