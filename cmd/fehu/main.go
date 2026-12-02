package main

import (
	"fmt"
	"os"

	"github.com/manupedreira/fehu/internal/config"
)

func main() {
	cfg := config.Default()
	if err := cfg.Validate(); err != nil {
		fmt.Fprintln(os.Stderr, "invalid configuration:", err)
		os.Exit(1)
	}
	fmt.Println("fehu: configuration is valid")
}
