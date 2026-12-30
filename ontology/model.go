// Package ontology is the defensive model of an environment: what exists, what it
// holds, who can reach it, what protects it and why it matters.
//
// The package is pure: it knows no database, no network and no language model. The
// store is db/ontology.go. The shape (typed objects, typed links, lineage on both,
// changes that people certify) follows the usual ontology platforms.
package ontology

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Object types.
const (
	Asset           = "Asset"
	Identity        = "Identity"
	DataStore       = "DataStore"
	DataClass       = "DataClass"
	BusinessService = "BusinessService"
	Control         = "Control"
	Weakness        = "Weakness"
	Decoy           = "Decoy"
)

// Link types.
const (
	RunsOn       = "runs_on"
	Stores       = "stores"
	ClassifiedAs = "classified_as"
	Supports     = "supports"
	CanAccess    = "can_access"
	Reaches      = "reaches"
	ProtectedBy  = "protected_by"
	AffectedBy   = "affected_by"
)

// ObjectTypes lists every object type, in display order.
var ObjectTypes = []string{Asset, DataStore, DataClass, BusinessService, Identity, Weakness, Control, Decoy}

// LinkRule says which types a link may connect, and what it means.
type LinkRule struct {
	Type    string   `json:"type"`
	From    []string `json:"from"`
	To      []string `json:"to"`
	Meaning string   `json:"meaning"`
}

// LinkRules is the vocabulary of links. A link outside it is refused, so a graph
// read by the scorer and the mirror never holds a relation they do not understand.
var LinkRules = []LinkRule{
	{RunsOn, []string{DataStore, BusinessService, Asset, Decoy}, []string{Asset}, "lives on this machine"},
	{Stores, []string{DataStore, Asset}, []string{DataClass}, "holds this kind of data"},
	{ClassifiedAs, []string{DataClass, DataStore, Asset}, []string{DataClass}, "falls under this wider class"},
	{Supports, []string{Asset, DataStore}, []string{BusinessService}, "the service stops without it"},
	{CanAccess, []string{Identity}, []string{Asset, DataStore}, "may sign in to or open it"},
	{Reaches, []string{Asset}, []string{Asset}, "can open a network connection to it"},
	{ProtectedBy, []string{Asset, DataStore, Identity}, []string{Control}, "is covered by this control"},
	{AffectedBy, []string{Asset, DataStore, Identity}, []string{Weakness}, "has this weakness"},
}

// Limits of one object and one bundle.
const (
	MaxKeyLen        = 200
	MaxNameLen       = 300
	MaxAttrs         = 40
	MaxAttrValueLen  = 2000
	MaxBundleObjects = 20000
	MaxBundleLinks   = 100000
)

// ErrInvalid marks content the ontology refuses.
var ErrInvalid = errors.New("invalid ontology content")

// Lineage is where a statement comes from and whether a person stands behind it.
type Lineage struct {
	Source      string    `json:"source"`
	Confidence  float64   `json:"confidence"`
	Certified   bool      `json:"certified"`
	CertifiedBy string    `json:"certified_by,omitempty"`
	LastSeen    time.Time `json:"last_seen"`
}

// Object is one thing of the environment. Key is its stable name within its type.
type Object struct {
	ID    int64          `json:"id"`
	Type  string         `json:"type"`
	Key   string         `json:"key"`
	Name  string         `json:"name"`
	Attrs map[string]any `json:"attrs"`
	Lineage
}

// Link connects two objects.
type Link struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
	From int64  `json:"from"`
	To   int64  `json:"to"`
	Lineage
}

// Str returns a text attribute in lower case, or "".
func (o *Object) Str(name string) string {
	s, _ := o.Attrs[name].(string)
	return strings.ToLower(strings.TrimSpace(s))
}

// Num returns a numeric attribute, or def. CSV imports carry numbers as text.
func (o *Object) Num(name string, def float64) float64 {
	switch v := o.Attrs[name].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case string:
		var f float64
		if _, err := fmt.Sscanf(strings.TrimSpace(v), "%g", &f); err == nil {
			return f
		}
	}
	return def
}

// Bool returns a yes/no attribute.
func (o *Object) Bool(name string) bool {
	switch v := o.Attrs[name].(type) {
	case bool:
		return v
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "1", "true", "yes", "y":
			return true
		}
	}
	return false
}

