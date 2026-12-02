package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/manupedreira/fehu/internal/config"
)

func main() {
	path := flag.String("config", "config.json", "path to the configuration file")
	flag.Parse()

	cfg, err := config.Load(*path)
	if errors.Is(err, config.ErrNotFound) {
		fmt.Fprintf(os.Stderr, "%v\nfehu has no built-in mandate: you define your own budget, risk and universe.\n"+
			"Start from examples/config.example.json and see examples/README.md.\n", err)
		os.Exit(1)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	fmt.Printf("fehu: configuration is valid (maximum risk class %v, %d trades a day)\n",
		cfg.Risk.MaxPortfolioRiskClass, cfg.TradeQuota.MaxPerDay)
}
