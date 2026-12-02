// Command workreg coordinates work between agents and humans in one shared
// working tree: claims, scopes, task state, waiting, approval and commits.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "usage: workreg <command> [arguments]")
	os.Exit(2)
}
