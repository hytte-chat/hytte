package main

import (
	"strings"
	"testing"
)

func TestEnvSummaryNamesSecurityFlagsOnly(t *testing.T) {
	t.Setenv("HYTTE_BIND", "127.0.0.1") // process env wins: not reported
	got := strings.Join(envSummary(map[string]string{
		"HYTTE_TUNNEL": "true", "HYTTE_OPEN_REGISTRATION": "on", "HYTTE_TUNNEL_TOKEN": "s3cr3t",
		"HYTTE_SMTP_PASSWORD": "pw", "HYTTE_BIND": "0.0.0.0", "HYTTE_PORT": "8000",
	}), " ")
	for _, want := range []string{"HYTTE_TUNNEL=true", "HYTTE_OPEN_REGISTRATION=on", "HYTTE_TUNNEL_TOKEN=(set)"} {
		if !strings.Contains(got, want) {
			t.Errorf("summary %q lacks %s", got, want)
		}
	}
	for _, bad := range []string{"s3cr3t", "pw", "HYTTE_BIND", "HYTTE_PORT"} {
		if strings.Contains(got, bad) {
			t.Errorf("summary %q contains %s", got, bad)
		}
	}
}
