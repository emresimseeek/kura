package store

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
	"unicode/utf8"
)

const (
	// MinSearchWordRunes and MaxSearchWordRunes bound the words kept in
	// search_words for prefix stripping and edit-distance matching. Shorter words
	// and words containing digits must match exactly, and longer strings are
	// mostly identifiers or noise.
	MinSearchWordRunes = 4
	MaxSearchWordRunes = 40

	longFuzzyRunes     = 8 // 4..7 letters allow edit distance 1; 8+ allow 2
	wordInsertBatch    = 500
	wordMergeThreshold = 1024
)

// WordSnapshot is an immutable view of the known search vocabulary bucketed by
// rune length. Readers access it without locking.
type WordSnapshot struct {
	seq     int64
	sorted  [MaxSearchWordRunes + 1][]string
	pending [MaxSearchWordRunes + 1][]string
}

// Seq returns the highest search_words.seq loaded into this snapshot.
func (s *WordSnapshot) Seq() int64 {
	if s == nil {
		return 0
	}
	return s.seq
}

// Count returns the number of distinct words held in this snapshot.
func (s *WordSnapshot) Count() int {
	if s == nil {
		return 0
	}
	n := 0
	for l := MinSearchWordRunes; l <= MaxSearchWordRunes; l++ {
		n += len(s.sorted[l]) + len(s.pending[l])
	}
	return n
}

func (s *WordSnapshot) containsLen(w string, runeLen int) bool {
	if s == nil || runeLen < MinSearchWordRunes || runeLen > MaxSearchWordRunes {
		return false
	}
	if _, ok := slices.BinarySearch(s.sorted[runeLen], w); ok {
		return true
	}
	return slices.Contains(s.pending[runeLen], w)
}

func (s *WordSnapshot) contains(w string) bool {
	n, ok := searchWordLen(w)
	return ok && s.containsLen(w, n)
}

// PrefixMatches returns all known words that are strict prefixes of normalized
// word w with at least MinSearchWordRunes letters, longest first. Returns nil
// for words shorter than MinSearchWordRunes+1 letters or containing digits.
func (s *WordSnapshot) PrefixMatches(w string) []string {
	if s == nil || hasDigit(w) {
		return nil
	}
	var out []string
	n := 0
	for i := range w {
		if i > 0 && n >= MinSearchWordRunes && n <= MaxSearchWordRunes {
			p := w[:i]
			if s.containsLen(p, n) {
				out = append(out, p)
			}
		}
		n++
		if n > MaxSearchWordRunes {
			break
		}
	}
	slices.Reverse(out)
	return out
}

// FuzzyMatches returns known words within edit distance 1 (for 4..7 letters) or
// 2 (for 8+ letters) of normalized word w, split into distance-1 and distance-2
// slices sorted lexicographically. Exact matches and words in exclude are
// omitted. Returns nil, nil for words shorter than 4 letters or with digits.
func (s *WordSnapshot) FuzzyMatches(w string, exclude map[string]struct{}) (dist1, dist2 []string) {
	if s == nil {
		return nil, nil
	}
	m, maxDist := maxEditDist(w)
	if maxDist == 0 {
		return nil, nil
	}
	lo := max(MinSearchWordRunes, m-maxDist)
	hi := min(MaxSearchWordRunes, m+maxDist)
	if lo > hi {
		return nil, nil
	}
	asciiW := isASCII(w)
	var bufByteW [MaxSearchWordRunes + 2]byte
	var bufByteB [MaxSearchWordRunes]byte
	var bytesW []byte
	var runesW []rune
	if asciiW {
		bytesW = bufByteW[:copy(bufByteW[:], w)]
	} else {
		runesW = []rune(w)
	}
	var bufB [MaxSearchWordRunes + 2]rune
	check := func(cand string) {
		if cand == w {
			return
		}
		if _, skip := exclude[cand]; skip {
			return
		}
		var d int
		if asciiW && isASCII(cand) {
			bytesB := bufByteB[:copy(bufByteB[:], cand)]
			d = editDistWithin(bytesW, bytesB, maxDist)
		} else {
			if asciiW {
				runesW = []rune(w)
				asciiW = false
			}
			rb := bufB[:0]
			for _, r := range cand {
				rb = append(rb, r)
			}
			d = editDistWithin(runesW, rb, maxDist)
		}
		if d <= maxDist {
			if d == 1 {
				dist1 = append(dist1, cand)
			} else if d == 2 {
				dist2 = append(dist2, cand)
			}
		}
	}
	for l := lo; l <= hi; l++ {
		for _, cand := range s.sorted[l] {
			check(cand)
		}
		for _, cand := range s.pending[l] {
			check(cand)
		}
	}
	slices.Sort(dist1)
	slices.Sort(dist2)
	return dist1, dist2
}

// KeepSearchWord reports whether normalized word w belongs in search_words and
// returns its rune length when true.
func KeepSearchWord(w string) (int, bool) {
	return searchWordLen(w)
}

