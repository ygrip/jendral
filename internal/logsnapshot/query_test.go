package logsnapshot

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSearchContextMergingPagingAndStaleCursor(t *testing.T) {
	m := fixture(t, "zero\nERROR α\nbetween\nerror β\nlast\nERROR γ\n", nil)
	s := open(t, m)
	q := QueryRequest{SnapshotID: s.ID, Mode: "search", Pattern: "error", Before: 1, After: 1, Limit: 2}
	r, err := m.Query(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Excerpts) != 1 || textOf(r) != "zero\nERROR α\nbetween\nerror β\nlast\n" || len(r.MatchLines) != 2 || r.MatchLines[0] != 2 || r.MatchLines[1] != 4 || r.Cursor == "" || !r.Truncated {
		t.Fatalf("search: %+v", r)
	}
	q.Cursor = r.Cursor
	r2, err := m.Query(context.Background(), q)
	if err != nil {
		t.Fatal(err)
	}
	if len(r2.MatchLines) != 1 || r2.MatchLines[0] != 6 || r2.Cursor != "" {
		t.Fatalf("page: %+v", r2)
	}
	if _, err = m.Refresh(context.Background(), s.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Query(context.Background(), q); !errors.Is(err, ErrStaleCursor) {
		t.Fatalf("stale: %v", err)
	}
}

func TestQueryValidationAndCaseSensitivity(t *testing.T) {
	m := fixture(t, "error\nERROR\na.b\naxb\n", nil)
	s := open(t, m)
	for _, tt := range []struct {
		q     QueryRequest
		count int
		want  error
	}{
		{q: QueryRequest{Mode: "search", Pattern: "ERROR", CaseSensitive: true}, count: 1},
		{q: QueryRequest{Mode: "search", Pattern: "a.b"}, count: 1},
		{q: QueryRequest{Mode: "search", Pattern: "a.b", Regex: true}, count: 2},
		{q: QueryRequest{Mode: "search", Pattern: "[", Regex: true}, want: ErrInvalidPattern},
		{q: QueryRequest{Mode: "read"}, want: ErrInvalidQuery},
		{q: QueryRequest{Mode: "read", StartLine: 1, Pattern: "x"}, want: ErrInvalidQuery},
		{q: QueryRequest{Mode: "tail", StartLine: 1}, want: ErrInvalidQuery},
		{q: QueryRequest{Mode: "tail", Before: 1}, want: ErrInvalidQuery},
		{q: QueryRequest{Mode: "search", Pattern: "x", StartLine: 1}, want: ErrInvalidQuery},
		{q: QueryRequest{Mode: "search", Pattern: "x", Limit: -1}, want: ErrInvalidQuery},
		{q: QueryRequest{Mode: "search", Pattern: "x", Cursor: "forged"}, want: ErrStaleCursor},
	} {
		tt.q.SnapshotID = s.ID
		r, e := m.Query(context.Background(), tt.q)
		if !errors.Is(e, tt.want) {
			t.Fatalf("%+v: %v", tt.q, e)
		}
		if e == nil && len(r.MatchLines) != tt.count {
			t.Fatalf("%+v: %+v", tt.q, r)
		}
	}
}

func TestTailSparseReadAndEmptyLog(t *testing.T) {
	m := fixture(t, strings.Repeat("line\n", 300)+"final\n", nil)
	s := open(t, m)
	r, e := m.Query(context.Background(), QueryRequest{SnapshotID: s.ID, Mode: "tail", Limit: 2})
	if e != nil || textOf(r) != "line\nfinal\n" || r.Excerpts[0].Lines[0].Number != 300 {
		t.Fatalf("tail %+v %v", r, e)
	}
	r = read(t, m, s.ID, 299)
	if len(r.Excerpts[0].Lines) != 3 {
		t.Fatalf("sparse read %+v", r)
	}
	empty := fixture(t, "", nil)
	es := open(t, empty)
	if es.LineCount != 0 || len(read(t, empty, es.ID, 1).Excerpts) != 0 {
		t.Fatal("empty line invented")
	}
}

func TestSerializedBudgetLongUTF8EscapedLinesAndPaging(t *testing.T) {
	m := fixture(t, strings.Repeat("🙂\t\"<", 10000)+"needle\nsecond needle\n", nil)
	s := open(t, m)
	for _, q := range []QueryRequest{{Mode: "read", StartLine: 1}, {Mode: "tail", Limit: 2}, {Mode: "search", Pattern: "needle"}} {
		q.SnapshotID = s.ID
		r, e := m.Query(context.Background(), q)
		if e != nil {
			t.Fatal(e)
		}
		b, e := json.Marshal(r)
		if e != nil || len(b) > 16384 {
			t.Fatalf("JSON size %d %v", len(b), e)
		}
		if !r.Truncated || len(r.Excerpts) == 0 || !utf8.ValidString(r.Excerpts[0].Lines[0].Text) {
			t.Fatalf("long line result %+v", r)
		}
		if q.Mode == "search" && (len(r.MatchLines) == 0 || r.MatchLines[0] != 1) {
			t.Fatal("search missed suffix past output cap")
		}
	}
}

func TestReadCursorDoesNotSkipLines(t *testing.T) {
	m := fixture(t, strings.Repeat(strings.Repeat("x", 3000)+"\n", 12), nil)
	s := open(t, m)
	q := QueryRequest{SnapshotID: s.ID, Mode: "read", StartLine: 1}
	var numbers []int64
	for range 20 {
		r, e := m.Query(context.Background(), q)
		if e != nil {
			t.Fatal(e)
		}
		for _, ex := range r.Excerpts {
			for _, l := range ex.Lines {
				numbers = append(numbers, l.Number)
			}
		}
		if r.Cursor == "" {
			break
		}
		q.Cursor = r.Cursor
	}
	if len(numbers) != 12 {
		t.Fatalf("got %d lines", len(numbers))
	}
	for i, n := range numbers {
		if n != int64(i+1) {
			t.Fatalf("line %d=%d", i, n)
		}
	}
}

func TestCRLFAnchorsPreserveStandaloneCarriageReturn(t *testing.T) {
	m := fixture(t, "first\r\nsecond\r", nil)
	s := open(t, m)
	if got := textOf(read(t, m, s.ID, 1)); got != "first\nsecond\r\n" {
		t.Fatalf("line endings: %q", got)
	}
	r, e := m.Query(context.Background(), QueryRequest{SnapshotID: s.ID, Mode: "search", Pattern: "^first$", Regex: true})
	if e != nil || len(r.MatchLines) != 1 || r.MatchLines[0] != 1 {
		t.Fatalf("CRLF anchors: %+v %v", r, e)
	}
}

func TestWideContextRemainsBoundedAndRetainsMatch(t *testing.T) {
	m := fixture(t, strings.Repeat("before\n", 1000)+"target\n"+strings.Repeat("after\n", 1000), nil)
	s := open(t, m)
	r, e := m.Query(context.Background(), QueryRequest{SnapshotID: s.ID, Mode: "search", Pattern: "target", Before: 1000, After: 1000})
	if e != nil {
		t.Fatal(e)
	}
	data, e := json.Marshal(r)
	if e != nil || len(data) > MaxResultBytes || !r.Truncated {
		t.Fatalf("wide result bytes=%d error=%v", len(data), e)
	}
	found := false
	for _, ex := range r.Excerpts {
		for _, line := range ex.Lines {
			found = found || line.Number == 1001
		}
	}
	if !found || len(r.MatchLines) != 1 || r.MatchLines[0] != 1001 {
		t.Fatalf("matching line omitted: %+v", r.MatchLines)
	}
}
