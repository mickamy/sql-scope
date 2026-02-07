package driver

import (
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/mickamy/sql-scope/scope/event"
	"github.com/mickamy/sql-scope/scope/internal/clamp"
)

// publisher is the interface used to generate IDs and publish query events.
type publisher interface {
	GenerateID() string
	Publish(ev event.Query)
}

func captureCallers() []event.Caller {
	var pcs [20]uintptr
	n := runtime.Callers(1, pcs[:])
	frames := runtime.CallersFrames(pcs[:n])

	var callers []event.Caller
	for {
		frame, more := frames.Next()
		fn := frame.Function

		// Skip sql-scope internals and database/sql.
		if strings.Contains(fn, "database/sql") ||
			strings.Contains(fn, "sql-scope/") {
			if !more {
				break
			}
			continue
		}

		// Stop at main.main or runtime frames.
		if fn == "main.main" || strings.HasPrefix(fn, "runtime.") {
			break
		}

		callers = append(callers, event.Caller{
			File:     frame.File,
			Line:     clamp.Int32(frame.Line),
			Function: fn,
		})

		if !more {
			break
		}
	}
	return callers
}

func stringifyArgs(args []any) []string {
	if len(args) == 0 {
		return nil
	}
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = fmt.Sprintf("%v", a)
	}
	return out
}

func publish(p publisher, op event.Op, query string, args []any, start time.Time, err error, txID string) {
	ev := event.Query{
		ID:        p.GenerateID(),
		Op:        op,
		Query:     query,
		Args:      stringifyArgs(args),
		StartTime: start,
		Duration:  time.Since(start),
		Callers:   captureCallers(),
		TxID:      txID,
	}
	if err != nil {
		ev.Error = err.Error()
	}
	p.Publish(ev)
}
