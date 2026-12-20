package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUTCTimestamp(t *testing.T) {
	local := time.Date(2026, time.December, 20, 0, 30, 0, 0, time.FixedZone("UTC+1", 60*60))

	if got := utcTimestamp(local); got != "2026-12-19T23:30:00Z" {
		t.Fatalf("utcTimestamp() = %q, want %q", got, "2026-12-19T23:30:00Z")
	}
}

func TestVersionRecordsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "versions.json")
	records := []VersionRecord{
		{Name: "one", Version: "1.0", Date: "2026-12-20", Optional: false},
		{Name: "two", Version: "2.0", Date: "2026-12-20", Optional: true},
	}

	if err := writeVersionRecords(path, records); err != nil {
		t.Fatalf("writeVersionRecords() returned error: %v", err)
	}

	got, err := readVersionRecords(path)
	if err != nil {
		t.Fatalf("readVersionRecords() returned error: %v", err)
	}
	if len(got) != len(records) {
		t.Fatalf("readVersionRecords() returned %d records, want %d", len(got), len(records))
	}
	for i := range records {
		if got[i] != records[i] {
			t.Fatalf("readVersionRecords()[%d] = %+v, want %+v", i, got[i], records[i])
		}
	}
}

func TestAppendVersionLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "versions.txt")
	if err := os.WriteFile(path, []byte("existing@1.0\n"), 0600); err != nil {
		t.Fatalf("writing existing versions file returned error: %v", err)
	}

	plugins := []Plugin{
		{Name: "one", Version: "1.0"},
		{Name: "two", Version: "2.0"},
	}
	if err := appendVersionLines(path, plugins); err != nil {
		t.Fatalf("appendVersionLines() returned error: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading versions file returned error: %v", err)
	}
	if got, want := string(data), "existing@1.0\none@1.0\ntwo@2.0\n"; got != want {
		t.Fatalf("versions file = %q, want %q", got, want)
	}
}

func TestLoadVersionRecordsMigratesLegacyFile(t *testing.T) {
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "versions.json")
	legacyPath := filepath.Join(dir, "versions.txt")
	if err := os.WriteFile(legacyPath, []byte("one@1.0\ntwo@2.0\n"), 0600); err != nil {
		t.Fatalf("writing legacy versions file returned error: %v", err)
	}

	records, migrated, err := loadVersionRecords(jsonPath, legacyPath, "2026-12-20")
	if err != nil {
		t.Fatalf("loadVersionRecords() returned error: %v", err)
	}
	if !migrated {
		t.Fatal("loadVersionRecords() did not report a migration")
	}
	want := []VersionRecord{
		{Name: "one", Version: "1.0", Date: "2026-12-20"},
		{Name: "two", Version: "2.0", Date: "2026-12-20"},
	}
	if len(records) != len(want) {
		t.Fatalf("loadVersionRecords() returned %d records, want %d", len(records), len(want))
	}
	for i := range want {
		if records[i] != want[i] {
			t.Fatalf("loadVersionRecords()[%d] = %+v, want %+v", i, records[i], want[i])
		}
	}
}

func TestDownloadPluginsPrintsProgress(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("plugin"))
	}))
	defer server.Close()

	plugins := []Plugin{
		{Name: "one", Url: server.URL},
		{Name: "two", Url: server.URL},
		{Name: "three", Url: server.URL},
	}

	originalStdout := os.Stdout
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe() returned error: %v", err)
	}
	os.Stdout = writer
	defer func() {
		os.Stdout = originalStdout
		_ = reader.Close()
	}()

	if err := downloadPlugins(plugins); err != nil {
		t.Fatalf("downloadPlugins() returned error: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("closing stdout pipe returned error: %v", err)
	}
	os.Stdout = originalStdout

	output, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("reading captured stdout returned error: %v", err)
	}
	if string(output) != "...\n" {
		t.Fatalf("downloadPlugins() output = %q, want %q", output, "...\\n")
	}
}

func TestGetDependenciesAddsRootPlugin(t *testing.T) {
	allPlugins := JenkinsPlugins{
		Plugins: map[string]JenkinsPlugin{
			"root": {
				Name:    "root",
				Url:     "https://example.com/root.hpi",
				Version: "1.0",
			},
		},
	}
	plugins := make(map[string]Plugin)

	if err := getDependencies(allPlugins, "root", plugins, false); err != nil {
		t.Fatalf("getDependencies() returned error: %v", err)
	}

	root, exists := plugins["root"]
	if !exists {
		t.Fatal("getDependencies() did not add the root plugin")
	}
	if root.Name != "root" || root.Url != "https://example.com/root.hpi" || root.Version != "1.0" {
		t.Fatalf("getDependencies() added root plugin = %+v, want name, URL, and version from the plugin list", root)
	}
	if root.Optional {
		t.Fatal("getDependencies() marked the root plugin optional")
	}
}

func TestGetDependenciesMarksOptionalDependency(t *testing.T) {
	allPlugins := JenkinsPlugins{
		Plugins: map[string]JenkinsPlugin{
			"root": {
				Name: "root",
				Dependencies: []JenkinsDependency{
					{Name: "optional", Optional: true},
				},
			},
			"optional": {
				Name: "optional",
			},
		},
	}
	plugins := make(map[string]Plugin)

	if err := getDependencies(allPlugins, "root", plugins, true); err != nil {
		t.Fatalf("getDependencies() returned error: %v", err)
	}

	if !plugins["optional"].Optional {
		t.Fatal("getDependencies() did not mark the optional dependency")
	}
}

func TestGetDependenciesReturnsErrorForMissingPlugin(t *testing.T) {
	allPlugins := JenkinsPlugins{Plugins: map[string]JenkinsPlugin{}}

	err := getDependencies(allPlugins, "missing-plugin", make(map[string]Plugin), false)
	if err == nil {
		t.Fatal("getDependencies() returned nil error for a missing plugin")
	}
	if !strings.Contains(err.Error(), `"missing-plugin"`) {
		t.Fatalf("getDependencies() error = %q, want missing plugin name", err)
	}
}

func TestGetDependenciesReturnsErrorForMissingDependency(t *testing.T) {
	allPlugins := JenkinsPlugins{
		Plugins: map[string]JenkinsPlugin{
			"root": {
				Name: "root",
				Dependencies: []JenkinsDependency{
					{Name: "middle"},
				},
			},
			"middle": {
				Name: "middle",
				Dependencies: []JenkinsDependency{
					{Name: "missing-dependency"},
				},
			},
		},
	}

	err := getDependencies(allPlugins, "root", make(map[string]Plugin), false)
	if err == nil {
		t.Fatal("getDependencies() returned nil error for a missing dependency")
	}
	if !strings.Contains(err.Error(), `"missing-dependency"`) {
		t.Fatalf("getDependencies() error = %q, want missing dependency name", err)
	}
	if !strings.Contains(err.Error(), "root -> middle -> missing-dependency") {
		t.Fatalf("getDependencies() error = %q, want dependency chain", err)
	}
}
