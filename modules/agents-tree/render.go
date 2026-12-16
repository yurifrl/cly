package agentstree

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/tree"
)

var (
	sessionStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("12"))
	numberStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	enumStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("8")).MarginRight(1)
	nameStyle    = lipgloss.NewStyle().Bold(true)
	dimStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	kindStyles   = map[string]lipgloss.Style{
		"claude": lipgloss.NewStyle().Foreground(lipgloss.Color("208")),
		"omp":    lipgloss.NewStyle().Foreground(lipgloss.Color("13")),
		"pi":     lipgloss.NewStyle().Foreground(lipgloss.Color("10")),
	}
)

// render draws the tree like the multiplexer's sidebar: one root per session, one
// line per tab, and the tab's agents nested under it.
func render(t Tree) string {
	var parts []string
	for _, s := range t.Sessions {
		root := newTree(sessionStyle.Render(s.Name))
		for _, tab := range s.Tabs {
			node := newTree(numberStyle.Render(fmt.Sprintf("%2d", tab.Number)) + " " + tab.Title)
			for _, b := range tab.Blocks {
				for _, a := range b.Agents {
					node.Child(agentLine(a))
				}
			}
			root.Child(node)
		}
		parts = append(parts, root.String())
	}
	if len(t.Unanchored) > 0 {
		root := newTree(sessionStyle.Render("outside " + muxTitle(t.Mux)))
		for _, a := range t.Unanchored {
			root.Child(agentLine(a) + " " + dimStyle.Render(fmt.Sprintf("pid %d", a.PID)))
		}
		parts = append(parts, root.String())
	}
	return strings.Join(parts, "\n")
}

// muxTitle is the multiplexer's name as its app writes it ("Tern", "Rex").
func muxTitle(mux string) string {
	if mux == "" {
		return ""
	}
	return strings.ToUpper(mux[:1]) + mux[1:]
}

func newTree(label string) *tree.Tree {
	return tree.Root(label).EnumeratorStyle(enumStyle)
}

// agentLine is "kind  name  session-id"; the name is left out when unknown.
func agentLine(a Agent) string {
	style, ok := kindStyles[a.Kind]
	if !ok {
		style = lipgloss.NewStyle()
	}
	fields := []string{style.Render(fmt.Sprintf("%-6s", a.Kind))}
	if a.Name != "" {
		fields = append(fields, nameStyle.Render(a.Name))
	}
	id := a.SessionID
	if id == "" {
		id = "(session id unknown)"
	}
	fields = append(fields, dimStyle.Render(id))
	return strings.Join(fields, "  ")
}
