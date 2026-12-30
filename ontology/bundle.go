package ontology

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// BundleLink names its ends as "Type/key", so a bundle needs no database ids.
type BundleLink struct {
	Type string `json:"type"`
	From string `json:"from"`
	To   string `json:"to"`
}

// Bundle is a set of objects and links from one source.
type Bundle struct {
	Source     string       `json:"source"`
	Confidence float64      `json:"confidence"`
	Objects    []Object     `json:"objects"`
	Links      []BundleLink `json:"links"`
}

// Connector is a source of ontology content. A SIEM, EDR, CMDB or cloud connector
// implements it; the store applies what it returns with the source's name as
// lineage. Fetch only reads from the source.
type Connector interface {
	Name() string
	Fetch(ctx context.Context) (Bundle, error)
}

// SplitRef splits "Type/key".
func SplitRef(ref string) (typ, key string, err error) {
	typ, key, ok := strings.Cut(strings.TrimSpace(ref), "/")
	if !ok || typ == "" || key == "" {
		return "", "", fmt.Errorf("%w: reference %q must be Type/key", ErrInvalid, ref)
	}
	return typ, strings.TrimSpace(key), nil
}

// Validate checks a whole bundle, so an import is refused before it writes a row.
// A link may name an object the bundle does not hold: the store resolves it.
func (b *Bundle) Validate() error {
	if len(b.Objects) > MaxBundleObjects || len(b.Links) > MaxBundleLinks {
		return fmt.Errorf("%w: at most %d objects and %d links per import", ErrInvalid, MaxBundleObjects, MaxBundleLinks)
	}
	if b.Source = strings.TrimSpace(b.Source); b.Source == "" || len(b.Source) > 100 {
		return fmt.Errorf("%w: a bundle needs a source of at most 100 characters", ErrInvalid)
	}
	if b.Confidence <= 0 || b.Confidence > 1 {
		b.Confidence = 0.8
	}
	for i := range b.Objects {
		if err := ValidateObject(&b.Objects[i]); err != nil {
			return fmt.Errorf("object %d: %w", i+1, err)
		}
	}
	for i, l := range b.Links {
		from, _, err := SplitRef(l.From)
		if err != nil {
			return fmt.Errorf("link %d: %w", i+1, err)
		}
		to, _, err := SplitRef(l.To)
		if err != nil {
			return fmt.Errorf("link %d: %w", i+1, err)
		}
		if err := ValidateLink(l.Type, from, to); err != nil {
			return fmt.Errorf("link %d: %w", i+1, err)
		}
	}
	return nil
}

// ParseJSON reads a bundle.
func ParseJSON(raw []byte) (Bundle, error) {
	var b Bundle
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return b, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return b, b.Validate()
}

// ParseCSV reads objects (columns type, key, name, then one per attribute) or, when
// the header has from and to, links (columns type, from, to with Type/key values).
func ParseCSV(r io.Reader, source string) (Bundle, error) {
	b := Bundle{Source: source}
	cr := csv.NewReader(r)
	cr.TrimLeadingSpace = true
	header, err := cr.Read()
	if err != nil {
		return b, fmt.Errorf("%w: the CSV has no header: %v", ErrInvalid, err)
	}
	col := map[string]int{}
	for i, h := range header {
		h = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))
		if _, dup := col[h]; dup {
			return b, fmt.Errorf("%w: column %q appears twice", ErrInvalid, h)
		}
		col[h] = i
	}
	_, hasFrom := col["from"]
	_, hasTo := col["to"]
	links := hasFrom && hasTo
	if _, ok := col["type"]; !ok {
		return b, fmt.Errorf("%w: the CSV needs a type column", ErrInvalid)
	}
	if _, ok := col["key"]; !ok && !links {
		return b, fmt.Errorf("%w: the CSV needs a key column, or from and to columns for links", ErrInvalid)
	}
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return b, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		get := func(name string) string {
			if i, ok := col[name]; ok {
				return strings.TrimSpace(rec[i])
			}
			return ""
		}
		if links {
			b.Links = append(b.Links, BundleLink{Type: get("type"), From: get("from"), To: get("to")})
		} else {
			o := Object{Type: get("type"), Key: get("key"), Name: get("name"), Attrs: map[string]any{}}
			for name := range col {
				if name != "type" && name != "key" && name != "name" && get(name) != "" {
					o.Attrs[name] = get(name)
				}
			}
			b.Objects = append(b.Objects, o)
		}
		if len(b.Objects) > MaxBundleObjects || len(b.Links) > MaxBundleLinks {
			break // Validate reports the limit
		}
	}
	return b, b.Validate()
}

//go:embed demo/hospital.json
var demoHospital []byte

// DemoHospital is a fictional hospital, for trying the product and for its tests.
// Nothing in it describes a real organisation.
func DemoHospital() (Bundle, error) { return ParseJSON(demoHospital) }

// Graph builds an in-memory graph of a bundle that is complete in itself.
func (b *Bundle) Graph() (*Graph, error) {
	ids := map[string]int64{}
	var objects []*Object
	for i := range b.Objects {
		o := b.Objects[i]
		o.ID = int64(i + 1)
		o.Source, o.Confidence = b.Source, b.Confidence
		ids[o.Type+"/"+o.Key] = o.ID
		objects = append(objects, &o)
	}
	var links []*Link
	for i, l := range b.Links {
		from, to := ids[l.From], ids[l.To]
		if from == 0 || to == 0 {
			return nil, fmt.Errorf("%w: link %d names an unknown object (%s -> %s)", ErrInvalid, i+1, l.From, l.To)
		}
		links = append(links, &Link{ID: int64(i + 1), Type: l.Type, From: from, To: to})
	}
	return NewGraph(objects, links), nil
}
