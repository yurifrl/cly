// Package agentstree lists every session of the terminal multiplexer in use
// (Tern or Rex) with its tabs and blocks, and
// under each block the coding-agent processes (claude, omp, pi) running in
// it, with their session ids and names. It backs `cly agents tree`.
package agentstree

// Agent kinds the scan knows.
const (
	KindClaude = "claude"
	KindOmp    = "omp"
	KindPi     = "pi"
)

// Multiplexers the scan can read.
const (
	MuxTern = "tern"
	MuxRex  = "rex"
)

// Tree is the whole listing: the multiplexer's sessions in sidebar order,
// plus agents whose process could not be anchored to any of its blocks.
//
// Tern ids are numbers (ID); Rex ids are strings such as "block:01a2..."
// (Ref, with ID left 0).
type Tree struct {
	Mux        string    `json:"mux"`
	Sessions   []Session `json:"sessions"`
	Unanchored []Agent   `json:"unanchored"`
}

// Session is one session (a sidebar group such as "WIP").
type Session struct {
	ID     int64  `json:"id"`
	Ref    string `json:"ref,omitempty"`
	Name   string `json:"name"`
	Window string `json:"window"` // Tern window key; "" is the first window
	Shown  bool   `json:"shown"`
	Tabs   []Tab  `json:"tabs"`
}

// Tab is one tab of a session. Name is the tab's own name (often empty);
// Title is what the sidebar shows: Name, else the focused block's title.
type Tab struct {
	ID     int64   `json:"id"`
	Ref    string  `json:"ref,omitempty"`
	Number int     `json:"number"`
	Name   string  `json:"name"`
	Title  string  `json:"title"`
	Blocks []Block `json:"blocks"`
}

// Block is one pane of a tab.
type Block struct {
	ID     int64   `json:"id"`
	Ref    string  `json:"ref,omitempty"`
	Title  string  `json:"title"`
	CWD    string  `json:"cwd"`
	Agents []Agent `json:"agents"`

	key         string // value of the multiplexer's pane variable in the block's processes
	focused     bool
	sessionFile string // session file Tern reports for the pane (omp sets it)
}

// Agent is one coding-agent process.
type Agent struct {
	Kind      string `json:"kind"`
	PID       int    `json:"pid"`
	SessionID string `json:"session_id"`
	Name      string `json:"name"`
	CWD       string `json:"cwd"`
}

// Walk calls fn for every anchored agent with the session, tab and block
// holding it.
func (t Tree) Walk(fn func(s Session, tab Tab, b Block, a Agent)) {
	for _, s := range t.Sessions {
		for _, tab := range s.Tabs {
			for _, b := range tab.Blocks {
				for _, a := range b.Agents {
					fn(s, tab, b, a)
				}
			}
		}
	}
}
