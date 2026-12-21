ALTER TABLE search_documents ADD COLUMN tsv tsvector GENERATED ALWAYS AS (
  setweight(to_tsvector('simple', title), 'A') || setweight(to_tsvector('simple', body), 'B')
) STORED;

CREATE INDEX search_documents_tsv ON search_documents USING gin (tsv);
