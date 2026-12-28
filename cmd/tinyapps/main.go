package main

import (
	"fmt"
	"os"

	"github.com/arjunmahishi/tinyapps/internal/cli"
)

func main() {
	if err := cli.Run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "tinyapps:", err)
		os.Exit(1)
	}
}
