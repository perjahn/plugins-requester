package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

type SuggestedJenkinsPluginsGroup struct {
	Category string                   `json:"category"`
	Plugins  []SuggestedJenkinsPlugin `json:"plugins"`
}

type SuggestedJenkinsPlugin struct {
	Name      string `json:"name"`
	Suggested bool   `json:"suggested"`
	Added     string `json:"added"`
}

type JenkinsPlugins struct {
	Plugins map[string]JenkinsPlugin `json:"plugins"`
}

type JenkinsPlugin struct {
	BuildDate     string              `json:"buildDate"`
	DefaultBranch string              `json:"defaultBranch"`
	Dependencies  []JenkinsDependency `json:"dependencies"`
	Name          string              `json:"name"`
	Url           string              `json:"url"`
	Version       string              `json:"version"`
}

type JenkinsDependency struct {
	Name     string `json:"name"`
	Optional bool   `json:"optional"`
	Version  string `json:"version"`
}

type Plugin struct {
	Name     string
	Url      string
	Version  string
	Optional bool
	Size     int64
	Sha256   string
}

type VersionRecord struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	Date     string `json:"date"`
	Optional bool   `json:"optional"`
}

func main() {
	includeOptional := flag.Bool("o", false, "include optional dependencies.")
	flag.Parse()

	additionalplugins := flag.Args()

	currentTimestamp := utcTimestamp(time.Now())
	versionRecords, migrated, err := loadVersionRecords("versions.json", "versions.txt", currentTimestamp)
	if err != nil {
		fmt.Printf("Error reading plugin versions: %v\n", err)
		os.Exit(1)
	}
	if migrated {
		if err := writeVersionRecords("versions.json", versionRecords); err != nil {
			fmt.Printf("Error writing versions.json: %v\n", err)
			os.Exit(1)
		}
	}
	existingVersions := make(map[string]bool)
	for _, record := range versionRecords {
		existingVersions[fmt.Sprintf("%s@%s", record.Name, record.Version)] = true
	}

	suggested, err := getSuggestedPlugins()
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		os.Exit(1)
	}

	plugins, err := getJenkinsPlugins(append(suggested, additionalplugins...), *includeOptional)
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		os.Exit(1)
	}

	var newPlugins []Plugin
	for _, plugin := range plugins {
		key := fmt.Sprintf("%s@%s", plugin.Name, plugin.Version)
		if _, exists := existingVersions[key]; !exists {
			newPlugins = append(newPlugins, plugin)
		}
	}
	if len(newPlugins) == 0 {
		fmt.Printf("All (%d/%d) plugins are already downloaded. Nothing to do.\n", len(plugins), len(plugins))
		return
	} else {
		fmt.Printf("Downloading %d new plugins (out of %d total plugins)...\n", len(newPlugins), len(plugins))
	}

	plugins = newPlugins

	if err := downloadPlugins(plugins); err != nil {
		fmt.Printf("Error: %v\n", err)
		os.Exit(1)
	}

	sort.Slice(plugins, func(i, j int) bool {
		return plugins[i].Name < plugins[j].Name
	})

	var totalSize int64
	for _, plugin := range plugins {
		fmt.Printf("Name: '%s', Version: '%s', Url: '%s', Size: %d, Sha256: '%s'\n", plugin.Name, plugin.Version, plugin.Url, plugin.Size, plugin.Sha256)
		totalSize += plugin.Size
		versionRecords = append(versionRecords, VersionRecord{
			Name:     plugin.Name,
			Version:  plugin.Version,
			Date:     currentTimestamp,
			Optional: plugin.Optional,
		})
	}

	if err := appendVersionLines("versions.txt", plugins); err != nil {
		fmt.Printf("Error writing versions.txt: %v\n", err)
		os.Exit(1)
	}

	if err := writeVersionRecords("versions.json", versionRecords); err != nil {
		fmt.Printf("Error writing versions.json: %v\n", err)
		os.Exit(1)
	}

	fmt.Printf("\nTotal downloaded plugins: %d, Total downloaded: %d bytes\n", len(plugins), totalSize)
}

func utcTimestamp(now time.Time) string {
	return now.UTC().Format(time.RFC3339)
}

func appendVersionLines(path string, plugins []Plugin) error {
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("opening file: %w", err)
	}

	for _, plugin := range plugins {
		if _, err := fmt.Fprintf(file, "%s@%s\n", plugin.Name, plugin.Version); err != nil {
			_ = file.Close()
			return fmt.Errorf("writing plugin %q: %w", plugin.Name, err)
		}
	}

	if err := file.Close(); err != nil {
		return fmt.Errorf("closing file: %w", err)
	}

	return nil
}

func loadVersionRecords(jsonPath, legacyPath, date string) ([]VersionRecord, bool, error) {
	records, err := readVersionRecords(jsonPath)
	if err == nil {
		return records, false, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, false, err
	}

	data, err := os.ReadFile(legacyPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("reading legacy versions file: %w", err)
	}

	var migratedRecords []VersionRecord
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		name, version, found := strings.Cut(line, "@")
		if !found || name == "" || version == "" {
			return nil, false, fmt.Errorf("invalid legacy version entry %q", line)
		}
		migratedRecords = append(migratedRecords, VersionRecord{Name: name, Version: version, Date: date})
	}

	return migratedRecords, true, nil
}

func readVersionRecords(path string) ([]VersionRecord, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading file: %w", err)
	}

	var records []VersionRecord
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, fmt.Errorf("parsing JSON: %w", err)
	}

	return records, nil
}

