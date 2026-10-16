package logsnapshot

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"
)

func validate(q QueryRequest) error {
	if q.Limit < 0 || q.Limit > 1000 || q.Before < 0 || q.After < 0 || q.Before > 1000 || q.After > 1000 {
		return ErrInvalidQuery
	}
	switch q.Mode {
	case "search":
		if q.Pattern == "" || q.StartLine != 0 {
			return ErrInvalidQuery
		}
	case "read", "tail":
		if q.Pattern != "" || q.Regex || q.CaseSensitive || q.Before != 0 || q.After != 0 {
			return ErrInvalidQuery
		}
		if q.Mode == "read" && q.StartLine < 1 {
			return ErrInvalidQuery
		}
		if q.Mode == "tail" && q.StartLine != 0 {
			return ErrInvalidQuery
		}
	default:
		return ErrInvalidQuery
	}
	return nil
}

func queryHash(q QueryRequest) [32]byte {
	q.Cursor = ""
	b, _ := json.Marshal(q)
	return sha256.Sum256(b)
}
func (m *Manager) cursor(q QueryRequest, generation uint64, next int64) string {
	payload := make([]byte, 48)
	binary.BigEndian.PutUint64(payload, generation)
	binary.BigEndian.PutUint64(payload[8:], uint64(next))
	hash := queryHash(q)
	copy(payload[16:], hash[:])
	mac := hmac.New(sha256.New, m.secret[:])
	mac.Write(payload)
	return base64.RawURLEncoding.EncodeToString(append(payload, mac.Sum(nil)...))
}
func (m *Manager) decodeCursor(q QueryRequest, e *entry) (int64, error) {
	b, err := base64.RawURLEncoding.DecodeString(q.Cursor)
	if err != nil || len(b) != 80 {
		return 0, ErrStaleCursor
	}
	mac := hmac.New(sha256.New, m.secret[:])
	mac.Write(b[:48])
	hash := queryHash(q)
	if !hmac.Equal(b[48:], mac.Sum(nil)) || !hmac.Equal(b[16:48], hash[:]) || binary.BigEndian.Uint64(b) != e.Generation {
		return 0, ErrStaleCursor
	}
	next := int64(binary.BigEndian.Uint64(b[8:]))
	if next < 1 || next > e.LineCount {
		return 0, ErrStaleCursor
	}
	return next, nil
}

// lineReader tracks byte ranges without allocating whole oversized lines.
type lineReader struct {
	reader *bufio.Reader
	offset int64
	number int64
	ctx    context.Context
}
type scannedLine struct {
	Line
	offset, length, contentLength int64
}

func linesAt(ctx context.Context, f *os.File, e *entry, start int64) (*lineReader, error) {
	block := (start - 1) / indexStride
	if block >= int64(len(e.offsets)) {
		block = int64(len(e.offsets)) - 1
	}
	offset := e.offsets[block]
	r := &lineReader{reader: bufio.NewReaderSize(io.NewSectionReader(f, offset, e.ByteCount-offset), 32<<10), offset: offset, number: block*indexStride + 1, ctx: ctx}
	for r.number < start {
		if _, err := r.next(); err != nil {
			return nil, err
		}
	}
	return r, nil
}
func (r *lineReader) next() (scannedLine, error) {
	line := scannedLine{Line: Line{Number: r.number}, offset: r.offset}
	var prefix []byte
	last := byte(0)
	previous := byte(0)
	for {
		if err := r.ctx.Err(); err != nil {
			return scannedLine{}, err
		}
		part, err := r.reader.ReadSlice('\n')
		r.offset += int64(len(part))
		line.length += int64(len(part))
		if len(part) > 0 {
			if len(part) > 1 {
				previous = part[len(part)-2]
			} else {
				previous = last
			}
			last = part[len(part)-1]
			if len(prefix) < MaxResultBytes {
				prefix = append(prefix, part[:min(len(part), MaxResultBytes-len(prefix))]...)
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return scannedLine{}, err
		}
		if line.length == 0 {
			return scannedLine{}, io.EOF
		}
		contentLength := line.length
		if last == '\n' {
			contentLength--
			if previous == '\r' {
				contentLength--
			}
		}
		line.contentLength = contentLength
		if int64(len(prefix)) > contentLength {
			prefix = prefix[:contentLength]
		}
		line.Truncated = int64(len(prefix)) < contentLength
		line.Text = strings.ToValidUTF8(string(prefix), "�")
		r.number++
		return line, nil
	}
}

func (m *Manager) Query(ctx context.Context, q QueryRequest) (result QueryResult, err error) {
	if err := validate(q); err != nil {
		return QueryResult{}, err
	}
	if err := m.begin(ctx); err != nil {
		return QueryResult{}, err
	}
	defer m.active.Done()
	e, err := m.lockEntry(ctx, q.SnapshotID)
	if err != nil {
		return QueryResult{}, err
	}
	defer e.mu.Unlock()
	var pattern *regexp.Regexp
	if q.Mode == "search" {
		p := q.Pattern
		if !q.Regex {
			p = regexp.QuoteMeta(p)
		}
		if !q.CaseSensitive {
			p = "(?i)" + p
		}
		pattern, err = regexp.Compile(p)
		if err != nil {
			return QueryResult{}, fmt.Errorf("%w: %v", ErrInvalidPattern, err)
		}
	}
	start := int64(1)
	limit := q.Limit
	if limit == 0 {
		limit = 100
	}
	if q.Mode == "read" {
		start = q.StartLine
	}
	if q.Mode == "tail" {
		start = max(int64(1), e.LineCount-int64(limit)+1)
	}
	if q.Cursor != "" {
		start, err = m.decodeCursor(q, e)
		if err != nil {
			return QueryResult{}, err
		}
	}
	e.ExpiresAt = m.cfg.Clock().Add(m.cfg.TTL)
	result = QueryResult{SnapshotID: e.ID, Generation: e.Generation, Mode: q.Mode, Excerpts: []Excerpt{}}
	if start > e.LineCount {
		return result, nil
	}
	f, err := os.Open(e.path)
	if err != nil {
		return result, err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	reader, err := linesAt(ctx, f, e, start)
	if err != nil {
		return result, err
	}
	count := 0
	for {
		line, readErr := reader.next()
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return result, readErr
		}
		matches := q.Mode != "search"
		if pattern != nil {
			input := &contextReader{ctx: ctx, reader: io.NewSectionReader(f, line.offset, line.contentLength)}
			matches = pattern.MatchReader(bufio.NewReader(input))
			if input.err != nil {
				return result, input.err
			}
			if err := ctx.Err(); err != nil {
				return result, err
			}
		}
		if !matches {
			continue
		}
		if count == limit {
			result.Truncated = true
			result.Cursor = m.cursor(q, e.Generation, line.Number)
			break
		}
		candidate := cloneResult(result)
		if q.Mode == "search" {
			candidate.MatchLines = append(candidate.MatchLines, line.Number)
			if err := addWindow(ctx, f, e, &candidate, max(int64(1), line.Number-int64(q.Before)), min(e.LineCount, line.Number+int64(q.After))); err != nil {
				return result, err
			}
		} else {
			appendLine(&candidate, line.Line)
		}
		if !fits(candidate) {
			if count > 0 {
				result.Truncated = true
				result.Cursor = m.cursor(q, e.Generation, line.Number)
				break
			}
			shrink(&candidate, line.Number)
		}
		result = candidate
		count++
	}
	return result, nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
	err    error
}

func (r *contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.reader.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		r.err = err
	}
	return n, err
}

