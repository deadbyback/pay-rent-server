package sync

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
)

// Limits of one pull page.
const (
	DefaultPullLimit = 500
	MaxPullLimit     = 1000
	maxCursorBytes   = 8192
)

// ErrInvalidCursor means the cursor is not one this server issued.
var ErrInvalidCursor = errors.New("invalid cursor")

// PullChange is a row another device (or this one) pushed.
type PullChange struct {
	Table      string
	PropertyID uuid.UUID
	Version    int64
	Row        json.RawMessage
}

// PullPage is one answer to a pull.
type PullPage struct {
	Changes []PullChange
	// Revoked are properties the user had in the cursor but can no longer see.
	Revoked []uuid.UUID
	Cursor  string
	HasMore bool
}

type cursor map[uuid.UUID]int64

func decodeCursor(s string) (cursor, error) {
	c := cursor{}
	if s == "" {
		return c, nil
	}
	if len(s) > maxCursorBytes {
		return nil, ErrInvalidCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, ErrInvalidCursor
	}
	var m map[string]int64
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, ErrInvalidCursor
	}
	for k, v := range m {
		id, err := uuid.Parse(k)
		if err != nil || v < 0 {
			return nil, ErrInvalidCursor
		}
		c[id] = v
	}
	return c, nil
}

func (c cursor) encode() string {
	m := make(map[string]int64, len(c))
	for id, v := range c {
		m[id.String()] = v
	}
	raw, _ := json.Marshal(m) // a map of strings to numbers always encodes
	return base64.RawURLEncoding.EncodeToString(raw)
}

// pullSQL selects the rows of one property across all tables, in version
// order. $1 property, $2 version bound, $3 limit.
var pullAfterSQL, pullAtSQL = func() (string, string) {
	parts := func(cond string) string {
		selects := make([]string, len(tables))
		for i, t := range tables {
			selects[i] = fmt.Sprintf(
				`SELECT '%s'::text AS t, %d AS rank, version, id, %s AS row FROM %s WHERE property_id = $1 AND version %s`,
				t.name, t.rank, t.jsonExpr(), quote(t.name), cond)
		}
		return strings.Join(selects, "\nUNION ALL\n")
	}
	return `SELECT t, version, row FROM (` + parts("> $2") + `) x ORDER BY version, rank, id LIMIT $3`,
		`SELECT t, version, row FROM (` + parts("= $2") + `) x ORDER BY version, rank, id`
}()

// Pull returns the changes after the cursor in every property the user can
// see (BACKEND.md §7.3). A page never splits one version of a property, so
// it can be longer than limit.
func (s *Service) Pull(ctx context.Context, userID uuid.UUID, cursorText string, limit int) (PullPage, error) {
	cur, err := decodeCursor(cursorText)
	if err != nil {
		return PullPage{}, err
	}
	if limit <= 0 {
		limit = DefaultPullLimit
	}
	limit = min(limit, MaxPullLimit)

	rows, err := s.pool.Query(ctx,
		`SELECT property_id FROM property_members WHERE user_id = $1 AND removed_at IS NULL ORDER BY property_id`, userID)
	if err != nil {
		return PullPage{}, fmt.Errorf("list properties: %w", err)
	}
	var visible []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return PullPage{}, err
		}
		visible = append(visible, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return PullPage{}, err
	}

	page := PullPage{Changes: []PullChange{}, Revoked: []uuid.UUID{}}
	next := cursor{}
	for id, v := range cur {
		if slices.Contains(visible, id) {
			next[id] = v
		} else {
			page.Revoked = append(page.Revoked, id)
		}
	}
	slices.SortFunc(page.Revoked, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })

	remaining := limit
	for _, pid := range visible {
		if remaining <= 0 {
			page.HasMore = true
			break
		}
		changes, more, err := s.pullProperty(ctx, pid, cur[pid], remaining)
		if err != nil {
			return PullPage{}, err
		}
		if len(changes) > 0 {
			next[pid] = changes[len(changes)-1].Version
		}
		page.Changes = append(page.Changes, changes...)
		remaining -= len(changes)
		if more {
			page.HasMore = true
			break
		}
	}
	page.Cursor = next.encode()
	return page, nil
}

func (s *Service) pullProperty(ctx context.Context, pid uuid.UUID, after int64, limit int) ([]PullChange, bool, error) {
	list, err := s.queryChanges(ctx, pid, pullAfterSQL, after, limit+1)
	if err != nil {
		return nil, false, err
	}
	if len(list) <= limit {
		return list, false, nil
	}
	last, lookahead := list[limit-1], list[limit]
	list = list[:limit]
	if lookahead.Version == last.Version {
		// The cut falls inside a version: take it whole, or the cursor would
		// skip its remaining rows.
		for len(list) > 0 && list[len(list)-1].Version == last.Version {
			list = list[:len(list)-1]
		}
		whole, err := s.queryChanges(ctx, pid, pullAtSQL, last.Version)
		if err != nil {
			return nil, false, err
		}
		list = append(list, whole...)
	}
	return list, true, nil
}

func (s *Service) queryChanges(ctx context.Context, pid uuid.UUID, sql string, args ...any) ([]PullChange, error) {
	rows, err := s.pool.Query(ctx, sql, append([]any{pid}, args...)...)
	if err != nil {
		return nil, fmt.Errorf("pull changes: %w", err)
	}
	defer rows.Close()
	var out []PullChange
	for rows.Next() {
		c := PullChange{PropertyID: pid}
		var raw []byte
		if err := rows.Scan(&c.Table, &c.Version, &raw); err != nil {
			return nil, fmt.Errorf("scan change: %w", err)
		}
		c.Row = raw
		out = append(out, c)
	}
	return out, rows.Err()
}
