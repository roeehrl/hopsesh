package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFixtures(t *testing.T, cliBody, harnessBody, manifestBody string) (string, string, string) {
	t.Helper()
	dir := t.TempDir()
	cli := filepath.Join(dir, "grok")
	harness := filepath.Join(dir, "agent-harness.cjs")
	manifest := filepath.Join(dir, "harness-manifest.json")
	if err := os.WriteFile(cli, []byte(cliBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(harness, []byte(harnessBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, []byte(manifestBody), 0o644); err != nil {
		t.Fatal(err)
	}
	return cli, harness, manifest
}

func validManifest() string {
	return `{"schema":1,"mainVersion":"3.36.0-pre.21","requiredRevision":2,"capabilities":["turn-prewarm","managed-local-run"],"engines":{"cursor":">=3.23.0-pre.17"}}`
}

func TestRunMatchAndSnapshots(t *testing.T) {
	cli, harness, manifest := writeFixtures(t, strings.Join(cliMarkers, " "), strings.Join(harnessMarkers, " "), validManifest())
	snaps := filepath.Join(t.TempDir(), "snaps")
	var stdout, stderr bytes.Buffer
	code := run([]string{"-grok", cli, "-harness", harness, "-manifest", manifest, "-snapshots", snaps}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d; stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "All Grok Build markers and harness manifest checks matched.") {
		t.Fatalf("unexpected stdout: %s", stdout.String())
	}
	cliTSV, err := os.ReadFile(filepath.Join(snaps, "grok-cli.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cliTSV), "agentHost:listingProjection\tyes\n") {
		t.Fatalf("unexpected grok-cli.tsv:\n%s", cliTSV)
	}
	harTSV, err := os.ReadFile(filepath.Join(snaps, "grok-harness.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	wantCaps := "capabilities\tmanaged-local-run,turn-prewarm\n"
	if !strings.Contains(string(harTSV), wantCaps) || !strings.Contains(string(harTSV), "engines.cursor\t>=3.23.0-pre.17\n") {
		t.Fatalf("unexpected grok-harness.tsv:\n%s", harTSV)
	}
}

func TestRunDetectsMissingMarkersAndSchemaMismatch(t *testing.T) {
	cli, harness, manifest := writeFixtures(t, "ItemTable", "UserMessage", `{"schema":2,"mainVersion":"4.0.0","requiredRevision":0}`)
	var stdout, stderr bytes.Buffer
	code := run([]string{"-grok", cli, "-harness", harness, "-manifest", manifest}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("expected exit 1, got %d; stderr=%s", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{"missing CLI marker `cursorDiskKV`", "missing harness marker `preToolUse`", "schema is 2, want 1", "requiredRevision is 0"} {
		if !strings.Contains(out, want) {
			t.Errorf("report missing %q:\n%s", want, out)
		}
	}
}

func TestRunBadFlagsAndMissingFile(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{}, &stdout, &stderr); code != 2 {
		t.Fatalf("expected exit 2 for missing flags, got %d", code)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"-grok", "/nonexistent/grok", "-harness", "/nonexistent/h.cjs", "-manifest", "/nonexistent/m.json"}, &stdout, &stderr); code != 2 {
		t.Fatalf("expected exit 2 for missing files, got %d", code)
	}
}
