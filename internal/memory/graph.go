package memory

import (
	"fmt"
	"sort"
	"strings"
)

// Graph prints a node and its neighbours grouped by link type as an indented text tree (2 hops, capped), with degrees.
func (s *Store) Graph(id string) (string, error) {
	if _, ok := s.unit(id); !ok {
		return "", fmt.Errorf("no memory %q (see /recall, /memory)", id)
	}
	adj := s.adjacency(nil)
	var b strings.Builder
	seen := map[string]bool{id: true}
	var walk func(id string, depth int, indent string)
	walk = func(id string, depth int, indent string) {
		if depth == 2 {
			return
		}
		groups := map[string][]edge{}
		for _, e := range adj[id] {
			groups[e.Type] = append(groups[e.Type], e)
		}
		types := make([]string, 0, len(groups))
		for t := range groups {
			types = append(types, t)
		}
		sort.Strings(types)
		for _, t := range types {
			g := groups[t]
			fmt.Fprintf(&b, "%s%s (%d)\n", indent, t, len(g))
			for i, e := range g {
				if i == 8 {
					fmt.Fprintf(&b, "%s  … +%d more\n", indent, len(g)-8)
					break
				}
				arrow := "→"
				if !e.Out {
					arrow = "←"
				}
				fmt.Fprintf(&b, "%s  %s %s\n", indent, arrow, s.label(e.To))
				if !seen[e.To] {
					seen[e.To] = true
					walk(e.To, depth+1, indent+"    ")
				}
			}
		}
	}
	fmt.Fprintf(&b, "%s\n", s.label(id))
	walk(id, 0, "  ")
	deg := map[string]int{}
	for _, e := range adj[id] {
		deg[e.Type]++
	}
	var ds []string
	for t, n := range deg {
		ds = append(ds, fmt.Sprintf("%s %d", t, n))
	}
	sort.Strings(ds)
	fmt.Fprintf(&b, "degree %d", len(adj[id]))
	if len(ds) > 0 {
		fmt.Fprintf(&b, " (%s)", strings.Join(ds, ", "))
	}
	return b.String(), nil
}

type edge struct {
	To, Type string
	Out      bool
	Weight   float64
}

// adjacency: both directions of every link; types nil = all.
func (s *Store) adjacency(types map[string]bool) map[string][]edge {
	adj := map[string][]edge{}
	for _, l := range s.links {
		if types != nil && !types[l.Type] {
			continue
		}
		adj[l.Source] = append(adj[l.Source], edge{l.Target, l.Type, true, l.Weight})
		adj[l.Target] = append(adj[l.Target], edge{l.Source, l.Type, false, l.Weight})
	}
	return adj
}

// Label is a node's id, kind and the start of its text.
func (s *Store) label(id string) string {
	u, ok := s.unit(id)
	if !ok {
		return id
	}
	t := strings.Join(strings.Fields(u.Text), " ")
	if r := []rune(t); len(r) > 60 {
		t = string(r[:60]) + "…"
	}
	return fmt.Sprintf("%s [%s] %s", id, u.Kind, t)
}

// Label for callers outside the package (overlay).
func (s *Store) Label(id string) string { return s.label(id) }

// Neighbour is one link of a node, seen from it.
type Neighbour struct {
	ID, Type string
	Out      bool
}

// Neighbours lists a node's links, grouped by type, then id.
func (s *Store) Neighbours(id string) []Neighbour {
	var out []Neighbour
	for _, e := range s.adjacency(nil)[id] {
		out = append(out, Neighbour{e.To, e.Type, e.Out})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Type != out[j].Type {
			return out[i].Type < out[j].Type
		}
		return out[i].ID < out[j].ID
	})
	return out
}
