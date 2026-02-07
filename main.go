package main

import (
	"fmt"
	"os"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/mickamy/sql-scope/tui"
)

var version = "dev"

const usage = `sql-scope — Watch SQL traffic in real-time

Usage:
  sql-scope monitor <scope-addr> [--dsn-env=ENV]
  sql-scope version
  sql-scope help

Options:
  --dsn-env=ENV    Environment variable holding the DSN (default: DATABASE_URL)

Environment:
  DATABASE_URL     DSN for the target database (read by default)
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(1)
	}

	cmd := os.Args[1]

	switch cmd {
	case "monitor":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "Usage: sql-scope monitor <scope-addr> [--dsn-env=ENV]")
			os.Exit(1)
		}
		monitor(os.Args[2], os.Args[3:])
		return
	case "version":
		fmt.Printf("sql-scope %s\n", version)
		return
	case "help", "--help", "-h":
		fmt.Fprint(os.Stderr, usage)
		return
	}

	fmt.Fprintf(os.Stderr, "unknown command: %s\n\n%s", cmd, usage)
	os.Exit(2)
}

func monitor(addr string, args []string) {
	dsnEnv := "DATABASE_URL"
	for _, arg := range args {
		if v, ok := strings.CutPrefix(arg, "--dsn-env="); ok {
			dsnEnv = v
			continue
		}
		fmt.Fprintf(os.Stderr, "unknown flag: %s\n", arg)
		os.Exit(1)
	}

	dsn := os.Getenv(dsnEnv)
	if dsn == "" {
		fmt.Fprintf(os.Stderr, "warning: %s is not set\n", dsnEnv)
	}

	m := tui.New(addr)
	p := tea.NewProgram(m, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}
