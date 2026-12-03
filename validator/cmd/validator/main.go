// Command validator decides when the one Unity Editor compiles and whose turn
// it is to use it: rounds, setup scripts and agent testing turns.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "usage: validator <command> [arguments]")
	os.Exit(2)
}
