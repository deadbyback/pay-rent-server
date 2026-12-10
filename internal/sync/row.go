package sync

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Row error codes reported to the app in PushResult.error.
const (
	errUnknownTable     = "unknown_table"
	errBadRow           = "bad_row"
	errPropertyRequired = "property_required"
	errPropertyMismatch = "property_mismatch"
	errParentMissing    = "parent_missing"
	errBadStatementID   = "bad_statement_id"
	errConstraint       = "constraint"
)

// rowError is a problem with one pushed row.
type rowError struct{ code string }

func (e rowError) Error() string { return e.code }

func badField(name string) error { return rowError{"bad_field:" + name} }

var decimalRe = regexp.MustCompile(`^-?[0-9]{1,12}(\.[0-9]{1,12})?$`)

// maxMinor is the largest amount in kopiykas the app may send: 2^53, so the
// number survives a round trip through JSON in any client.
const maxMinor = 1 << 53

// row is a pushed row after validation.
type row struct {
	t         *table
	id        uuid.UUID
	vals      map[string]any // data column → uuid.UUID, string, int64, time.Time, bool or nil
	createdAt time.Time
	updatedAt time.Time
	deletedAt *time.Time
}

func (r *row) uuidVal(col string) (uuid.UUID, bool) {
	v, ok := r.vals[col].(uuid.UUID)
	return v, ok
}

// parseRow validates a pushed row against its table.
func parseRow(t *table, raw json.RawMessage) (*row, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return nil, rowError{errBadRow}
	}
	known := map[string]bool{"id": true, "created_at": true, "updated_at": true, "deleted_at": true}
	for _, c := range t.cols {
		known[c.name] = true
	}
	for name := range fields {
		if !known[name] {
			return nil, rowError{"unknown_field:" + clip(name)}
		}
	}

	r := &row{t: t, vals: make(map[string]any, len(t.cols))}
	idCol := column{name: "id", kind: kUUID}
	v, err := decodeField(idCol, fields)
	if err != nil {
		return nil, err
	}
	r.id = v.(uuid.UUID)

	for _, spec := range []struct {
		name string
		null bool
		set  func(time.Time)
	}{
		{"created_at", false, func(v time.Time) { r.createdAt = v }},
		{"updated_at", false, func(v time.Time) { r.updatedAt = v }},
		{"deleted_at", true, func(v time.Time) { r.deletedAt = &v }},
	} {
		v, err := decodeField(column{name: spec.name, kind: kTime, null: spec.null}, fields)
		if err != nil {
			return nil, err
		}
		if v != nil {
			spec.set(v.(time.Time))
		}
	}
	for _, c := range t.cols {
		v, err := decodeField(c, fields)
		if err != nil {
			return nil, err
		}
		r.vals[c.name] = v
	}
	return r, nil
}

func clip(s string) string {
	if r := []rune(s); len(r) > 40 {
		return string(r[:40])
	}
	return s
}

// decodeField returns the typed value of a column; nil for an allowed null.
func decodeField(c column, fields map[string]json.RawMessage) (any, error) {
	raw, ok := fields[c.name]
	if !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		if c.null {
			return nil, nil
		}
		return nil, rowError{"missing_field:" + c.name}
	}
	switch c.kind {
	case kUUID:
		var s string
		if json.Unmarshal(raw, &s) != nil || len(s) != 36 {
			return nil, badField(c.name)
		}
		id, err := uuid.Parse(s)
		if err != nil || id == uuid.Nil {
			return nil, badField(c.name)
		}
		return id, nil
	case kText:
		var s string
		if json.Unmarshal(raw, &s) != nil || !utf8.ValidString(s) || bytes.ContainsRune([]byte(s), 0) {
			return nil, badField(c.name)
		}
		limit := c.max
		if limit == 0 {
			limit = defaultMaxText
		}
		if utf8.RuneCountInString(s) > limit {
			return nil, badField(c.name)
		}
		if c.enum != nil && !slices.Contains(c.enum, s) {
			return nil, badField(c.name)
		}
		return s, nil
	case kInt:
		n, err := strconv.ParseInt(string(raw), 10, 32)
		if err != nil {
			return nil, badField(c.name)
		}
		return n, nil
	case kBigInt:
		n, err := strconv.ParseInt(string(raw), 10, 64)
		if err != nil || n > maxMinor || n < -maxMinor {
			return nil, badField(c.name)
		}
		return n, nil
	case kNumeric:
		var s string
		if json.Unmarshal(raw, &s) != nil || !decimalRe.MatchString(s) {
			return nil, badField(c.name)
		}
		return s, nil
	case kTime:
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return nil, badField(c.name)
		}
		t, err := time.Parse(time.RFC3339Nano, s)
		if err != nil || t.Year() < 1970 || t.Year() > 2999 {
			return nil, badField(c.name)
		}
		return t.UTC(), nil
	case kBool:
		var b bool
		if json.Unmarshal(raw, &b) != nil {
			return nil, badField(c.name)
		}
		return b, nil
	}
	return nil, fmt.Errorf("column %s: unknown kind %d", c.name, c.kind)
}

// asRowError returns the row error inside err, if any.
func asRowError(err error) (rowError, bool) {
	var re rowError
	return re, errors.As(err, &re)
}
