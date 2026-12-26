package service

import (
	"context"
	"strings"

	"github.com/emresimseeek/kura/internal/store"
)

const (
	searchWordsBackfillKey  = "search_words_backfill"
	searchWordsBackfillDone = "done"
	searchWordsBatchSize    = 500
)

func parseBackfillCursor(state string) (kind, id string, ok bool) {
	if state == "" || state == searchWordsBackfillDone {
		return "", "", false
	}
	kind, id, ok = strings.Cut(state, "\n")
	return kind, id, ok && kind != ""
}

// BackfillSearchWords populates search_words from existing search_documents
// rows in resumable keyset batches. Safe to call repeatedly or concurrently;
// exact search continues to work while it runs.
func (s *Service) BackfillSearchWords(ctx context.Context) error {
	return s.backfillSearchWordsBatch(ctx, searchWordsBatchSize)
}

func (s *Service) backfillSearchWordsBatch(ctx context.Context, batchSize int) error {
	if batchSize <= 0 {
		batchSize = searchWordsBatchSize
	}
	var state string
	err := s.DB.Q().Get(ctx, &state, `SELECT value FROM settings WHERE key = ?`, searchWordsBackfillKey)
	if err != nil && !store.NotFound(err) {
		return err
	}
	if state == searchWordsBackfillDone {
		return nil
	}
	if _, err := s.DB.SyncSearchWords(ctx); err != nil {
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		kind, id, hasCursor := parseBackfillCursor(state)
		var rows []struct {
			Kind  string `db:"kind"`
			ID    string `db:"id"`
			Title string `db:"title"`
			Body  string `db:"body"`
		}
		if hasCursor {
			err = s.DB.Q().Select(ctx, &rows, `SELECT kind, id, title, body FROM search_documents
				WHERE kind > ? OR (kind = ? AND id > ?)
				ORDER BY kind, id LIMIT ?`, kind, kind, id, batchSize)
		} else {
			err = s.DB.Q().Select(ctx, &rows, `SELECT kind, id, title, body FROM search_documents
				ORDER BY kind, id LIMIT ?`, batchSize)
		}
		if err != nil {
			return err
		}

		seen := map[string]struct{}{}
		var words []string
		addText := func(t string) {
			for w := range strings.FieldsSeq(t) {
				if _, ok := store.KeepSearchWord(w); !ok || s.DB.KnownSearchWord(w) {
					continue
				}
				if _, dup := seen[w]; dup {
					continue
				}
				seen[w] = struct{}{}
				words = append(words, w)
			}
		}
		for _, r := range rows {
			addText(r.Title)
			addText(r.Body)
		}

		done := false
		stale := false
		nextState := searchWordsBackfillDone
		if len(rows) == batchSize {
			last := rows[len(rows)-1]
			nextState = last.Kind + "\n" + last.ID
		}
		err = s.DB.Tx(ctx, func(q *store.Q) error {
			if err := q.LockSearchWords(ctx); err != nil {
				return err
			}
			var cur string
			if err := q.Get(ctx, &cur, `SELECT value FROM settings WHERE key = ?`, searchWordsBackfillKey); err != nil && !store.NotFound(err) {
				return err
			}
			if cur == searchWordsBackfillDone {
				done = true
				return nil
			}
			if cur != state {
				state = cur
				stale = true
				return nil
			}
			if err := q.AddSearchWords(ctx, words); err != nil {
				return err
			}
			if err := saveSetting(ctx, q, searchWordsBackfillKey, nextState); err != nil {
				return err
			}
			state = nextState
			done = len(rows) < batchSize
			return nil
		})
		if err != nil {
			return err
		}
		if !stale {
			if _, err := s.DB.SyncSearchWords(ctx); err != nil {
				return err
			}
		}
		if done {
			return nil
		}
	}
}