func writeVersionRecords(path string, records []VersionRecord) error {
	data, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding JSON: %w", err)
	}
	data = append(data, '\n')

	if err := os.WriteFile(path, data, 0600); err != nil {
		return fmt.Errorf("writing file: %w", err)
	}

	return nil
}

func getSuggestedPlugins() ([]string, error) {
	url := "https://raw.githubusercontent.com/jenkinsci/jenkins/refs/heads/master/core/src/main/resources/jenkins/install/platform-plugins.json"

	resp, err := http.DefaultClient.Get(url)
	if err != nil {
		return nil, fmt.Errorf("error downloading list of suggested plugins: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		fmt.Printf("Url: '%s'\n", url)
		fmt.Printf("Unexpected status: '%s'\n", resp.Status)
		body, _ := io.ReadAll(resp.Body)
		fmt.Printf("Response body: '%s'\n", body)
		return nil, fmt.Errorf("error downloading list of suggested plugins")
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("error reading response body: %w", err)
	}

	var groups []SuggestedJenkinsPluginsGroup
	err = json.Unmarshal(body, &groups)
	if err != nil {
		return nil, fmt.Errorf("error parsing json: %w", err)
	}

	var suggested []string
	for _, group := range groups {
		for _, plugin := range group.Plugins {
			if plugin.Suggested {
				suggested = append(suggested, plugin.Name)
			}
		}
	}

	return suggested, nil
}

func getJenkinsPlugins(pluginNames []string, includeOptional bool) ([]Plugin, error) {
	url := "https://westeurope.cloudflare.jenkins.io/current/update-center.actual.json"

	resp, err := http.DefaultClient.Get(url)
	if err != nil {
		return nil, fmt.Errorf("error downloading list of plugins: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		fmt.Printf("Url: '%s'\n", url)
		fmt.Printf("Unexpected status: '%s'\n", resp.Status)
		body, _ := io.ReadAll(resp.Body)
		fmt.Printf("Response body: '%s'\n", body)
		return nil, fmt.Errorf("error downloading list of plugins")
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("error reading response body: %w", err)
	}

	var jenkinsPlugins JenkinsPlugins
	err = json.Unmarshal(body, &jenkinsPlugins)
	if err != nil {
		return nil, fmt.Errorf("error parsing json: %w", err)
	}

	plugins := make(map[string]Plugin)
	for _, suggested := range pluginNames {
		if err := getDependencies(jenkinsPlugins, suggested, plugins, includeOptional); err != nil {
			return nil, err
		}
	}

	var result []Plugin
	for _, plugin := range plugins {
		result = append(result, plugin)
	}

	return result, nil
}

func getDependencies(allPlugins JenkinsPlugins, pluginName string, plugins map[string]Plugin, includeOptional bool) error {
	type stackEntry struct {
		name     string
		path     []string
		optional bool
	}

	stack := []stackEntry{{name: pluginName, path: []string{pluginName}}}

	for len(stack) > 0 {
		entry := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		currentName := entry.name

		if existing, exists := plugins[currentName]; exists {
			if !entry.optional && existing.Optional {
				existing.Optional = false
				plugins[currentName] = existing
			}
			continue
		}

		plugin, exists := allPlugins.Plugins[currentName]
		if !exists {
			return fmt.Errorf(
				"plugin %q is missing from the Jenkins plugin list (dependency chain: %s)",
				currentName,
				strings.Join(entry.path, " -> "),
			)
		}

		for _, dependency := range plugin.Dependencies {
			if !dependency.Optional || includeOptional {
				path := append(append([]string(nil), entry.path...), dependency.Name)
				stack = append(stack, stackEntry{
					name:     dependency.Name,
					path:     path,
					optional: dependency.Optional,
				})
			}
		}

		plugins[currentName] = Plugin{
			Name:     plugin.Name,
			Url:      plugin.Url,
			Version:  plugin.Version,
			Optional: entry.optional,
			Size:     0,
		}
	}

	return nil
}

func downloadPlugins(plugins []Plugin) error {
	type downloadResult struct {
		index  int
		url    string
		size   int64
		sha256 string
		err    error
	}

	results := make(chan downloadResult, len(plugins))
	var wg sync.WaitGroup

	for i, plugin := range plugins {
		wg.Add(1)
		go func(index int, pluginUrl string) {
			defer wg.Done()
			finalUrl, size, sha256sum, err := downloadAndChecksum(pluginUrl)
			if err != nil {
				results <- downloadResult{index, pluginUrl, 0, "", err}
			} else {
				results <- downloadResult{index, finalUrl, size, sha256sum, nil}
			}
		}(i, plugin.Url)
	}

	go func() {
		wg.Wait()
		close(results)
	}()

	var downloadErrors []error
	for result := range results {
		fmt.Print(".")
		if result.err != nil {
			downloadErrors = append(downloadErrors,
				fmt.Errorf("%s: %w", plugins[result.index].Name, result.err),
			)
			continue
		}

		plugins[result.index].Sha256 = result.sha256
		plugins[result.index].Size = result.size
	}
	fmt.Println()

	return errors.Join(downloadErrors...)
}

func downloadAndChecksum(url string) (string, int64, string, error) {
	resp, err := http.DefaultClient.Get(url)
	if err != nil {
		return url, 0, "", err
	}
	defer resp.Body.Close()

	hash := sha256.New()
	size, err := io.Copy(hash, resp.Body)
	if err != nil {
		return url, 0, "", err
	}

	sha256sum := hex.EncodeToString(hash.Sum(nil))
	return resp.Request.URL.String(), size, sha256sum, nil
}
