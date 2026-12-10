package sync

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/deadbyback/pay-rent-server/internal/httpapi/gen"
)

// The row schemas in api/openapi.yaml document what the server accepts. This
// keeps them from drifting away from the table list in tables.go.
func TestRowSchemasMatchTables(t *testing.T) {
	schemas := map[string]any{
		"properties":      gen.PropertyRow{},
		"photos":          gen.PhotoRow{},
		"meters":          gen.MeterRow{},
		"meter_schemes":   gen.MeterSchemeRow{},
		"readings":        gen.ReadingRow{},
		"charges":         gen.ChargeRow{},
		"tariff_rates":    gen.TariffRateRow{},
		"statements":      gen.StatementRow{},
		"statement_lines": gen.StatementLineRow{},
		"payments":        gen.PaymentRow{},
		"reminders":       gen.ReminderRow{},
		"submissions":     gen.SubmissionRow{},
	}
	if len(schemas) != len(tables) {
		t.Fatalf("%d row schemas for %d tables", len(schemas), len(tables))
	}
	for _, tbl := range tables {
		sample, ok := schemas[tbl.name]
		if !ok {
			t.Errorf("no row schema for %s", tbl.name)
			continue
		}
		fields := map[string]bool{} // json name → nullable
		rt := reflect.TypeOf(sample)
		for i := range rt.NumField() {
			name, _, _ := strings.Cut(rt.Field(i).Tag.Get("json"), ",")
			fields[name] = rt.Field(i).Type.Kind() == reflect.Pointer
		}
		want := map[string]bool{"id": false, "created_at": false, "updated_at": false, "deleted_at": true}
		for _, c := range tbl.cols {
			want[c.name] = c.null
		}
		if !reflect.DeepEqual(fields, want) {
			t.Errorf("%s: schema fields %v, server columns %v", tbl.name, sortedKeys(fields), sortedKeys(want))
			for name, null := range want {
				if got, ok := fields[name]; ok && got != null {
					t.Errorf("%s.%s: nullable in schema = %v, in server = %v", tbl.name, name, got, null)
				}
			}
		}
	}
	for _, name := range Tables() {
		if !slices.Contains(allTables(), name) {
			t.Errorf("table %s missing from the SyncTable enum", name)
		}
	}
}

func allTables() []string {
	return []string{
		string(gen.SyncTableProperties), string(gen.SyncTablePhotos), string(gen.SyncTableMeters),
		string(gen.SyncTableMeterSchemes), string(gen.SyncTableReadings), string(gen.SyncTableCharges),
		string(gen.SyncTableTariffRates), string(gen.SyncTableStatements), string(gen.SyncTableStatementLines),
		string(gen.SyncTablePayments), string(gen.SyncTableReminders), string(gen.SyncTableSubmissions),
	}
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
