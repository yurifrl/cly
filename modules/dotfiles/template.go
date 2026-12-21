package dotfiles

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/yurifrl/cly/pkg/mut"
)

var templatePlaceholder = regexp.MustCompile(`\{\{([^{}]+)\}\}`)

func IsTemplate(m Mapping) bool {
	for _, formatter := range m.Formatters {
		if formatter == "template" {
			return true
		}
	}
	return false
}

func renderTemplate(m Mapping) ([]byte, error) {
	template, err := os.ReadFile(m.Source)
	if err != nil {
		return nil, err
	}
	var renderErr error
	result := templatePlaceholder.ReplaceAllFunc(template, func(match []byte) []byte {
		path := strings.TrimSpace(string(match[2 : len(match)-2]))
		path = expandTilde(path)
		if !filepath.IsAbs(path) {
			path = filepath.Join(filepath.Dir(m.Source), path)
		}
		content, err := os.ReadFile(path)
		if err != nil {
			renderErr = fmt.Errorf("read template placeholder %q: %w", path, err)
			return match
		}
		return content
	})
	return result, renderErr
}

func templateContentMatches(m Mapping) bool {
	want, err := renderTemplate(m)
	if err != nil {
		return false
	}
	got, err := os.ReadFile(m.Destination)
	return err == nil && bytes.Equal(want, got)
}

func RenderTemplate(m Mapping) LinkResult {
	result := LinkResult{Mapping: m}
	output, err := renderTemplate(m)
	if err != nil {
		result.State = StateError
		result.Error = err.Error()
		return result
	}
	if templateContentMatches(m) {
		result.State = StateLinked
		return result
	}
	if err := mut.MkdirAll(filepath.Dir(m.Destination), 0755); err != nil {
		result.State = StateError
		result.Error = err.Error()
		return result
	}
	if _, err := os.Lstat(m.Destination); err == nil {
		result.RemovedExisting = true
		if result.BackupPath, err = BackupExisting(m.Destination); err != nil {
			result.State = StateError
			result.Error = fmt.Sprintf("backup existing destination: %v", err)
			return result
		}
	}
	if err := mut.WriteFile(m.Destination, output, 0644); err != nil {
		result.State = StateError
		result.Error = err.Error()
		return result
	}
	result.State = StateLinked
	return result
}
