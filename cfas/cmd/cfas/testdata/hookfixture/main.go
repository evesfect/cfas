package main

import (
	"fmt"
	"io"
	"os"
	"strings"
)

func main() {
	data, err := io.ReadAll(os.Stdin)
	if err != nil {
		os.Exit(1)
	}
	fmt.Printf("%s\n%s", strings.Join(os.Args[1:], " "), data)
	if string(data) == `{"block":true}` {
		os.Exit(2)
	}
}
