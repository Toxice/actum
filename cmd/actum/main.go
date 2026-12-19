package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "version" {
		fmt.Println("actum 0.1.0")
		return
	}
	fmt.Fprintln(os.Stderr, "usage: actum version")
	os.Exit(2)
}
