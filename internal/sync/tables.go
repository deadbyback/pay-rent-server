package sync

import (
	"fmt"
	"strings"
)

// kind is the type of a column on the wire and in PostgreSQL.
type kind int

const (
	kUUID    kind = iota // canonical lower-case UUID string
	kText                // string
	kInt                 // 32-bit integer
	kBigInt              // integer within ±2^53 (kopiykas)
	kNumeric             // decimal string
	kTime                // RFC 3339 timestamp
	kBool
)

// column is a data column of a synchronizable table. The columns every table
// shares (id, created_at, updated_at, deleted_at) and the ones the server
// owns (property_id unless the app sends it, version, updated_by,
// updated_session) are handled separately.
type column struct {
	name string
	kind kind
	null bool
	// enum limits a text column to these values.
	enum []string
	// max is the longest text in characters; 0 means defaultMaxText.
	max int
	// ref names the table a uuid column points at. The referenced row must
	// exist in the same property.
	ref string
	// forward lets the reference point at a row of the same push that is
	// processed later.
	forward bool
}

const defaultMaxText = 2000

// table describes a synchronizable table.
type table struct {
	name string
	// rank orders tables parents first (BACKEND.md §7.3).
	rank int
	cols []column
	// ownProperty means the row carries property_id itself.
	ownProperty bool
	// parent is the column whose referenced row gives the property, for
	// tables without property_id. Photos have neither and take it from the
	// request.
	parent string
	// natural is the natural key among live rows (BACKEND.md §7.5); a
	// duplicate from another device is settled by last write wins.
	natural []string
}

func u(name, ref string) column { return column{name: name, kind: kUUID, ref: ref} }
func uNull(name, ref string) column {
	return column{name: name, kind: kUUID, ref: ref, null: true}
}
func txt(name string) column     { return column{name: name, kind: kText} }
func txtNull(name string) column { return column{name: name, kind: kText, null: true} }
func enum(name string, values ...string) column {
	return column{name: name, kind: kText, enum: values}
}
func num(name string) column     { return column{name: name, kind: kNumeric} }
func numNull(name string) column { return column{name: name, kind: kNumeric, null: true} }
func ts(name string) column      { return column{name: name, kind: kTime} }
func tsNull(name string) column  { return column{name: name, kind: kTime, null: true} }
func integer(name string) column { return column{name: name, kind: kInt} }
func intNull(name string) column { return column{name: name, kind: kInt, null: true} }
func big(name string) column     { return column{name: name, kind: kBigInt} }
func bigNull(name string) column { return column{name: name, kind: kBigInt, null: true} }

var chargeKinds = []string{"per_unit", "per_area", "fixed", "per_person", "per_capacity"}

