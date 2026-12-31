package gitsync

import "testing"

func TestAllowlistUsesRemoteIdentity(t *testing.T) {
	settings := Settings{Repositories: []string{"github.com/yurifrl/dotfiles"}}
	for _, remote := range []string{"git@github.com:yurifrl/DotFiles.git", "https://github.com/Yurifrl/DotFiles.git", "ssh://git@github.com/Yurifrl/DotFiles.git"} {
		if !settings.Allows(remote) {
			t.Errorf("missed %q", remote)
		}
	}
	for _, remote := range []string{"", "git@github.com:other/dotfiles.git", "git@github.com:yurifrl/dotfiles-backup.git", "https://github.com@other.example/yurifrl/dotfiles.git", "ssh://git@github.com:2022/yurifrl/dotfiles", "./github.com/yurifrl/dotfiles"} {
		if settings.Allows(remote) {
			t.Errorf("unexpectedly allowed %q", remote)
		}
	}
	if settings.owns("github.com/yurifrl/dotfiles", "github.com/other/marketplace") {
		t.Fatal("third-party module incorrectly managed")
	}
	if !settings.owns("github.com/yurifrl/dotfiles", "github.com/yurifrl/cly") {
		t.Fatal("missing owned module")
	}
}