func searchWordLen(w string) (int, bool) {
	if isASCII(w) {
		if len(w) < MinSearchWordRunes || len(w) > MaxSearchWordRunes {
			return 0, false
		}
		for i := range len(w) {
			if '0' <= w[i] && w[i] <= '9' {
				return 0, false
			}
		}
		return len(w), true
	}
	n := 0
	for _, r := range w {
		if unicode.IsDigit(r) {
			return 0, false
		}
		n++
		if n > MaxSearchWordRunes {
			return 0, false
		}
	}
	if n < MinSearchWordRunes {
		return 0, false
	}
	return n, true
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func hasDigit(s string) bool {
	if isASCII(s) {
		for i := range len(s) {
			if '0' <= s[i] && s[i] <= '9' {
				return true
			}
		}
		return false
	}
	for _, r := range s {
		if unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func maxEditDist(w string) (runeLen, maxDist int) {
	if isASCII(w) {
		for i := range len(w) {
			if '0' <= w[i] && w[i] <= '9' {
				return 0, 0
			}
		}
		runeLen = len(w)
	} else {
		for _, r := range w {
			if unicode.IsDigit(r) {
				return 0, 0
			}
			runeLen++
		}
	}
	if runeLen < MinSearchWordRunes {
		return runeLen, 0
	}
	if runeLen < longFuzzyRunes {
		return runeLen, 1
	}
	return runeLen, 2
}

// editDistWithin computes optimal string alignment (restricted Damerau-Levenshtein)
// distance bounded by maxDist. Returns maxDist+1 when the true distance exceeds
// maxDist. Caller guarantees len(b) <= MaxSearchWordRunes.
func editDistWithin[T comparable](a, b []T, maxDist int) int {
	m, n := len(a), len(b)
	inf := maxDist + 1
	if m-n > maxDist || n-m > maxDist {
		return inf
	}
	if m == 0 {
		if n <= maxDist {
			return n
		}
		return inf
	}
	if n == 0 {
		if m <= maxDist {
			return m
		}
		return inf
	}
	var b0, b1, b2 [MaxSearchWordRunes + 2]int
	prev2, prev1, curr := b0[:], b1[:], b2[:]
	initHi := min(n, maxDist)
	for j := 0; j <= initHi; j++ {
		prev1[j] = j
	}
	if initHi < n {
		prev1[initHi+1] = inf
	}
	for i := 1; i <= m; i++ {
		lo := max(1, i-maxDist)
		hi := min(n, i+maxDist)
		if lo == 1 {
			curr[0] = i
		} else {
			curr[lo-1] = inf
		}
		if hi < n {
			curr[hi+1] = inf
		}
		rowMin := inf
		if lo == 1 {
			rowMin = i
		}
		ai := a[i-1]
		for j := lo; j <= hi; j++ {
			cost := 1
			if ai == b[j-1] {
				cost = 0
			}
			d := min(prev1[j]+1, curr[j-1]+1, prev1[j-1]+cost)
			if i > 1 && j > 1 && ai == b[j-2] && a[i-2] == b[j-1] {
				if t := prev2[j-2] + 1; t < d {
					d = t
				}
			}
			curr[j] = d
			if d < rowMin {
				rowMin = d
			}
		}
		if rowMin > maxDist {
			return inf
		}
		prev2, prev1, curr = prev1, curr, prev2
	}
	if prev1[n] <= maxDist {
		return prev1[n]
	}
	return inf
}

type wordIndex struct {
	syncMu sync.Mutex
	snap   atomic.Pointer[WordSnapshot]
}

func newWordIndex() *wordIndex {
	idx := &wordIndex{}
	idx.snap.Store(&WordSnapshot{})
	return idx
}

// ResetSearchWords clears the in-memory vocabulary cache so the next sync
// reloads from search_words (for example after restoring a backup).
func (db *DB) ResetSearchWords() {
	if db.words == nil {
		return
	}
	db.words.syncMu.Lock()
	db.words.snap.Store(&WordSnapshot{})
	db.words.syncMu.Unlock()
}

// SyncSearchWords loads any rows added to search_words since the last sync and
// returns the resulting immutable snapshot.
func (db *DB) SyncSearchWords(ctx context.Context) (*WordSnapshot, error) {
	if db == nil || db.words == nil {
		return &WordSnapshot{}, nil
	}
	return db.syncSearchWords(ctx, db.Q())
}

// SyncSearchWords loads new search_words rows using q so callers inside a
// transaction never borrow a second connection from the pool.
func (q *Q) SyncSearchWords(ctx context.Context) (*WordSnapshot, error) {
	if q.db == nil || q.db.words == nil {
		return &WordSnapshot{}, nil
	}
	return q.db.syncSearchWords(ctx, q)
}

func (db *DB) syncSearchWords(ctx context.Context, q *Q) (*WordSnapshot, error) {
	idx := db.words
	idx.syncMu.Lock()
	defer idx.syncMu.Unlock()

	cur := idx.snap.Load()
	var rows []struct {
		Seq  int64  `db:"seq"`
		Word string `db:"word"`
	}
	if err := q.Select(ctx, &rows, `SELECT seq, word FROM search_words WHERE seq > ? ORDER BY seq`, cur.seq); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return cur, nil
	}

	next := &WordSnapshot{seq: cur.seq, sorted: cur.sorted, pending: cur.pending}
	var added [MaxSearchWordRunes + 1][]string
	for _, r := range rows {
		if r.Seq > next.seq {
			next.seq = r.Seq
		}
		n, ok := searchWordLen(r.Word)
		if !ok || cur.containsLen(r.Word, n) {
			continue
		}
		added[n] = append(added[n], r.Word)
	}
	for l := MinSearchWordRunes; l <= MaxSearchWordRunes; l++ {
		if len(added[l]) == 0 {
			continue
		}
		if len(cur.pending[l])+len(added[l]) >= wordMergeThreshold {
			merged := make([]string, 0, len(cur.sorted[l])+len(cur.pending[l])+len(added[l]))
			merged = append(merged, cur.sorted[l]...)
			merged = append(merged, cur.pending[l]...)
			merged = append(merged, added[l]...)
			slices.Sort(merged)
			next.sorted[l] = slices.Compact(merged)
			next.pending[l] = nil
			continue
		}
		tail := make([]string, 0, len(cur.pending[l])+len(added[l]))
		tail = append(tail, cur.pending[l]...)
		for _, w := range added[l] {
			if !slices.Contains(tail, w) {
				tail = append(tail, w)
			}
		}
		next.pending[l] = tail
	}
	idx.snap.Store(next)
	return next, nil
}

// LockSearchWords serializes writers to search_words within a PostgreSQL
// transaction so identity sequence values commit in order. No-op on SQLite.
func (q *Q) LockSearchWords(ctx context.Context) error {
	if q.Dialect == SQLite {
		return nil
	}
	return q.Exec(ctx, `SELECT pg_advisory_xact_lock(?)`, searchWordLockKey)
}

// AddSearchWords inserts normalized words into search_words, ignoring existing
// rows and skipping words rejected by KeepSearchWord. Callers on PostgreSQL
// should run inside a transaction with LockSearchWords so seq stays
// commit-ordered.
func (q *Q) AddSearchWords(ctx context.Context, words []string) error {
	if len(words) == 0 {
		return nil
	}
	var snap *WordSnapshot
	if q.db != nil && q.db.words != nil {
		snap = q.db.words.snap.Load()
	}
	seen := make(map[string]struct{}, len(words))
	var batch []string
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		args := make([]any, len(batch))
		for i, w := range batch {
			args[i] = w
		}
		marks := strings.TrimSuffix(strings.Repeat("(?), ", len(batch)), ", ")
		var stmt string
		if q.Dialect == SQLite {
			stmt = `INSERT OR IGNORE INTO search_words (word) VALUES ` + marks
		} else {
			stmt = `INSERT INTO search_words (word) VALUES ` + marks + ` ON CONFLICT (word) DO NOTHING`
		}
		batch = batch[:0]
		return q.Exec(ctx, stmt, args...)
	}
	for _, w := range words {
		n, ok := searchWordLen(w)
		if !ok || snap.containsLen(w, n) {
			continue
		}
		if _, dup := seen[w]; dup {
			continue
		}
		seen[w] = struct{}{}
		batch = append(batch, w)
		if len(batch) == wordInsertBatch {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	return flush()
}

// KnownSearchWord reports whether w is already present in the in-memory
// snapshot of search_words.
func (db *DB) KnownSearchWord(w string) bool {
	if db.words == nil {
		return false
	}
	return db.words.snap.Load().contains(w)
}

func (q *Q) recordDocWords(ctx context.Context, title, body string) error {
	var snap *WordSnapshot
	if q.db != nil && q.db.words != nil {
		snap = q.db.words.snap.Load()
	}
	addText := func(s string) {
		for w := range strings.FieldsSeq(s) {
			n, ok := searchWordLen(w)
			if !ok || snap.containsLen(w, n) {
				continue
			}
			if q.searchWords == nil {
				q.searchWords = make(map[string]struct{})
			}
			q.searchWords[w] = struct{}{}
		}
	}
	addText(title)
	addText(body)
	if len(q.searchWords) == 0 {
		return nil
	}
	if q.before == nil {
		return q.flushSearchWords(ctx)
	}
	return nil
}

func (q *Q) flushSearchWords(ctx context.Context) error {
	if len(q.searchWords) == 0 {
		return nil
	}
	words := make([]string, 0, len(q.searchWords))
	for w := range q.searchWords {
		words = append(words, w)
	}
	slices.Sort(words)
	q.searchWords = nil
	if q.before == nil && q.Dialect == Postgres && q.db != nil {
		return q.db.Tx(ctx, func(tx *Q) error {
			if err := tx.LockSearchWords(ctx); err != nil {
				return err
			}
			return tx.AddSearchWords(ctx, words)
		})
	}
	if q.before != nil {
		if err := q.LockSearchWords(ctx); err != nil {
			return err
		}
	}
	return q.AddSearchWords(ctx, words)
}
