// Package msg prints the launcher's notes to stderr, prefixed with the program name.
package msg

import (
	"fmt"
	"os"
)

// Prog prefixes every message: "sandbox", then "sandbox <app>" once the app is known.
var Prog = "sandbox"

func Warn(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "%s: %s\n", Prog, fmt.Sprintf(format, a...))
}
func Info(format string, a ...any) {
	fmt.Fprintf(os.Stderr, "%s: %s\n", Prog, fmt.Sprintf(format, a...))
}
