// Package gitsync coordinates an opted-in superproject and its owned submodules.
package gitsync

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/yurifrl/cly/pkg/gitremote"
	"gopkg.in/yaml.v3"
)

type Settings struct {
	ProtectForcePush bool
	Pull             bool
	Repositories     []string
}

// PullArgs limits the override to pull forms the engine understands exactly.
func PullArgs(args []string) bool {
	var refs []string
	for _, arg := range args {
		switch arg {
		case "--rebase", "--rebase=true", "-r":
		case "origin", "main":
			refs = append(refs, arg)
		default:
			return false
		}
	}
	return len(refs) == 0 || (refs[0] == "origin" && (len(refs) == 1 || len(refs) == 2 && refs[1] == "main"))
}

// LoadSettings reads only the user's policy, never a repository-local config or
// an unrelated 1Password secret. The wrapper must work before cly is installed.
func LoadSettings() (Settings, error) {
	defaults := Settings{ProtectForcePush: true}
	home, err := os.UserHomeDir()
	if err != nil {
		return defaults, err
	}
	dir := filepath.Join(home, ".config", "cly")
	for _, name := range []string{"config.local.yaml", "config.yaml"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return defaults, err
		}
		var file struct {
			Modules struct {
				Git struct {
					Protect *bool `yaml:"protect_force_push"`
					Sync    struct {
						Pull         bool
						Repositories []string
					}
				}
			}
		}
		if err := yaml.Unmarshal(data, &file); err != nil {
			return defaults, fmt.Errorf("read %s: %w", name, err)
		}
		git := file.Modules.Git
		if git.Protect != nil {
			defaults.ProtectForcePush = *git.Protect
		}
		defaults.Pull = git.Sync.Pull
		defaults.Repositories = git.Sync.Repositories
		break
	}
	return defaults, nil
}

func (s Settings) Allows(remote string) bool {
	name := gitremote.Canonical(remote)
	if name == "" {
		return false
	}
	for _, entry := range s.Repositories {
		if gitremote.Canonical(entry) == name {
			return true
		}
	}
	return false
}

// Implicit child membership is limited to the same GitHub account. Other
// hosts can have nested groups or different ownership rules, so require opt-in.
func (s Settings) owns(parent, child string) bool {
	if s.Allows(child) {
		return true
	}
	p := strings.Split(parent, "/")
	c := strings.Split(child, "/")
	return len(p) == 3 && len(c) == 3 && p[0] == "github.com" && c[0] == p[0] && c[1] == p[1] && c[2] != ""
}
