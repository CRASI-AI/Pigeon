// Shared query base for the store domain files: Queries wraps one short SQLite
// transaction and scanner is the shared row-scanning abstraction. Every domain
// method lives in queries_*.go, split from the baseline queries.go with
// byte-identical SQL literals.
//
// Split mechanically from the baseline internal/store/queries.go (Wave 7c).

package store

import (
	"database/sql"
)

// Queries is the DAO bound to one short SQLite transaction.
type Queries struct {
	tx *sql.Tx
}

type scanner interface {
	Scan(dest ...any) error
}
