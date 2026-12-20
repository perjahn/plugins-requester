package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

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
