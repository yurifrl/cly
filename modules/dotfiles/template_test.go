package dotfiles

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRenderTemplate(t *testing.T) {
	dir := t.TempDir()
	include := filepath.Join(dir, "shared.md")
	template := filepath.Join(dir, "template.md")
	destination := filepath.Join(dir, "output.md")
	require.NoError(t, os.WriteFile(include, []byte("shared\n"), 0644))
	require.NoError(t, os.WriteFile(template, []byte("local\n{{shared.md}}\n"), 0644))

	result := RenderTemplate(Mapping{Source: template, Destination: destination, Formatters: []string{"template"}})
	require.Equal(t, StateLinked, result.State)
	output, err := os.ReadFile(destination)
	require.NoError(t, err)
	assert.Equal(t, "local\nshared\n\n", string(output))
}

func TestParseTemplateMapping(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "dotfiles.conf")
	require.NoError(t, os.WriteFile(config, []byte("./template -> ~/output | template\n"), 0644))

	cfg, err := ParseConfig(config)
	require.NoError(t, err)
	require.Len(t, cfg.Mappings, 1)
	assert.True(t, IsTemplate(cfg.Mappings[0]))
}
