-- The index on tsv does not know in which part of a text a word stands, so a
-- search for the newest titles read hundreds of thousands of documents. This
-- one has the titles alone, and with it the planner knows how rare a word is in
-- them. SQLite needs nothing: search_fts keeps titles apart.
CREATE INDEX search_documents_title ON search_documents USING gin (to_tsvector('simple', title)) WHERE kind <> 'comment';

ANALYZE search_documents;
