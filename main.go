package main

import (
	"fmt"
	"os"
)

var version = "dev"

func main() {
	switch os.Args[1] {
	case "version":
		fmt.Printf("sql-scope %s\n", version)
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", os.Args[1])
		os.Exit(1)
	}
}
