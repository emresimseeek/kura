package usage

import (
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/emresimseeek/kura/internal/service"
)

// Small protobuf encoder helpers for synthetic Antigravity test databases.
func pbVarint(field uint64, v uint64) []byte {
	var buf []byte
	buf = binary.AppendUvarint(buf, (field<<3)|0)
	buf = binary.AppendUvarint(buf, v)
	return buf
}

func pbBytes(field uint64, data []byte) []byte {
	var buf []byte
	buf = binary.AppendUvarint(buf, (field<<3)|2)
	buf = binary.AppendUvarint(buf, uint64(len(data)))
	return append(buf, data...)
}

func pbString(field uint64, s string) []byte { return pbBytes(field, []byte(s)) }

func pbJoin(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func pbTime(secs int64) []byte { return pbVarint(1, uint64(secs)) }

func makeAgyDB(t *testing.T, convID string) (transcriptPath, dbPath string) {
	t.Helper()
	appData := t.TempDir()
	dbPath = filepath.Join(appData, "conversations", convID+".db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	transcriptPath = filepath.Join(appData, "brain", convID, ".system_generated", "logs", "transcript_full.jsonl")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, stmt := range []string{
		`CREATE TABLE gen_metadata (idx INTEGER PRIMARY KEY, data BLOB, size INTEGER NOT NULL DEFAULT 0)`,
		`CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_type INTEGER NOT NULL DEFAULT 0, status INTEGER NOT NULL DEFAULT 0, metadata BLOB, step_payload BLOB)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	// Step 0: user input.
	if _, err := db.Exec(`INSERT INTO steps (idx, step_type, status, metadata, step_payload) VALUES (0, 14, 3, ?, ?)`,
		pbBytes(1, pbTime(1000)), nil); err != nil {
		t.Fatal(err)
	}
	// Step 1: model answer before any claim (loose tokens).
	gen0 := pbBytes(1, pbJoin(
		pbBytes(4, pbJoin(pbVarint(2, 100), pbVarint(3, 20), pbString(11, "ans-1"))),
		pbString(19, "model-a"),
		pbBytes(20, pbJoin(pbString(1, "last_step_index"), pbString(2, "0"))),
	))
	if _, err := db.Exec(`INSERT INTO gen_metadata (idx, data, size) VALUES (0, ?, 0)`, gen0); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO steps (idx, step_type, status, metadata, step_payload) VALUES (1, 15, 3, ?, ?)`,
		pbJoin(pbBytes(1, pbTime(1001)), pbString(35, "ans-1")), nil); err != nil {
		t.Fatal(err)
	}
	// Step 2: MCP tool call claim_task returning run1.
	claimJSON := `{"run":{"id":"` + run1 + `","ended":false},"key":"NOVA-1"}`
	mcpPayload := pbBytes(140, pbBytes(2, pbBytes(6, pbJoin(
		pbString(1, agyMcpToolType),
		pbBytes(2, pbJoin(
			pbString(1, "kura"),
			pbBytes(2, pbJoin(pbString(1, "call-1"), pbString(2, "claim_task"))),
			pbString(3, claimJSON),
		)),
	))))
	if _, err := db.Exec(`INSERT INTO steps (idx, step_type, status, metadata, step_payload) VALUES (2, 132, 3, ?, ?)`,
		pbJoin(pbBytes(1, pbTime(1002)), pbBytes(8, pbTime(1003))), mcpPayload); err != nil {
		t.Fatal(err)
	}
	// Step 3: model answer during run1 (with cache read).
	gen1 := pbBytes(1, pbJoin(
		pbBytes(4, pbJoin(pbVarint(2, 50), pbVarint(3, 15), pbVarint(5, 200), pbString(11, "ans-2"))),
		pbString(19, "model-a"),
		pbBytes(20, pbJoin(pbString(1, "last_step_index"), pbString(2, "2"))),
	))
	if _, err := db.Exec(`INSERT INTO gen_metadata (idx, data, size) VALUES (1, ?, 0)`, gen1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO steps (idx, step_type, status, metadata, step_payload) VALUES (3, 15, 3, ?, ?)`,
		pbJoin(pbBytes(1, pbTime(1004)), pbString(35, "ans-2")), nil); err != nil {
		t.Fatal(err)
	}
	return transcriptPath, dbPath
}

func TestAntigravityRead(t *testing.T) {
	const convID = "11111111-2222-3333-4444-555555555555"
	transcriptPath, _ := makeAgyDB(t, convID)
	in, err := json.Marshal(map[string]string{
		"hookEventName":  "Stop",
		"conversationId": convID,
		"transcriptPath": transcriptPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := Read(t.Context(), "antigravity", strings.NewReader(string(in)), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Session) != 64 || strings.Contains(got.Session, convID) {
		t.Errorf("session = %q, want sha256 hash", got.Session)
	}
	wantLoose := []service.UsageLine{{Model: "model-a", Tokens: service.Tokens{Input: 100, Output: 20}}}
	wantRuns := []service.RunLines{{ID: run1, Lines: []service.UsageLine{{Model: "model-a", Tokens: service.Tokens{Input: 50, CacheRead: 200, Output: 15}}}}}
	if !reflect.DeepEqual(got.Loose, wantLoose) || !reflect.DeepEqual(got.Runs, wantRuns) {
		t.Errorf("got loose=%+v runs=%+v\nwant loose=%+v runs=%+v", got.Loose, got.Runs, wantLoose, wantRuns)
	}
}

func TestAntigravityUnknown(t *testing.T) {
	const convID = "11111111-2222-3333-4444-555555555555"
	if _, err := antigravityDBPath(convID, "/wrong/path/transcript.jsonl"); !errors.Is(err, ErrUnknown) {
		t.Errorf("bad path: got %v, want ErrUnknown", err)
	}
	if _, err := antigravityDBPath("../escape", "/a/brain/../escape/.system_generated/logs/transcript.jsonl"); !errors.Is(err, ErrUnknown) {
		t.Errorf("escape id: got %v, want ErrUnknown", err)
	}
	if _, err := parseAgyGenMeta([]byte{0xff, 0xff}); !errors.Is(err, ErrUnknown) {
		t.Errorf("bad protobuf: got %v, want ErrUnknown", err)
	}
	// Missing model field.
	missingModel := pbBytes(1, pbBytes(4, pbJoin(pbVarint(2, 10), pbVarint(3, 2), pbString(11, "a"))))
	if _, err := parseAgyGenMeta(missingModel); !errors.Is(err, ErrUnknown) {
		t.Errorf("missing model: got %v, want ErrUnknown", err)
	}
	// Missing answer ID.
	missingID := pbBytes(1, pbJoin(pbBytes(4, pbJoin(pbVarint(2, 10), pbVarint(3, 2))), pbString(19, "m")))
	if _, err := parseAgyGenMeta(missingID); !errors.Is(err, ErrUnknown) {
		t.Errorf("missing id: got %v, want ErrUnknown", err)
	}
}

func TestSQLiteFileURI(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{
			in:   "C:/Users/a b/x.db",
			want: "file:///C:/Users/a%20b/x.db?mode=ro&_pragma=busy_timeout(2000)",
		},
		{
			in:   "/home/a/x.db",
			want: "file:///home/a/x.db?mode=ro&_pragma=busy_timeout(2000)",
		},
		{
			in:   "/home/a/x#1?2.db",
			want: "file:///home/a/x%231%3F2.db?mode=ro&_pragma=busy_timeout(2000)",
		},
	}
	for _, tc := range tests {
		if got := sqliteFileURI(tc.in); got != tc.want {
			t.Errorf("sqliteFileURI(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestAntigravityNotADatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not.db")
	if err := os.WriteFile(path, []byte("not a sqlite database"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := readAntigravityDB(t.Context(), "11111111-2222-3333-4444-555555555555", path)
	if err == nil {
		t.Fatal("got nil error, want error")
	}
	if errors.Is(err, ErrUnknown) || strings.Contains(err.Error(), "missing") {
		t.Errorf("got %q, want non-ErrUnknown read error", err)
	}
}
