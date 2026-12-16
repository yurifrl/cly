package agentstree

import (
	"encoding/json"
	"fmt"
	"strconv"
)

// ternInspect is the subset of `tern inspect --json` the tree needs. It is
// `tern ls --json` (sessions) plus panes (omp_session_file) and clients
// (which windows exist), so one call per window covers everything.
type ternInspect struct {
	Clients []struct {
		Window string `json:"window"`
		Kind   string `json:"kind"`
	} `json:"clients"`
	Panes []struct {
		Pane           int64   `json:"pane"`
		OmpSessionFile *string `json:"omp_session_file"`
	} `json:"panes"`
	Sessions []struct {
		ID    int64  `json:"id"`
		Name  string `json:"name"`
		Shown bool   `json:"shown"`
		Tabs  []struct {
			ID     int64   `json:"id"`
			Number int     `json:"number"`
			Name   *string `json:"name"`
			Blocks []struct {
				ID      int64  `json:"id"`
				Title   string `json:"title"`
				CWD     string `json:"cwd"`
				Browser string `json:"browser"`
				Focused bool   `json:"focused"`
			} `json:"blocks"`
		} `json:"tabs"`
	} `json:"sessions"`
}

func parseInspect(data []byte) (ternInspect, error) {
	var in ternInspect
	if err := json.Unmarshal(data, &in); err != nil {
		return in, fmt.Errorf("parse tern inspect output: %w", err)
	}
	return in, nil
}

// windowKeys returns the distinct keys of the windows attached to Tern.
func (in ternInspect) windowKeys() []string {
	seen := map[string]bool{}
	var keys []string
	for _, c := range in.Clients {
		if c.Kind == "window" && !seen[c.Window] {
			seen[c.Window] = true
			keys = append(keys, c.Window)
		}
	}
	return keys
}

// sessions converts one window's inspect output into model sessions in
// sidebar order, with empty agent lists.
func (in ternInspect) sessions(window string) []Session {
	paneFile := map[int64]string{}
	for _, p := range in.Panes {
		if p.OmpSessionFile != nil {
			paneFile[p.Pane] = *p.OmpSessionFile
		}
	}
	out := make([]Session, 0, len(in.Sessions))
	for _, s := range in.Sessions {
		sess := Session{ID: s.ID, Name: s.Name, Window: window, Shown: s.Shown, Tabs: []Tab{}}
		for _, t := range s.Tabs {
			tab := Tab{ID: t.ID, Number: t.Number, Blocks: []Block{}}
			if t.Name != nil {
				tab.Name = *t.Name
			}
			for _, b := range t.Blocks {
				title := b.Title
				if title == "" {
					title = b.Browser
				}
				tab.Blocks = append(tab.Blocks, Block{
					ID: b.ID, Title: title, CWD: b.CWD, Agents: []Agent{},
					key: strconv.FormatInt(b.ID, 10), focused: b.Focused, sessionFile: paneFile[b.ID],
				})
			}
			tab.Title = tabTitle(tab)
			sess.Tabs = append(sess.Tabs, tab)
		}
		out = append(out, sess)
	}
	return out
}

// tabTitle mirrors the sidebar: the tab's name, else its focused block's
// title, else its first block's title.
func tabTitle(t Tab) string {
	if t.Name != "" {
		return t.Name
	}
	for _, b := range t.Blocks {
		if b.focused && b.Title != "" {
			return b.Title
		}
	}
	for _, b := range t.Blocks {
		if b.Title != "" {
			return b.Title
		}
	}
	return ""
}
