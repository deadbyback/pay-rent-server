// Package sync stores and serves the rows the app synchronizes. Design:
// pay-rent docs/BACKEND.md §7, ADR-0012.
package sync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// MaxChanges is the most rows one push may carry.
const MaxChanges = 500

// MinSchemaVersion is the oldest app database schema the server accepts.
const MinSchemaVersion = 10

// maxClockSkew is how far into the future an updated_at may reach: a phone
// with a fast clock must not win every conflict from then on.
const maxClockSkew = 5 * time.Minute

// ErrTooManyChanges means a push carried more than MaxChanges rows.
var ErrTooManyChanges = errors.New("too many changes in one push")

// Actor is who pushes: the user and the device session.
type Actor struct {
	UserID    uuid.UUID
	SessionID uuid.UUID
}

// Change is a row the app sends.
type Change struct {
	Table      string
	PropertyID *uuid.UUID
	Row        json.RawMessage
}

// Status is what happened to a pushed row.
type Status string

// Statuses of a pushed row.
const (
	Applied   Status = "applied"
	Stale     Status = "stale"
	Duplicate Status = "duplicate"
	Invalid   Status = "invalid"
	Forbidden Status = "forbidden"
)

// Result answers one pushed row.
type Result struct {
	ID        *uuid.UUID
	Table     string
	Status    Status
	Version   int64
	ServerRow json.RawMessage
	WinnerID  *uuid.UUID
	Error     string
}

// Service reads and writes synchronized rows.
type Service struct {
	pool *pgxpool.Pool
	log  *slog.Logger
	now  func() time.Time
}

// NewService builds the service; now may be nil.
func NewService(pool *pgxpool.Pool, log *slog.Logger, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{pool: pool, log: log, now: now}
}

// item is a pushed row on its way through the pipeline.
type item struct {
	idx     int
	row     *row
	claimed *uuid.UUID
	pid     uuid.UUID
}

type rowKey struct {
	table string
	id    uuid.UUID
}

// Push applies the changes and answers one result per change, in order.
// Rows are grouped by property; a group is one transaction with one new
// version of the property (BACKEND.md §7.2, §7.4).
func (s *Service) Push(ctx context.Context, a Actor, changes []Change) ([]Result, error) {
	if len(changes) > MaxChanges {
		return nil, ErrTooManyChanges
	}
	now := s.now().UTC()
	results := make([]Result, len(changes))
	var items []*item
	for i, ch := range changes {
		results[i] = Result{Table: ch.Table}
		t := tableByName[ch.Table]
		if t == nil {
			results[i].Status, results[i].Error = Invalid, errUnknownTable
			continue
		}
		r, err := parseRow(t, ch.Row)
		if err != nil {
			re, ok := asRowError(err)
			if !ok {
				return nil, err
			}
			results[i].ID = peekID(ch.Row)
			results[i].Status, results[i].Error = Invalid, re.code
			continue
		}
		results[i].ID = &r.id
		items = append(items, &item{idx: i, row: r, claimed: ch.PropertyID})
	}
	// Parents first, so a row may come before its parent in the request.
	slices.SortStableFunc(items, func(x, y *item) int { return x.row.t.rank - y.row.t.rank })

	resolved, err := s.resolveProperties(ctx, items, results)
	if err != nil {
		return nil, err
	}

	var order []uuid.UUID
	groups := map[uuid.UUID][]*item{}
	for _, it := range resolved {
		if _, ok := groups[it.pid]; !ok {
			order = append(order, it.pid)
		}
		groups[it.pid] = append(groups[it.pid], it)
	}
	for _, pid := range order {
		if err := s.pushGroup(ctx, a, pid, groups[pid], results, now); err != nil {
			return nil, err
		}
	}
	return results, nil
}

func peekID(raw json.RawMessage) *uuid.UUID {
	var f struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(raw, &f) != nil || len(f.ID) != 36 {
		return nil
	}
	id, err := uuid.Parse(f.ID)
	if err != nil || id == uuid.Nil {
		return nil
	}
	return &id
}

