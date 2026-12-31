// Package gitremote compares Git clone addresses without exposing credentials.
package gitremote

import (
	"net/url"
	"path/filepath"
	"strings"
)

func SCPStyle(s string) bool {
	colon := strings.Index(s, ":")
	return colon > 0 && !strings.Contains(s, "://") && !strings.Contains(s[:colon], "/")
}

// Canonical preserves path case on servers where different case may mean
// different repositories. GitHub owners and repository names are case insensitive.
func Canonical(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	var host, path string
	switch {
	case strings.Contains(s, "://"):
		u, err := url.Parse(s)
		if err != nil {
			return ""
		}
		if u.Scheme == "file" && u.Host == "" {
			return filepath.Clean(u.Path)
		}
		if u.Host == "" {
			return ""
		}
		host, path = u.Host, u.Path
	case SCPStyle(s):
		host, path, _ = strings.Cut(s, ":")
		if at := strings.LastIndex(host, "@"); at >= 0 {
			host = host[at+1:]
		}
	case filepath.IsAbs(s):
		return filepath.Clean(s)
	case strings.HasPrefix(s, "./"), strings.HasPrefix(s, "../"):
		return "./" + filepath.Clean(s)
	default:
		host, path, _ = strings.Cut(s, "/")
		if path == "" {
			return s
		}
	}
	host = strings.ToLower(host)
	if host == "github.com" {
		path = strings.ToLower(path)
	}
	return host + "/" + strings.TrimSuffix(strings.Trim(path, "/"), ".git")
}