func cloneResult(r QueryResult) QueryResult {
	r.MatchLines = append([]int64(nil), r.MatchLines...)
	r.Excerpts = append([]Excerpt(nil), r.Excerpts...)
	for i := range r.Excerpts {
		r.Excerpts[i].Lines = append([]Line(nil), r.Excerpts[i].Lines...)
	}
	return r
}
func appendLine(r *QueryResult, line Line) {
	if len(r.Excerpts) == 0 || r.Excerpts[len(r.Excerpts)-1].Lines[len(r.Excerpts[len(r.Excerpts)-1].Lines)-1].Number+1 < line.Number {
		r.Excerpts = append(r.Excerpts, Excerpt{Lines: []Line{line}})
	} else {
		last := &r.Excerpts[len(r.Excerpts)-1]
		last.Lines = append(last.Lines, line)
	}
	r.Truncated = r.Truncated || line.Truncated
}
func addWindow(ctx context.Context, f *os.File, e *entry, r *QueryResult, start, end int64) error {
	if len(r.Excerpts) > 0 {
		last := r.Excerpts[len(r.Excerpts)-1].Lines
		start = max(start, last[len(last)-1].Number+1)
	}
	if start > end {
		return nil
	}
	reader, err := linesAt(ctx, f, e, start)
	if err != nil {
		return err
	}
	for n := start; n <= end; n++ {
		line, err := reader.next()
		if err != nil {
			return err
		}
		appendLine(r, line.Line)
	}
	return nil
}

// Reserve cursor space before admission; escaped strings and every metadata byte
// are included. Cursor encoding is fixed at 107 bytes.
func fits(r QueryResult) bool {
	r.Cursor = strings.Repeat("x", 107)
	r.Truncated = true
	b, _ := json.Marshal(r)
	return len(b) <= MaxResultBytes
}
func shrink(r *QueryResult, match int64) {
	r.Truncated = true
	// Only the first window needs shrinking. Later windows are paginated whole.
	// Cap the metadata first, then divide the actual escaped-text budget. This
	// avoids repeatedly serializing megabytes while shaving one line at a time.
	lines := r.Excerpts[0].Lines
	original := make(map[int64]string, len(lines))
	for i := range lines {
		original[lines[i].Number] = lines[i].Text
		lines[i].Truncated = lines[i].Truncated || lines[i].Text != ""
		lines[i].Text = ""
	}
	for !fits(*r) {
		mid := int(match - lines[0].Number)
		count := max(1, len(lines)/2)
		start := max(0, min(mid-count/2, len(lines)-count))
		lines = lines[start : start+count]
		r.Excerpts[0].Lines = lines
	}
	reserved := cloneResult(*r)
	reserved.Cursor = strings.Repeat("x", 107)
	metadata, _ := json.Marshal(reserved)
	perLine := (MaxResultBytes - len(metadata)) / len(lines)
	for i := range lines {
		text := original[lines[i].Number]
		low, high := 0, len(text)
		for low < high {
			mid := (low + high + 1) / 2
			b, _ := json.Marshal(text[:mid])
			if len(b)-2 <= perLine {
				low = mid
			} else {
				high = mid - 1
			}
		}
		for low > 0 && low < len(text) && !utf8.RuneStart(text[low]) {
			low--
		}
		lines[i].Text = text[:low]
	}
}
