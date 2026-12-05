package main

// /graph in AI Chat: the memory graph as a full-screen overlay. gonum's Eades force-directed layout places the nodes
// (internal/memory/layout.go); ntcharts' braille canvas draws the edges and node dots. Keys: arrows pan, + and -
// zoom, Tab cycles the link type, n and p pick a node, Enter walks to it, q closes. "/graph <id> --text" prints the tree.

import (
	"fmt"
	"math"
	"strings"

	"github.com/NimbleMarkets/ntcharts/canvas"
	"github.com/NimbleMarkets/ntcharts/canvas/graph"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/viperfoundation/viper-cli/internal/memory"
)

type graphState struct {
	center     string   // "" = the whole bank (linked nodes, capped)
	types      []string // "" (all) then the link types present
	ti         int
	nodes      []string
	links      [][2]string
	pos        map[string][2]float64
	sel        int
	panX, panY float64
	zoom       float64
}

func (m tuiModel) graphCmd(rest string, reply func(string) (tea.Model, tea.Cmd, bool)) (tea.Model, tea.Cmd, bool) {
	text := false
	var id string
	for _, x := range strings.Fields(rest) {
		if x == "--text" {
			text = true
		} else {
			id = x
		}
	}
	mem := m.st.mem()
	if text {
		if id == "" {
			return reply("usage: /graph <id> --text")
		}
		out, err := mem.Graph(id)
		if err != nil {
			return reply(err.Error())
		}
		return reply(out)
	}
	g := &graphState{center: id, types: append([]string{""}, mem.LinkTypes()...), zoom: 1}
	if err := g.rebuild(m.st); err != nil {
		return reply(err.Error())
	}
	m.gv, m.ov = g, ovGraph
	return m, nil, true
}

func (g *graphState) filter() map[string]bool {
	if g.types[g.ti] == "" {
		return nil
	}
	return map[string]bool{g.types[g.ti]: true}
}

// rebuild picks the nodes for the center and link type and lays them out (seeded by the center: the same view looks the same).
func (g *graphState) rebuild(st *chatStore) error {
	mem := st.mem()
	if g.center != "" {
		if _, err := mem.Graph(g.center); err != nil {
			return err
		}
	}
	nodes, links := mem.Neighbourhood(g.center, g.filter(), memory.MaxGraphNodes)
	if len(nodes) == 0 {
		return fmt.Errorf("no links in the memory yet: /reflect, then /remember")
	}
	g.nodes, g.links = nodes, nil
	for _, l := range links {
		g.links = append(g.links, [2]string{l.Source, l.Target})
	}
	var seed uint64 = 1
	for _, r := range g.center {
		seed = seed*31 + uint64(r)
	}
	g.pos = memory.Layout(nodes, g.links, seed)
	g.sel, g.panX, g.panY, g.zoom = 0, 0, 0, 1
	return nil
}

func (m tuiModel) graphKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	g := m.gv
	if g == nil {
		m.ov = ovNone
		return m, nil
	}
	step := 0.1 / g.zoom
	switch k.String() {
	case "q", "esc":
		m.ov, m.gv = ovNone, nil
	case "left":
		g.panX -= step
	case "right":
		g.panX += step
	case "up":
		g.panY += step
	case "down":
		g.panY -= step
	case "+", "=":
		g.zoom = math.Min(g.zoom*1.25, 32)
	case "-", "_":
		g.zoom = math.Max(g.zoom/1.25, 0.25)
	case "tab":
		g.ti = (g.ti + 1) % len(g.types)
		if err := g.rebuild(m.st); err != nil { // this type has no links in view: back to all
			m.flash = err.Error()
			g.ti = 0
			g.rebuild(m.st)
		}
	case "n":
		g.sel = (g.sel + 1) % len(g.nodes)
	case "p":
		g.sel = (g.sel + len(g.nodes) - 1) % len(g.nodes)
	case "enter":
		g.center = g.nodes[g.sel]
		g.rebuild(m.st)
	}
	return m, nil
}

// graphView draws the layout on a braille canvas filling w×h (a head line above, the picked node and the keys below).
func (m tuiModel) graphView(w, h int) string {
	g := m.gv
	if g == nil {
		return ""
	}
	ch := max(h-3, 3)
	cv := g.canvas(w, ch)
	scope := "whole memory"
	if g.center != "" {
		scope = "around " + g.center
	}
	typ := g.types[g.ti]
	if typ == "" {
		typ = "all links"
	}
	head := dim.Render(fmt.Sprintf(" %s · %s · %d nodes, %d links · zoom %.1f", scope, typ, len(g.nodes), len(g.links), g.zoom))
	sel := " " + m.st.mem().Label(g.nodes[g.sel])
	if r := []rune(sel); len(r) > w {
		sel = string(r[:w])
	}
	foot := dim.Render(" arrows pan · +/- zoom · Tab link type · n/p pick · Enter walk to it · q close")
	return lipgloss.JoinVertical(lipgloss.Left, head, cv, sel, foot)
}

// canvas draws the layout on a braille canvas of w×ch cells: edges as dots, nodes as ● (the picked one ◉).
func (g *graphState) canvas(w, ch int) string {
	minX, maxX, minY, maxY := math.Inf(1), math.Inf(-1), math.Inf(1), math.Inf(-1)
	for _, p := range g.pos {
		minX, maxX, minY, maxY = math.Min(minX, p[0]), math.Max(maxX, p[0]), math.Min(minY, p[1]), math.Max(maxY, p[1])
	}
	base := math.Max(math.Max(maxX-minX, maxY-minY)*1.2, 1e-6)
	span := base / g.zoom
	cx, cy := (minX+maxX)/2+g.panX*base, (minY+maxY)/2+g.panY*base
	aspect := float64(w*2) / float64(ch*4) // braille dots are square
	grid := graph.NewBrailleGrid(w, ch, cx-span*aspect/2, cx+span*aspect/2, cy-span/2, cy+span/2)
	at := func(id string) canvas.Point {
		p := g.pos[id]
		return grid.GridPoint(canvas.Float64Point{X: p[0], Y: p[1]})
	}
	for _, l := range g.links {
		brailleLine(grid, at(l[0]), at(l[1]))
	}
	c := canvas.New(w, ch)
	graph.DrawBraillePatterns(&c, canvas.Point{}, grid.BraillePatterns(), lipgloss.NewStyle().Foreground(lipgloss.Color("8")))
	for i, id := range g.nodes {
		p := at(id)
		st, r := lipgloss.NewStyle().Foreground(accent), '●'
		if i == g.sel {
			st, r = lipgloss.NewStyle().Foreground(lipgloss.Color("11")).Bold(true), '◉'
		}
		c.SetRuneWithStyle(canvas.Point{X: p.X / 2, Y: p.Y / 4}, r, st)
	}
	return c.View()
}

func iabs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// brailleLine sets the braille dots between two grid points (Bresenham).
func brailleLine(g *graph.BrailleGrid, a, b canvas.Point) {
	dx, dy := iabs(b.X-a.X), -iabs(b.Y-a.Y)
	sx, sy := 1, 1
	if a.X > b.X {
		sx = -1
	}
	if a.Y > b.Y {
		sy = -1
	}
	e := dx + dy
	for i := 0; i < 8192; i++ {
		g.Set(a)
		if a.X == b.X && a.Y == b.Y {
			return
		}
		e2 := 2 * e
		if e2 >= dy {
			e += dy
			a.X += sx
		}
		if e2 <= dx {
			e += dx
			a.Y += sy
		}
	}
}
