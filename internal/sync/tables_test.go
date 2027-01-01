package sync

import (
	"fmt"
	"strings"
	"testing"
)

// The rows the server sends back (pull, stale and duplicate answers) are
// built by SQL made at package initialization. A table that carries its
// property must send property_id: the app stores it in a NOT NULL column,
// and a row without it stops the app's sync.
func TestSentRowsCarryPropertyID(t *testing.T) {
	field := `'property_id', "property_id"`
	for _, tbl := range tables {
		if !tbl.ownProperty {
			continue
		}
		if !strings.Contains(queriesOf(tbl).row, field) {
			t.Errorf("%s: server_row has no property_id: %s", tbl.name, queriesOf(tbl).row)
		}
		for name, sql := range map[string]string{"after": pullAfterSQL, "at": pullAtSQL} {
			part := pullPart(t, sql, tbl.name)
			if !strings.Contains(part, field) {
				t.Errorf("%s: pull (%s) row has no property_id", tbl.name, name)
			}
		}
	}
}

// Pull orders the rows of one version parents first.
func TestPullRanksFollowTableOrder(t *testing.T) {
	for i, tbl := range tables {
		want := fmt.Sprintf(`SELECT '%s'::text AS t, %d AS rank,`, tbl.name, i)
		if !strings.Contains(pullAfterSQL, want) {
			t.Errorf("%s: pull SQL has no %q", tbl.name, want)
		}
	}
}

// pullPart returns the SELECT of one table from the pull SQL.
func pullPart(t *testing.T, sql, table string) string {
	t.Helper()
	for _, part := range strings.Split(sql, "\nUNION ALL\n") {
		if strings.Contains(part, fmt.Sprintf(`SELECT '%s'::text`, table)) {
			return part
		}
	}
	t.Fatalf("no SELECT for %s in pull SQL", table)
	return ""
}
