package main

import (
	"fmt"
	"io"
)

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "TSFlow - Tailscale network flow visualizer")
	fmt.Fprintln(w, "Usage: tsflow [--help]")
	fmt.Fprintln(w, "Configuration is supplied through environment variables; see the README for details.")
}