func fail(res *Result, status Status, code string) {
	res.Status, res.Error = status, code
}

// resolveProperties finds the property of each row and reports the rows
// whose property cannot be told. Items come in table order.
func (s *Service) resolveProperties(ctx context.Context, items []*item, results []Result) ([]*item, error) {
	// Parents already stored: one query per parent table.
	need := map[string][]uuid.UUID{}
	for _, it := range items {
		if p := it.row.t.parent; p != "" {
			ref := columnOf(it.row.t, p).ref
			id, _ := it.row.uuidVal(p)
			need[ref] = append(need[ref], id)
		}
	}
	stored := map[rowKey]uuid.UUID{}
	for tbl, ids := range need {
		rows, err := s.pool.Query(ctx, `SELECT id, property_id FROM `+quote(tbl)+` WHERE id = ANY($1)`, ids)
		if err != nil {
			return nil, fmt.Errorf("find parents in %s: %w", tbl, err)
		}
		for rows.Next() {
			var id, pid uuid.UUID
			if err := rows.Scan(&id, &pid); err != nil {
				rows.Close()
				return nil, err
			}
			stored[rowKey{tbl, id}] = pid
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}

	inBatch := map[rowKey]uuid.UUID{}
	var out []*item
	for _, it := range items {
		t, r := it.row.t, it.row
		res := &results[it.idx]
		var pid uuid.UUID
		switch {
		case t.name == "properties":
			pid = r.id
		case t.ownProperty:
			pid, _ = r.uuidVal("property_id")
		case t.parent != "":
			ref := columnOf(t, t.parent).ref
			parent, _ := r.uuidVal(t.parent)
			if p, ok := stored[rowKey{ref, parent}]; ok {
				pid = p
			} else if p, ok := inBatch[rowKey{ref, parent}]; ok {
				pid = p
			} else {
				fail(res, Invalid, errParentMissing)
				continue
			}
		default: // photos
			if it.claimed == nil {
				fail(res, Invalid, errPropertyRequired)
				continue
			}
			pid = *it.claimed
		}
		if it.claimed != nil && *it.claimed != pid {
			fail(res, Invalid, errPropertyMismatch)
			continue
		}
		it.pid = pid
		inBatch[rowKey{t.name, r.id}] = pid
		out = append(out, it)
	}
	return out, nil
}

func columnOf(t *table, name string) column {
	for _, c := range t.cols {
		if c.name == name {
			return c
		}
	}
	panic("sync: no column " + name + " in " + t.name)
}

func quote(ident string) string { return `"` + ident + `"` }

// group is the state of one property's transaction.
type group struct {
	s       *Service
	tx      pgx.Tx
	a       Actor
	pid     uuid.UUID
	now     time.Time
	version int64
	// known are the rows of this property that exist, by table.
	known map[string]map[uuid.UUID]bool
	// forward are the rows of this push that may be referenced before they
	// are processed.
	forward map[string]map[uuid.UUID]bool
	// statements caches status and updated_at of statements by id.
	statements map[uuid.UUID]*statementInfo
}

type statementInfo struct {
	status    string
	updatedAt time.Time
	deleted   bool
	found     bool
}

func (g *group) isKnown(table string, id uuid.UUID) bool { return g.known[table][id] }

func (g *group) addKnown(table string, id uuid.UUID) {
	if g.known[table] == nil {
		g.known[table] = map[uuid.UUID]bool{}
	}
	g.known[table][id] = true
}

// nextVersion returns the version this push writes at, taking it from the
// property's counter on first use.
func (g *group) nextVersion(ctx context.Context) (int64, error) {
	if g.version != 0 {
		return g.version, nil
	}
	err := g.tx.QueryRow(ctx,
		`UPDATE property_clocks SET version = version + 1 WHERE property_id = $1 RETURNING version`, g.pid).Scan(&g.version)
	if err != nil {
		return 0, fmt.Errorf("next version: %w", err)
	}
	return g.version, nil
}

func (s *Service) pushGroup(ctx context.Context, a Actor, pid uuid.UUID, items []*item, results []Result, now time.Time) (err error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// One writer at a time per property, also while it does not exist yet.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1::text, 0))`, pid.String()); err != nil {
		return fmt.Errorf("lock property: %w", err)
	}
	markAll := func(status Status, code string) {
		for _, it := range items {
			fail(&results[it.idx], status, code)
		}
	}

	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM properties WHERE id = $1)`, pid).Scan(&exists); err != nil {
		return fmt.Errorf("find property: %w", err)
	}
	g := &group{
		s: s, tx: tx, a: a, pid: pid, now: now,
		known: map[string]map[uuid.UUID]bool{}, forward: map[string]map[uuid.UUID]bool{},
		statements: map[uuid.UUID]*statementInfo{},
	}
	creating := !exists
	if creating {
		// A property starts with its own row; nothing else can come first.
		if items[0].row.t.name != "properties" {
			markAll(Invalid, errParentMissing)
			return nil
		}
		g.version = 1
	} else {
		var role string
		err := tx.QueryRow(ctx,
			`SELECT role FROM property_members WHERE property_id = $1 AND user_id = $2 AND removed_at IS NULL`,
			pid, a.UserID).Scan(&role)
		if errors.Is(err, pgx.ErrNoRows) || role == "landlord" {
			markAll(Forbidden, "")
			return nil
		}
		if err != nil {
			return fmt.Errorf("find member: %w", err)
		}
		if err := g.loadKnown(ctx, items); err != nil {
			return err
		}
		// Taken before any row's savepoint, which would roll it back.
		if _, err := g.nextVersion(ctx); err != nil {
			return err
		}
	}
	for _, it := range items {
		if g.forward[it.row.t.name] == nil {
			g.forward[it.row.t.name] = map[uuid.UUID]bool{}
		}
		g.forward[it.row.t.name][it.row.id] = true
	}

	for n, it := range items {
		res := &results[it.idx]
		if err := g.applyInSavepoint(ctx, it, res); err != nil {
			return err
		}
		if creating && n == 0 {
			if res.Status != Applied {
				// The property row itself is bad: nothing is created.
				for _, rest := range items[1:] {
					fail(&results[rest.idx], Invalid, errParentMissing)
				}
				return nil
			}
			if _, err := tx.Exec(ctx, `INSERT INTO property_clocks (property_id, version) VALUES ($1, 1)`, pid); err != nil {
				return fmt.Errorf("create clock: %w", err)
			}
			if _, err := tx.Exec(ctx,
				`INSERT INTO property_members (property_id, user_id, role) VALUES ($1, $2, 'owner')`, pid, a.UserID); err != nil {
				return fmt.Errorf("create owner: %w", err)
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// loadKnown reads which of the rows the items point at exist in the property.
func (g *group) loadKnown(ctx context.Context, items []*item) error {
	refs := map[string]map[uuid.UUID]bool{}
	for _, it := range items {
		for _, c := range it.row.t.cols {
			if c.ref == "" {
				continue
			}
			if id, ok := it.row.uuidVal(c.name); ok {
				if refs[c.ref] == nil {
					refs[c.ref] = map[uuid.UUID]bool{}
				}
				refs[c.ref][id] = true
			}
		}
	}
	for tbl, set := range refs {
		ids := make([]uuid.UUID, 0, len(set))
		for id := range set {
			ids = append(ids, id)
		}
		rows, err := g.tx.Query(ctx, `SELECT id FROM `+quote(tbl)+` WHERE property_id = $1 AND id = ANY($2)`, g.pid, ids)
		if err != nil {
			return fmt.Errorf("load %s: %w", tbl, err)
		}
		for rows.Next() {
			var id uuid.UUID
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			g.addKnown(tbl, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
	}
	return nil
}

// applyInSavepoint applies one row; a database refusal of the row (a
// constraint) fails that row only.
func (g *group) applyInSavepoint(ctx context.Context, it *item, res *Result) error {
	sp, err := g.tx.Begin(ctx)
	if err != nil {
		return fmt.Errorf("savepoint: %w", err)
	}
	applyErr := g.apply(ctx, sp, it, res)
	if applyErr == nil {
		return sp.Commit(ctx)
	}
	_ = sp.Rollback(ctx)
	var pgErr *pgconn.PgError
	if errors.As(applyErr, &pgErr) && strings.HasPrefix(pgErr.Code, "23") {
		*res = Result{ID: res.ID, Table: res.Table, Status: Invalid, Error: errConstraint}
		return nil
	}
	return applyErr
}

type existing struct {
	found     bool
	pid       uuid.UUID
	updatedAt time.Time
}

func (g *group) apply(ctx context.Context, tx pgx.Tx, it *item, res *Result) error {
	r := it.row
	t := r.t
	q := queriesOf(t)

	for _, c := range t.cols {
		if c.ref == "" {
			continue
		}
		id, ok := r.uuidVal(c.name)
		if !ok {
			continue
		}
		if !g.isKnown(c.ref, id) && (!c.forward || !g.forward[c.ref][id]) {
			fail(res, Invalid, errParentMissing)
			return nil
		}
	}
	if t.name == "statements" {
		if r.id != StatementID(g.pid, r.vals["period"].(string)) {
			fail(res, Invalid, errBadStatementID)
			return nil
		}
	}

	updatedAt := r.updatedAt
	if limit := g.now.Add(maxClockSkew); updatedAt.After(limit) {
		updatedAt = limit
	}

	var ex existing
	err := tx.QueryRow(ctx, q.existing, r.id).Scan(&ex.pid, &ex.updatedAt)
	switch {
	case err == nil:
		ex.found = true
	case errors.Is(err, pgx.ErrNoRows):
	default:
		return fmt.Errorf("find %s: %w", t.name, err)
	}
	if ex.found && ex.pid != g.pid {
		fail(res, Forbidden, errPropertyMismatch)
		return nil
	}
	if ex.found && !updatedAt.After(ex.updatedAt) {
		return g.stale(ctx, tx, r, res)
	}

	deletedAt := r.deletedAt
	outcome := Applied
	var winner *uuid.UUID

	// The lines of a closed statement are one snapshot: lines older than
	// the statement belong to a closing that lost (BACKEND.md §7.6).
	if t.name == "statement_lines" && deletedAt == nil {
		sid, _ := r.uuidVal("statement_id")
		st, err := g.statement(ctx, tx, sid)
		if err != nil {
			return err
		}
		if st.found && !st.deleted && st.status == "closed" && updatedAt.Before(st.updatedAt) {
			deletedAt = &updatedAt
			outcome = Stale
		}
	}

	// A second live row with the same natural key: the later write wins and
	// the other one becomes a deletion (BACKEND.md §7.5).
	if t.natural != nil && deletedAt == nil {
		other, err := g.findNatural(ctx, tx, r)
		if err != nil {
			return err
		}
		if other != nil {
			if updatedAt.After(other.updatedAt) {
				if _, err := g.tombstone(ctx, tx, t, other.id, updatedAt); err != nil {
					return err
				}
			} else {
				deletedAt = &updatedAt
				outcome = Duplicate
				winner = &other.id
			}
		}
	}

	version, err := g.nextVersion(ctx)
	if err != nil {
		return err
	}
	if err := g.write(ctx, tx, r, ex.found, version, updatedAt, deletedAt); err != nil {
		return err
	}
	g.addKnown(t.name, r.id)

	if t.name == "statements" {
		delete(g.statements, r.id)
		status, _ := r.vals["status"].(string)
		if status == "closed" && deletedAt == nil {
			if err := g.dropOlderLines(ctx, tx, r.id, updatedAt, version); err != nil {
				return err
			}
		}
	}

	res.Version = version
	res.Status = outcome
	res.WinnerID = winner
	if outcome != Applied {
		raw, err := g.serverRow(ctx, tx, t, r.id)
		if err != nil {
			return err
		}
		res.ServerRow = raw
	}
	return nil
}

// stale answers a row the server already has in a newer or equal form.
func (g *group) stale(ctx context.Context, tx pgx.Tx, r *row, res *Result) error {
	raw, err := g.serverRow(ctx, tx, r.t, r.id)
	if err != nil {
		return err
	}
	res.Status, res.ServerRow = Stale, raw
	return nil
}

func (g *group) serverRow(ctx context.Context, tx pgx.Tx, t *table, id uuid.UUID) (json.RawMessage, error) {
	var raw []byte
	if err := tx.QueryRow(ctx, queriesOf(t).row, id).Scan(&raw); err != nil {
		return nil, fmt.Errorf("read %s: %w", t.name, err)
	}
	return raw, nil
}

func (g *group) statement(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*statementInfo, error) {
	if st, ok := g.statements[id]; ok {
		return st, nil
	}
	st := &statementInfo{}
	var deletedAt *time.Time
	err := tx.QueryRow(ctx, `SELECT status, updated_at, deleted_at FROM statements WHERE id = $1`, id).
		Scan(&st.status, &st.updatedAt, &deletedAt)
	switch {
	case err == nil:
		st.found, st.deleted = true, deletedAt != nil
	case errors.Is(err, pgx.ErrNoRows):
	default:
		return nil, fmt.Errorf("find statement: %w", err)
	}
	g.statements[id] = st
	return st, nil
}

type liveRow struct {
	id        uuid.UUID
	updatedAt time.Time
}

// findNatural finds another live row with the natural key of r.
func (g *group) findNatural(ctx context.Context, tx pgx.Tx, r *row) (*liveRow, error) {
	args := []any{r.id}
	for _, name := range r.t.natural {
		args = append(args, r.vals[name])
	}
	var o liveRow
	err := tx.QueryRow(ctx, queriesOf(r.t).natural, args...).Scan(&o.id, &o.updatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find duplicate in %s: %w", r.t.name, err)
	}
	return &o, nil
}

// tombstone marks a stored row deleted at ts.
func (g *group) tombstone(ctx context.Context, tx pgx.Tx, t *table, id uuid.UUID, ts time.Time) (int64, error) {
	version, err := g.nextVersion(ctx)
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, queriesOf(t).tombstone, id, version, ts, g.a.UserID, g.a.SessionID); err != nil {
		return 0, fmt.Errorf("delete duplicate in %s: %w", t.name, err)
	}
	return version, nil
}

// dropOlderLines deletes the lines of a statement closed at ts that were
// written for an earlier closing.
func (g *group) dropOlderLines(ctx context.Context, tx pgx.Tx, statementID uuid.UUID, ts time.Time, version int64) error {
	_, err := tx.Exec(ctx, `
