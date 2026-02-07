package event

import (
	"fmt"
	"time"
)

// Op represents the type of database operation captured.
type Op int32

const (
	OpQuery    Op = iota // db.Query / db.QueryContext
	OpExec               // db.Exec / db.ExecContext
	OpPrepare            // db.Prepare / db.PrepareContext
	OpBegin              // db.Begin / db.BeginTx
	OpCommit             // tx.Commit
	OpRollback           // tx.Rollback
)

func (o Op) String() string {
	switch o {
	case OpQuery:
		return "Query"
	case OpExec:
		return "Exec"
	case OpPrepare:
		return "Prepare"
	case OpBegin:
		return "Begin"
	case OpCommit:
		return "Commit"
	case OpRollback:
		return "Rollback"
	default:
		return fmt.Sprintf("Op(%d)", int(o))
	}
}

// Query represents a captured database query event.
type Query struct {
	ID           string
	Op           Op
	Query        string
	Args         []string
	StartTime    time.Time
	Duration     time.Duration
	RowsAffected int64
	Error        string
	Callers      []Caller
	TxID         string
}

// Caller represents a frame in the application call stack.
type Caller struct {
	File     string
	Line     int32
	Function string
}
