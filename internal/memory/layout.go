package memory

import (
	"math/rand/v2"
	"sort"

	"gonum.org/v1/gonum/graph"
	"gonum.org/v1/gonum/graph/iterator"
	"gonum.org/v1/gonum/graph/layout"
	"gonum.org/v1/gonum/graph/simple"
	"gonum.org/v1/gonum/spatial/r2"
)

// MaxGraphNodes caps what the graph overlay draws.
const MaxGraphNodes = 200

// LinkTypes lists the link types in the bank, sorted.
func (s *Store) LinkTypes() []string {
	m := map[string]bool{}
	for _, l := range s.links {
		m[l.Type] = true
	}
	var out []string
	for t := range m {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

// Neighbourhood is the nodes within 2 hops of center over the given link types (nil = all) and the links among them,
// capped at max nodes (nearest first). center "" = the whole bank's linked nodes, best connected first.
func (s *Store) Neighbourhood(center string, types map[string]bool, max int) ([]string, []Link) {
	adj := s.adjacency(types)
	var nodes []string
	in := map[string]bool{}
	add := func(id string) bool {
		if in[id] || len(nodes) >= max {
			return false
		}
		in[id] = true
		nodes = append(nodes, id)
		return true
	}
	if center == "" {
		var all []string
		for id := range adj {
			all = append(all, id)
		}
		sort.Slice(all, func(i, j int) bool {
			if len(adj[all[i]]) != len(adj[all[j]]) {
				return len(adj[all[i]]) > len(adj[all[j]])
			}
			return all[i] < all[j]
		})
		for _, id := range all {
			add(id)
		}
	} else {
		front := []string{center}
		add(center)
		for hop := 0; hop < 2; hop++ {
			var next []string
			for _, id := range front {
				es := append([]edge{}, adj[id]...)
				sort.Slice(es, func(i, j int) bool { return es[i].To < es[j].To })
				for _, e := range es {
					if add(e.To) {
						next = append(next, e.To)
					}
				}
			}
			front = next
		}
	}
	var links []Link
	for _, l := range s.links {
		if in[l.Source] && in[l.Target] && (types == nil || types[l.Type]) {
			links = append(links, l)
		}
	}
	return nodes, links
}

type coords map[int64]r2.Vec

func (c coords) IsInitialized() bool          { return len(c) != 0 }
func (c coords) SetCoord2(id int64, p r2.Vec) { c[id] = p }
func (c coords) Coord2(id int64) r2.Vec       { return c[id] }

// ordered makes gonum's node order the given one: map order would make a fixed seed lay out differently each run.
type ordered struct {
	*simple.UndirectedGraph
	nodes []graph.Node
}

func (o ordered) Nodes() graph.Nodes { return iterator.NewOrderedNodes(o.nodes) }

// Layout places ids on a plane with gonum's Eades force-directed layout (linked nodes attract, all repel).
// The same ids, edges and seed always give the same positions.
func Layout(ids []string, edges [][2]string, seed uint64) map[string][2]float64 {
	g := simple.NewUndirectedGraph()
	idx := map[string]int64{}
	o := ordered{UndirectedGraph: g}
	for i, id := range ids {
		idx[id] = int64(i)
		n := simple.Node(i)
		g.AddNode(n)
		o.nodes = append(o.nodes, n)
	}
	for _, e := range edges {
		a, ok1 := idx[e[0]]
		b, ok2 := idx[e[1]]
		if ok1 && ok2 && a != b {
			g.SetEdge(g.NewEdge(simple.Node(a), simple.Node(b)))
		}
	}
	eades := layout.EadesR2{Repulsion: 1, Rate: 0.05, Updates: 300, Theta: 0.2, Src: rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)}
	c := coords{}
	for eades.Update(o, c) {
	}
	out := map[string][2]float64{}
	for i, id := range ids {
		p := c[int64(i)]
		out[id] = [2]float64{p.X, p.Y}
	}
	return out
}
