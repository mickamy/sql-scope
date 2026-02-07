package event_test

import (
	"testing"

	"github.com/mickamy/sql-scope/scope/event"
)

func TestOp_String(t *testing.T) {
	t.Parallel()

	tests := []struct {
		op   event.Op
		want string
	}{
		{event.OpQuery, "Query"},
		{event.OpExec, "Exec"},
		{event.OpPrepare, "Prepare"},
		{event.OpBegin, "Begin"},
		{event.OpCommit, "Commit"},
		{event.OpRollback, "Rollback"},
		{event.Op(99), "Op(99)"},
	}

	for _, tt := range tests {
		t.Run(tt.want, func(t *testing.T) {
			t.Parallel()
			if got := tt.op.String(); got != tt.want {
				t.Errorf("Op.String() = %q, want %q", got, tt.want)
			}
		})
	}
}
