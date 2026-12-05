package memory

import (
	"fmt"
	"sort"
)

// Reading and deleting for the Memory screen (tui_memscreen.go).

// Unit finds one memory (a guide page too).
func (s *Store) Unit(id string) (Unit, bool) { return s.unit(id) }

// DocInfo is one document of the bank with how many memories came from it.
type DocInfo struct {
	ID, Text string
	Tags     []string
	Units    int
	Guide    bool
}

// Documents: learned and imported documents first (newest last-added first), then the guide pages.
func (s *Store) Documents() []DocInfo {
	n := map[string]int{}
	for _, u := range s.units {
		n[u.DocumentID]++
	}
	var out []DocInfo
	for i := len(s.docs) - 1; i >= 0; i-- {
		d := s.docs[i]
		out = append(out, DocInfo{d.ID, d.Text, d.Tags, n[d.ID], false})
	}
	for _, u := range guideUnits {
		out = append(out, DocInfo{u.ID, u.Text, u.Tags, 1, true})
	}
	return out
}

// UnitsOfKind: the memories of one kind ("" = all); learned and imported ones first, then the guide pages.
func (s *Store) UnitsOfKind(kind string) []Unit {
	var out []Unit
	for i := len(s.units) - 1; i >= 0; i-- {
		if u := s.units[i]; kind == "" || u.Kind == kind {
			out = append(out, u)
		}
	}
	for _, u := range guideUnits {
		if kind == "" || u.Kind == kind {
			out = append(out, u)
		}
	}
	return out
}

// DeleteDocument removes a learned or imported document with its memories and their links. Guide pages stay.
func (s *Store) DeleteDocument(id string) error {
	if guideIDs[id] {
		return fmt.Errorf("%q is a guide page: every client has it, it cannot be deleted", id)
	}
	found := false
	s.docs = filterDocs(s.docs, func(d Doc) bool {
		if d.ID == id {
			found = true
		}
		return d.ID != id
	})
	if !found {
		return fmt.Errorf("no document %q", id)
	}
	gone := map[string]bool{}
	var kept []Unit
	for _, u := range s.units {
		if u.DocumentID == id {
			gone[u.ID] = true
		} else {
			kept = append(kept, u)
		}
	}
	s.units = kept
	var links []Link
	for _, l := range s.links {
		if !gone[l.Source] && !gone[l.Target] {
			links = append(links, l)
		}
	}
	s.links = links
	return nil
}

// DeleteKnowledge removes one knowledge document.
func (s *Store) DeleteKnowledge(id string) error {
	n := len(s.know)
	s.know = filterDocs(s.know, func(d Doc) bool { return d.ID != id })
	if len(s.know) == n {
		return fmt.Errorf("no knowledge document %q", id)
	}
	return nil
}

// ExportKnowledgeDoc is one knowledge document in the shared knowledge-bank format.
func (s *Store) ExportKnowledgeDoc(id string) ([]byte, error) {
	for _, d := range s.know {
		if d.ID == id {
			one := &Store{know: []Doc{d}}
			return one.ExportKnowledge()
		}
	}
	return nil, fmt.Errorf("no knowledge document %q", id)
}

// KnowledgePassages are all passages of the knowledge bank: your documents, then the guide pages.
func (s *Store) KnowledgePassages() []Passage { return append(passages(s.know), guidePassages...) }

var _ = sort.Strings
