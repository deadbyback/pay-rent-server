package sync

import (
	"fmt"
	"strings"
)

// queries are the SQL statements of one table, built from its description.
// Identifiers come from the table list in this package, never from requests;
// values are always parameters.
type queries struct {
	// dataCols are the columns written from a pushed row, in parameter order.
	dataCols []string
	// existing: id → property_id, updated_at.
	existing string
	// row: id → the row as the app expects it.
	row string
	// natural: id, key columns... → id, updated_at of another live row.
	natural string
	// tombstone: id, version, at, user, session.
	tombstone string
	// insert: id, property_id, version, data..., created_at, updated_at,
	// deleted_at, updated_by, updated_session.
	insert string
	// update: id, version, data..., updated_at, deleted_at, updated_by,
	// updated_session.
	update string
}

var tableQueries = func() map[string]*queries {
	m := make(map[string]*queries, len(tables))
	for _, t := range tables {
		m[t.name] = buildQueries(t)
	}
	return m
}()

func queriesOf(t *table) *queries { return tableQueries[t.name] }

func buildQueries(t *table) *queries {
	name := quote(t.name)
	q := &queries{}
	for _, c := range t.cols {
		// property_id is written from the resolved property.
		if c.name != "property_id" {
			q.dataCols = append(q.dataCols, c.name)
		}
	}
	q.existing = fmt.Sprintf(`SELECT property_id, updated_at FROM %s WHERE id = $1`, name)
	q.row = fmt.Sprintf(`SELECT %s FROM %s WHERE id = $1`, t.jsonExpr(), name)
	q.tombstone = fmt.Sprintf(`UPDATE %s SET version = $2, deleted_at = $3, updated_at = $3, updated_by = $4, updated_session = $5 WHERE id = $1`, name)
	if t.natural != nil {
		conds := make([]string, len(t.natural))
		for i, c := range t.natural {
			conds[i] = fmt.Sprintf("%s = $%d", quote(c), i+2)
		}
		q.natural = fmt.Sprintf(`SELECT id, updated_at FROM %s WHERE id <> $1 AND deleted_at IS NULL AND %s LIMIT 1`,
			name, strings.Join(conds, " AND "))
	}

	cols := []string{"id", "property_id", "version"}
	for _, c := range q.dataCols {
		cols = append(cols, quote(c))
	}
	cols = append(cols, "created_at", "updated_at", "deleted_at", "updated_by", "updated_session")
	q.insert = fmt.Sprintf(`INSERT INTO %s (%s) VALUES (%s)`, name, strings.Join(cols, ", "), placeholders(1, len(cols)))

	sets := []string{"version = $2"}
	n := 3
	for _, c := range q.dataCols {
		sets = append(sets, fmt.Sprintf("%s = $%d", quote(c), n))
		n++
	}
	for _, c := range []string{"updated_at", "deleted_at", "updated_by", "updated_session"} {
		sets = append(sets, fmt.Sprintf("%s = $%d", c, n))
		n++
	}
	q.update = fmt.Sprintf(`UPDATE %s SET %s WHERE id = $1`, name, strings.Join(sets, ", "))
	return q
}

func placeholders(from, count int) string {
	parts := make([]string, count)
	for i := range parts {
		parts[i] = fmt.Sprintf("$%d", from+i)
	}
	return strings.Join(parts, ", ")
}