// tables in push and pull order. prepare finishes them here, in the
// initializer, because other package-level values (the queries, the pull SQL)
// are built from them and Go may initialize those before any later variable.
var tables = prepare([]*table{
	{
		name: "properties", ownProperty: false,
		cols: []column{
			{name: "name", kind: kText, max: 100},
			txtNull("address"), txtNull("region_code"), txtNull("city"),
			numNull("area_m2"), integer("residents"), txt("currency"),
			enum("role", "own", "tenant", "landlord"),
		},
	},
	{
		name: "photos",
		cols: []column{
			{name: "sha256", kind: kText, max: 64},
			ts("taken_at"),
		},
	},
	{
		name: "meters", ownProperty: true,
		cols: []column{
			enum("type", "cold_water", "hot_water", "electricity", "gas", "heat"),
			txt("unit"), txtNull("serial"),
			integer("digits"), integer("fraction_digits"),
			ts("installed_at"), num("initial_value"), numNull("initial_value_night"),
			uNull("initial_photo_id", "photos"),
			{name: "replaced_by_id", kind: kUUID, null: true, ref: "meters", forward: true},
			txtNull("supplier_id"), txtNull("supplier_name"), txtNull("supplier_account"), txtNull("supplier_link"),
			intNull("submit_from_day"), intNull("submit_to_day"),
		},
	},
	{
		name: "meter_schemes", parent: "meter_id",
		cols: []column{
			u("meter_id", "meters"),
			enum("scheme", "single", "day_night"),
			ts("valid_from"),
		},
		natural: []string{"meter_id", "valid_from"},
	},
	{
		name: "readings", parent: "meter_id",
		cols: []column{
			u("meter_id", "meters"),
			ts("taken_at"), num("value"), numNull("value_night"),
			enum("source", "manual", "ocr", "ocr_edited"),
			uNull("photo_id", "photos"),
			txtNull("note"),
		},
		natural: []string{"meter_id", "taken_at"},
	},
	{
		name: "charges", ownProperty: true,
		cols: []column{
			enum("kind", chargeKinds...),
			uNull("meter_id", "meters"),
			enum("zone", "any", "day", "night"),
			{name: "title", kind: kText, max: 100},
			numNull("annual_capacity"), integer("active_months"),
		},
	},
	{
		name: "tariff_rates", parent: "charge_id",
		cols: []column{
			u("charge_id", "charges"),
			num("price"), ts("valid_from"),
		},
		natural: []string{"charge_id", "valid_from"},
	},
	{
		name: "statements", ownProperty: true,
		cols: []column{
			{name: "period", kind: kText, max: 7},
			enum("status", "draft", "closed"),
			bigNull("total_minor"), tsNull("closed_at"),
		},
	},
	{
		name: "statement_lines", parent: "statement_id",
		cols: []column{
			u("statement_id", "statements"),
			u("charge_id", "charges"),
			integer("position"), txt("title"),
			enum("kind", chargeKinds...),
			txt("unit"),
			// Plain ids, not checked: a meter or reading may be gone or
			// merged, a closed statement keeps what it was made from.
			{name: "meter_id", kind: kUUID, null: true},
			numNull("quantity"), numNull("unit_price"), bigNull("amount_minor"),
			numNull("prev_value"), numNull("curr_value"),
			{name: "prev_reading_id", kind: kUUID, null: true},
			{name: "curr_reading_id", kind: kUUID, null: true},
			big("adjustment_minor"), txtNull("comment"),
		},
	},
	{
		name: "payments", parent: "statement_id",
		cols: []column{
			u("statement_id", "statements"),
			ts("paid_at"), big("amount_minor"), txtNull("note"),
		},
	},
	{
		name: "reminders", ownProperty: true,
		cols: []column{
			enum("type", "readings", "payment"),
			integer("day_of_month"), integer("time_minutes"),
			{name: "enabled", kind: kBool},
		},
	},
	{
		name: "submissions", parent: "meter_id",
		cols: []column{
			u("meter_id", "meters"),
			u("reading_id", "readings"),
			ts("submitted_at"), txtNull("channel"), txtNull("confirmation"),
			uNull("photo_id", "photos"),
		},
	},
})

// prepare sets each table's rank and gives the tables that carry their
// property a property_id column.
func prepare(list []*table) []*table {
	for i, t := range list {
		t.rank = i
		if t.ownProperty {
			t.cols = append([]column{u("property_id", "")}, t.cols...)
		}
	}
	return list
}

var tableByName = func() map[string]*table {
	m := make(map[string]*table, len(tables))
	for _, t := range tables {
		m[t.name] = t
	}
	return m
}()

// Tables lists the synchronizable tables, parents first.
func Tables() []string {
	out := make([]string, len(tables))
	for i, t := range tables {
		out[i] = t.name
	}
	return out
}

// jsonExpr is the SQL that builds a row as the app expects it: timestamps in
// UTC with milliseconds, decimals without trailing zeros.
func (t *table) jsonExpr() string {
	var b strings.Builder
	b.WriteString("jsonb_build_object('id', id")
	add := func(name, expr string) { fmt.Fprintf(&b, ", '%s', %s", name, expr) }
	for _, c := range t.cols {
		add(c.name, selectExpr(c))
	}
	add("created_at", timeExpr(`"created_at"`))
	add("updated_at", timeExpr(`"updated_at"`))
	add("deleted_at", timeExpr(`"deleted_at"`))
	b.WriteString(")")
	return b.String()
}

func timeExpr(col string) string {
	return fmt.Sprintf(`to_char(%s AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"')`, col)
}

func selectExpr(c column) string {
	switch c.kind {
	case kTime:
		return timeExpr(`"` + c.name + `"`)
	case kNumeric:
		return fmt.Sprintf(`trim_scale("%s")::text`, c.name)
	default:
		return `"` + c.name + `"`
	}
}