// List returns a list attribute. A text value is split at ";" and ",".
func (o *Object) List(name string) []string {
	var out []string
	switch v := o.Attrs[name].(type) {
	case []any:
		for _, e := range v {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
	case []string:
		out = v
	case string:
		out = strings.FieldsFunc(v, func(r rune) bool { return r == ';' || r == ',' })
	}
	norm := make([]string, 0, len(out))
	for _, s := range out {
		if s = strings.ToLower(strings.TrimSpace(s)); s != "" {
			norm = append(norm, s)
		}
	}
	return norm
}

var (
	keyRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/@ -]*$`)
	attrRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	// secretAttrRe names attributes that would hold a secret. The ontology says that
	// a credential exists and where, never what it is.
	secretAttrRe = regexp.MustCompile(`(?:^|_)(?:password|passwd|pwd|secret|token|api_?key|private_?key)$`)
)

// ValidateObject checks and normalises the identity and the attributes of o.
func ValidateObject(o *Object) error {
	o.Key, o.Name = strings.TrimSpace(o.Key), strings.TrimSpace(o.Name)
	if !slices.Contains(ObjectTypes, o.Type) {
		return fmt.Errorf("%w: unknown object type %q", ErrInvalid, o.Type)
	}
	if len(o.Key) > MaxKeyLen || !keyRe.MatchString(o.Key) {
		return fmt.Errorf("%w: %s key %q", ErrInvalid, o.Type, o.Key)
	}
	if o.Name == "" {
		o.Name = o.Key
	}
	if len(o.Name) > MaxNameLen {
		return fmt.Errorf("%w: the name of %s is too long", ErrInvalid, o.Key)
	}
	if len(o.Attrs) > MaxAttrs {
		return fmt.Errorf("%w: %s has more than %d attributes", ErrInvalid, o.Key, MaxAttrs)
	}
	for name, v := range o.Attrs {
		if !attrRe.MatchString(name) {
			return fmt.Errorf("%w: attribute name %q of %s", ErrInvalid, name, o.Key)
		}
		if secretAttrRe.MatchString(name) {
			return fmt.Errorf("%w: attribute %q of %s looks like a secret; record where it is stored, not its value", ErrInvalid, name, o.Key)
		}
		switch t := v.(type) {
		case nil, bool, float64, int:
		case string:
			if len(t) > MaxAttrValueLen {
				return fmt.Errorf("%w: attribute %q of %s is too long", ErrInvalid, name, o.Key)
			}
		case []any:
			for _, e := range t {
				if s, ok := e.(string); !ok || len(s) > MaxAttrValueLen || len(t) > 100 {
					return fmt.Errorf("%w: attribute %q of %s must be a short list of texts", ErrInvalid, name, o.Key)
				}
			}
		default:
			return fmt.Errorf("%w: attribute %q of %s must be a text, number, yes/no or list", ErrInvalid, name, o.Key)
		}
	}
	return nil
}

// ValidateLink checks that a link of this type may connect these object types.
func ValidateLink(link, from, to string) error {
	for _, r := range LinkRules {
		if r.Type != link {
			continue
		}
		if slices.Contains(r.From, from) && slices.Contains(r.To, to) {
			return nil
		}
		return fmt.Errorf("%w: %s cannot connect %s to %s", ErrInvalid, link, from, to)
	}
	return fmt.Errorf("%w: unknown link type %q", ErrInvalid, link)
}

// Graph is a read-only view of an ontology with its links indexed.
type Graph struct {
	Objects []*Object
	Links   []*Link

	byID  map[int64]*Object
	byKey map[string]*Object
	out   map[string]map[int64][]int64
	in    map[string]map[int64][]int64
}

// NewGraph indexes objects and links. A link to an unknown object is dropped.
func NewGraph(objects []*Object, links []*Link) *Graph {
	g := &Graph{Objects: objects, byID: map[int64]*Object{}, byKey: map[string]*Object{},
		out: map[string]map[int64][]int64{}, in: map[string]map[int64][]int64{}}
	for _, o := range objects {
		g.byID[o.ID] = o
		g.byKey[o.Type+"/"+o.Key] = o
	}
	for _, l := range links {
		if g.byID[l.From] == nil || g.byID[l.To] == nil {
			continue
		}
		g.Links = append(g.Links, l)
		if g.out[l.Type] == nil {
			g.out[l.Type], g.in[l.Type] = map[int64][]int64{}, map[int64][]int64{}
		}
		g.out[l.Type][l.From] = append(g.out[l.Type][l.From], l.To)
		g.in[l.Type][l.To] = append(g.in[l.Type][l.To], l.From)
	}
	return g
}

// Get returns the object with this id, or nil.
func (g *Graph) Get(id int64) *Object { return g.byID[id] }

// Find returns the object with this type and key, or nil.
func (g *Graph) Find(typ, key string) *Object { return g.byKey[typ+"/"+key] }

// Out returns the objects id points to over a link type.
func (g *Graph) Out(link string, id int64) []*Object { return g.resolve(g.out[link][id]) }

// In returns the objects that point to id over a link type.
func (g *Graph) In(link string, id int64) []*Object { return g.resolve(g.in[link][id]) }

// OfType returns every object of a type.
func (g *Graph) OfType(typ string) []*Object {
	var out []*Object
	for _, o := range g.Objects {
		if o.Type == typ {
			out = append(out, o)
		}
	}
	return out
}

func (g *Graph) resolve(ids []int64) []*Object {
	out := make([]*Object, 0, len(ids))
	for _, id := range ids {
		out = append(out, g.byID[id])
	}
	return out
}
