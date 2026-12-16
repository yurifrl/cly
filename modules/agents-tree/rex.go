package agentstree

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
)

// rexList is the subset of `rex ls --json` the tree needs: the sessions in
// sidebar order.
type rexList struct {
	Sessions []struct {
		SessionID string `json:"session_id"`
		Label     string `json:"label"`
	} `json:"sessions"`
}

// rexSession is the subset of `rex session inspect --json` the tree needs.
// A Rex window is a tab; its blocks sit in layers.
type rexSession struct {
	Windows []struct {
		WindowID       string `json:"window_id"`
		Label          string `json:"label"`
		FocusedBlockID string `json:"focused_block_id"`
		Layers         []struct {
			Blocks []struct {
				BlockID string `json:"block_id"`
				Label   string `json:"label"`
			} `json:"blocks"`
		} `json:"layers"`
	} `json:"windows"`
}

// rexCalls bounds the `rex block call` processes running at once.
const rexCalls = 8

// rexSessions reads every Rex session with its tabs and blocks. A block's
// title and directory are not in the session listing, so each block is asked
// for them; a block that does not answer (not a terminal) keeps its label.
func rexSessions(ctx context.Context, s sys) ([]Session, error) {
	var list rexList
	if err := rexJSON(ctx, s, &list, "ls", "--json"); err != nil {
		return nil, err
	}
	out := make([]Session, 0, len(list.Sessions))
	for _, ls := range list.Sessions {
		var in rexSession
		if err := rexJSON(ctx, s, &in, "session", "inspect", ls.SessionID, "--json"); err != nil {
			return nil, err
		}
		out = append(out, in.session(ls.SessionID, ls.Label))
	}

	var wg sync.WaitGroup
	slots := make(chan struct{}, rexCalls)
	for si := range out {
		for ti := range out[si].Tabs {
			for bi := range out[si].Tabs[ti].Blocks {
				b := &out[si].Tabs[ti].Blocks[bi]
				wg.Add(1)
				slots <- struct{}{}
				go func() {
					defer wg.Done()
					defer func() { <-slots }()
					rexBlockDetails(ctx, s, b)
				}()
			}
		}
	}
	wg.Wait()
	for si := range out {
		for ti := range out[si].Tabs {
			out[si].Tabs[ti].Title = tabTitle(out[si].Tabs[ti])
		}
	}
	return out, nil
}

// session converts one inspected session into a model session with empty
// agent lists. Rex names an unnamed tab "Window <id suffix>", which its
// sidebar does not show; such a tab has no name here either.
func (in rexSession) session(id, label string) Session {
	sess := Session{Ref: id, Name: label, Tabs: []Tab{}}
	for i, w := range in.Windows {
		tab := Tab{Ref: w.WindowID, Number: i + 1, Blocks: []Block{}}
		if !rexDefaultLabel(w.Label, w.WindowID) {
			tab.Name = w.Label
		}
		for _, l := range w.Layers {
			for _, b := range l.Blocks {
				tab.Blocks = append(tab.Blocks, Block{
					Ref: b.BlockID, Title: b.Label, Agents: []Agent{},
					key: b.BlockID, focused: b.BlockID == w.FocusedBlockID,
				})
			}
		}
		sess.Tabs = append(sess.Tabs, tab)
	}
	return sess
}

// rexDefaultLabel reports whether label is the one Rex generates for a
// window nobody named: "Window " plus the last 8 characters of its id.
func rexDefaultLabel(label, windowID string) bool {
	suffix, ok := strings.CutPrefix(label, "Window ")
	return ok && len(suffix) == 8 && strings.HasSuffix(windowID, suffix)
}

// rexBlockDetails fills b's title and directory from the block itself.
func rexBlockDetails(ctx context.Context, s sys, b *Block) {
	var title struct {
		Title string `json:"title"`
	}
	if rexJSON(ctx, s, &title, "block", "call", "-b", b.Ref, "title") == nil && title.Title != "" {
		b.Title = title.Title
	}
	var pwd struct {
		PWD string `json:"pwd"`
	}
	if rexJSON(ctx, s, &pwd, "block", "call", "-b", b.Ref, "pwd") == nil {
		b.CWD = rexPath(pwd.PWD)
	}
}

// rexPath returns the path of the file://host/path URL a terminal reports as
// its directory; a plain path is returned as is.
func rexPath(pwd string) string {
	if u, err := url.Parse(pwd); err == nil && u.Scheme == "file" {
		return u.Path
	}
	return pwd
}

// rexJSON runs rex and decodes its JSON output into v. A scan never starts
// a Rex server that is not running.
func rexJSON(ctx context.Context, s sys, v any, args ...string) error {
	out, err := s.run(ctx, "rex", append([]string{"--autostart=false"}, args...)...)
	if err != nil {
		return muxError("rex", err)
	}
	if err := json.Unmarshal(out, v); err != nil {
		return fmt.Errorf("parse rex %s output: %w", args[0], err)
	}
	return nil
}
