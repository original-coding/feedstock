package main

import (
	"os"

	"github.com/original-coding/feedstock/src/internal/agentcli"
)

func main() {
	os.Exit(agentcli.RunIngest(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