UPDATE statement_lines
SET version = $2, deleted_at = $3, updated_at = $3, updated_by = $4, updated_session = $5
WHERE statement_id = $1 AND deleted_at IS NULL AND updated_at < $3`,
		statementID, version, ts, g.a.UserID, g.a.SessionID)
	if err != nil {
		return fmt.Errorf("drop older lines: %w", err)
	}
	return nil
}

func (g *group) write(ctx context.Context, tx pgx.Tx, r *row, exists bool, version int64, updatedAt time.Time, deletedAt *time.Time) error {
	q := queriesOf(r.t)
	data := make([]any, 0, len(q.dataCols))
	for _, name := range q.dataCols {
		data = append(data, r.vals[name])
	}
	var deleted any
	if deletedAt != nil {
		deleted = *deletedAt
	}
	var args []any
	var sqlText string
	if exists {
		sqlText = q.update
		args = append([]any{r.id, version}, data...)
		args = append(args, updatedAt, deleted, g.a.UserID, g.a.SessionID)
	} else {
		sqlText = q.insert
		args = append([]any{r.id, g.pid, version}, data...)
		args = append(args, r.createdAt, updatedAt, deleted, g.a.UserID, g.a.SessionID)
	}
	if _, err := tx.Exec(ctx, sqlText, args...); err != nil {
		return err
	}
	return nil
}
