package setup

import (
	"strings"
	"testing"
	"time"
)

func TestSetupGuidancePointsToAgentCLI(t *testing.T) {
	workRoot := "/srv/feedstock/data"
	summary := buildSummary(summaryInput{
		centerURL: "https://center.example:8443",
		layout: setupLayout{
			installDir:        workRoot,
			configPath:        workRoot + "/connector.json",
			patOutputFile:     workRoot + "/secrets/pat.txt",
			caOutputFile:      workRoot + "/secrets/ca.crt",
			tlsCertOutputFile: workRoot + "/secrets/tls.crt",
			tlsKeyOutputFile:  workRoot + "/secrets/tls.key",
		},
		storageDir:        workRoot + "/storage",
		trusted:           &trustedCA{source: "download", fingerprint: "abc", writeFile: true},
		connectorID:       "conn-1",
		connectorCreated:  true,
		username:          "alice",
		publicFetchOrigin: "https://127.0.0.1:9044",
		externalIP:        "127.0.0.1",
		connectorDomain:   "connector.example",
		hostsHint:         "127.0.0.1 connector.example",
		tlsInfo:           &validatedCertificate{sans: []string{"127.0.0.1"}, notAfter: time.Now().Add(time.Hour)},
		tlsMode:           "issue",
		mcpPort:           9045,
	})
	for _, want := range []string{
		"feedstock-connector-agent --work-root \"" + workRoot + "\" guide",
		"validate --request <request.json>",
		"ingest --request <request.json>",
		"download --project-id <uuid> --file-id <uuid> --out <path>",
		"由 agent CLI 从工作根读取",
	} {
		if !strings.Contains(summary, want) {
			t.Errorf("summary missing %q:\n%s", want, summary)
		}
	}
	// The serve example legitimately uses `feedstock-connector serve --config`;
	// only old agent-tool invocations/flags are forbidden in the next steps.
	for _, forbidden := range []string{"feedstock-connector-ingest", "feedstock-connector-download", "--pat-file", "--request <request.json> --pat-file"} {
		if strings.Contains(summary, forbidden) {
			t.Errorf("summary still references %q:\n%s", forbidden, summary)
		}
	}

	if !strings.Contains(setupUsage, "feedstock-connector-agent --work-root <数据目录>") {
		t.Errorf("setup usage does not point to agent CLI")
	}
	for _, forbidden := range []string{"feedstock-connector-ingest", "feedstock-connector-download", "--pat-file \"%s\"", "--request <request.json> --pat-file"} {
		if strings.Contains(setupUsage, forbidden) {
			t.Errorf("setup usage still references %q", forbidden)
		}
	}
}
