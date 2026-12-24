package main

import (
	"os"

	"github.com/original-coding/feedstock/src/internal/agentcli"
)

func main() {
	os.Exit(agentcli.RunDownload(os.Args[1:], os.Stdout, os.Stderr))
}
