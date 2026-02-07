package driver

import (
	"database/sql/driver"
	"time"

	"github.com/mickamy/sql-scope/scope/event"
)

var _ driver.Tx = (*tx)(nil)

type tx struct {
	inner driver.Tx
	pub   publisher
	txID  string
}

func (t *tx) Commit() error {
	start := time.Now()
	err := t.inner.Commit()
	publish(t.pub, event.OpCommit, "", nil, start, err, t.txID)
	return err
}

func (t *tx) Rollback() error {
	start := time.Now()
	err := t.inner.Rollback()
	publish(t.pub, event.OpRollback, "", nil, start, err, t.txID)
	return err
}
