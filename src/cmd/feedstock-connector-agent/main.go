// Command feedstock-connector-agent is the host-side agent CLI for feedstock
// data ingest and authorized downloads (guide/validate/ingest/download).
package main

import (
	"os"

	"github.com/original-coding/feedstock/src/internal/agentcli"
)

func main() {
	os.Exit(agentcli.Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
