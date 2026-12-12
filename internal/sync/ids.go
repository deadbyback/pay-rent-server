package sync

import (
	"strings"

	"github.com/google/uuid"
)

// statementNamespace is the UUID v5 namespace of statement ids; the app uses
// the same one (StatementIds in the client, BACKEND.md §7.5).
var statementNamespace = uuid.MustParse("7c406aa1-214b-4acb-abfa-2ce37257ba93")

// StatementID is the id of the statement of a property and month ("YYYY-MM"):
// two phones that open the same month create the same row.
func StatementID(propertyID uuid.UUID, period string) uuid.UUID {
	return uuid.NewSHA1(statementNamespace, []byte(strings.ToLower(propertyID.String())+"/"+period))
}
