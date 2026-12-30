package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/Autumn-27/artex/ontology"
)

// OntologyStore keeps the defensive ontology (package ontology) in PostgreSQL.
type OntologyStore struct{ db *DB }

// Ontology returns the ontology store.
func (d *DB) Ontology() *OntologyStore { return &OntologyStore{db: d} }

// Ontology returns the ontology store of the same database.
func (s *AssetStore) Ontology() *OntologyStore { return &OntologyStore{db: s.db} }

var (
	ErrOntologyNotFound = errors.New("not found in the ontology")
	ErrProposalDecided  = errors.New("the proposal is already decided")
)

const (
	maxPendingProposals = 500
	maxProposalReason   = 1000
)

const ontoObjectCols = `id, type, key, name, attrs, source, confidence, certified_by, last_seen`

func scanOntoObject(sc interface{ Scan(...any) error }) (*ontology.Object, error) {
	var o ontology.Object
	var attrs []byte
	if err := sc.Scan(&o.ID, &o.Type, &o.Key, &o.Name, &attrs, &o.Source, &o.Confidence, &o.CertifiedBy, &o.LastSeen); err != nil {
		return nil, err
	}
	o.Certified = o.CertifiedBy != ""
	o.Attrs = map[string]any{}
	return &o, json.Unmarshal(attrs, &o.Attrs)
}

// Graph loads the whole ontology.
func (s *OntologyStore) Graph(ctx context.Context) (*ontology.Graph, error) {
	// One snapshot, so no link names an object the other query did not see.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT `+ontoObjectCols+` FROM onto_objects ORDER BY type, key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var objects []*ontology.Object
	for rows.Next() {
		o, err := scanOntoObject(rows)
		if err != nil {
			return nil, err
		}
		objects = append(objects, o)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	lrows, err := tx.QueryContext(ctx, `SELECT id, type, from_id, to_id, source, confidence, certified_by, last_seen FROM onto_links ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer lrows.Close()
	var links []*ontology.Link
	for lrows.Next() {
		var l ontology.Link
		if err := lrows.Scan(&l.ID, &l.Type, &l.From, &l.To, &l.Source, &l.Confidence, &l.CertifiedBy, &l.LastSeen); err != nil {
			return nil, err
		}
		l.Certified = l.CertifiedBy != ""
		links = append(links, &l)
	}
	return ontology.NewGraph(objects, links), lrows.Err()
}

// ApplyResult counts what an import changed.
type ApplyResult struct {
	Created   int `json:"created"`
	Updated   int `json:"updated"`
	Unchanged int `json:"unchanged"`
	Links     int `json:"links"`
}

// Apply writes a bundle: new objects are added, known ones get the attributes the
// bundle names. A certified object whose content changes loses its certification,
// because the person certified something else. actor is who asked for it.
func (s *OntologyStore) Apply(ctx context.Context, b ontology.Bundle, actor string) (ApplyResult, error) {
	return s.apply(ctx, b, actor, false)
}

func (s *OntologyStore) apply(ctx context.Context, b ontology.Bundle, actor string, certify bool) (ApplyResult, error) {
	var res ApplyResult
	if err := b.Validate(); err != nil {
		return res, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return res, err
	}
	defer tx.Rollback()
	if res, err = applyBundle(ctx, tx, b, actor, certify); err != nil {
		return ApplyResult{}, err
	}
	return res, tx.Commit()
}

func applyBundle(ctx context.Context, tx *sql.Tx, b ontology.Bundle, actor string, certify bool) (ApplyResult, error) {
	var res ApplyResult
	// Imports run one at a time: two bundles that name the same objects in another
	// order would otherwise deadlock on the rows.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext('onto_apply'))`); err != nil {
		return res, err
	}
	by := ""
	if certify {
		by = actor
	}
	ids := map[string]int64{}
	for i := range b.Objects {
		o := &b.Objects[i]
		cur, err := scanOntoObject(tx.QueryRowContext(ctx, `SELECT `+ontoObjectCols+` FROM onto_objects WHERE type=$1 AND key=$2 FOR UPDATE`, o.Type, o.Key))
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return res, err
		}
		if cur == nil {
			attrs, _ := json.Marshal(orEmpty(o.Attrs))
			var id int64
			if err := tx.QueryRowContext(ctx, `INSERT INTO onto_objects(type, key, name, attrs, source, confidence, certified_by, certified_at)
VALUES ($1,$2,$3,$4,$5,$6,$7::text, CASE WHEN $7::text <> '' THEN now() END) RETURNING id`, o.Type, o.Key, o.Name, string(attrs), b.Source, b.Confidence, by).Scan(&id); err != nil {
				return res, err
			}
			ids[o.Type+"/"+o.Key] = id
			res.Created++
			if err := ontoEvent(ctx, tx, id, "created", actor, map[string]any{"source": b.Source}); err != nil {
				return res, err
			}
			continue
		}
		ids[o.Type+"/"+o.Key] = cur.ID
		// The incoming attributes went through JSON or CSV, the stored ones through
		// JSON: compare them in one form.
		incoming := map[string]any{}
		raw, _ := json.Marshal(orEmpty(o.Attrs))
		_ = json.Unmarshal(raw, &incoming)
		changed := map[string]any{}
		for k, v := range incoming {
			if !reflect.DeepEqual(cur.Attrs[k], v) {
				changed[k] = map[string]any{"from": cur.Attrs[k], "to": v}
				cur.Attrs[k] = v
			}
		}
		// A bundle that gives no name repeats the key; that never renames.
		if o.Name != cur.Name && o.Name != o.Key {
			changed["name"] = map[string]any{"from": cur.Name, "to": o.Name}
			cur.Name = o.Name
		}
		if len(changed) == 0 && !certify {
			if _, err := tx.ExecContext(ctx, `UPDATE onto_objects SET last_seen=now() WHERE id=$1`, cur.ID); err != nil {
				return res, err
			}
			res.Unchanged++
			continue
		}
		attrs, _ := json.Marshal(cur.Attrs)
		if _, err := tx.ExecContext(ctx, `UPDATE onto_objects SET name=$2, attrs=$3, source=$4, confidence=$5, certified_by=$6::text,
certified_at=CASE WHEN $6::text <> '' THEN now() END, last_seen=now(), updated_at=now() WHERE id=$1`, cur.ID, cur.Name, string(attrs), b.Source, b.Confidence, by); err != nil {
			return res, err
		}
		res.Updated++
		if err := ontoEvent(ctx, tx, cur.ID, "updated", actor, map[string]any{"source": b.Source, "changed": changed, "certification_lost": cur.Certified && !certify}); err != nil {
			return res, err
		}
	}
	resolve := func(ref string) (int64, error) {
		typ, key, err := ontology.SplitRef(ref)
		if err != nil {
			return 0, err
		}
		if id := ids[typ+"/"+key]; id > 0 {
			return id, nil
		}
		var id int64
		err = tx.QueryRowContext(ctx, `SELECT id FROM onto_objects WHERE type=$1 AND key=$2`, typ, key).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, fmt.Errorf("%w: a link names %s, which does not exist", ontology.ErrInvalid, ref)
		}
		ids[typ+"/"+key] = id
		return id, err
	}
	for _, l := range b.Links {
		from, err := resolve(l.From)
		if err != nil {
			return res, err
		}
		to, err := resolve(l.To)
		if err != nil {
			return res, err
		}
		if from == to {
			return res, fmt.Errorf("%w: %s links to itself", ontology.ErrInvalid, l.From)
		}
		var created bool
		if err := tx.QueryRowContext(ctx, `INSERT INTO onto_links(type, from_id, to_id, source, confidence, certified_by, certified_at)
VALUES ($1,$2,$3,$4,$5,$6::text, CASE WHEN $6::text <> '' THEN now() END)
ON CONFLICT (type, from_id, to_id) DO UPDATE SET last_seen=now(),
	certified_by=CASE WHEN EXCLUDED.certified_by <> '' THEN EXCLUDED.certified_by ELSE onto_links.certified_by END,
	certified_at=COALESCE(EXCLUDED.certified_at, onto_links.certified_at)
RETURNING (xmax = 0)`, l.Type, from, to, b.Source, b.Confidence, by).Scan(&created); err != nil {
			return res, err
		}
		if created {
			res.Links++
		}
	}
	return res, nil
}

func orEmpty(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

func ontoEvent(ctx context.Context, tx *sql.Tx, objectID int64, action, actor string, detail map[string]any) error {
	raw, _ := json.Marshal(detail)
	_, err := tx.ExecContext(ctx, `INSERT INTO onto_events(object_id, action, actor, detail) VALUES ($1,$2,$3,$4)`, objectID, action, actor, string(raw))
	return err
}

// Certify records that a person stands behind an object and the links that start at
// it, or takes that back.
func (s *OntologyStore) Certify(ctx context.Context, id int64, certified bool, actor string) error {
	if actor == "" {
		return errors.New("a certification needs a person")
	}
	by, action := "", "certification_withdrawn"
	if certified {
		by, action = actor, "certified"
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r, err := tx.ExecContext(ctx, `UPDATE onto_objects SET certified_by=$2::text, certified_at=CASE WHEN $2::text <> '' THEN now() END WHERE id=$1`, id, by)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrOntologyNotFound
	}
	if _, err := tx.ExecContext(ctx, `UPDATE onto_links SET certified_by=$2::text, certified_at=CASE WHEN $2::text <> '' THEN now() END WHERE from_id=$1`, id, by); err != nil {
		return err
	}
	if err := ontoEvent(ctx, tx, id, action, actor, nil); err != nil {
		return err
	}
	return tx.Commit()
}

// Delete removes an object and its links. Its history stays.
func (s *OntologyStore) Delete(ctx context.Context, id int64, actor string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var typ, key, name string
	err = tx.QueryRowContext(ctx, `DELETE FROM onto_objects WHERE id=$1 RETURNING type, key, name`, id).Scan(&typ, &key, &name)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrOntologyNotFound
	}
	if err != nil {
		return err
	}
	if err := ontoEvent(ctx, tx, id, "deleted", actor, map[string]any{"type": typ, "key": key, "name": name}); err != nil {
		return err
	}
	return tx.Commit()
}

// OntoEvent is one entry of an object's history.
type OntoEvent struct {
	ID        int64           `json:"id"`
	Action    string          `json:"action"`
	Actor     string          `json:"actor"`
	Detail    json.RawMessage `json:"detail"`
	CreatedAt time.Time       `json:"created_at"`
}

// Events returns the newest history entries of an object.
func (s *OntologyStore) Events(ctx context.Context, objectID int64, limit int) ([]OntoEvent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, action, actor, detail, created_at FROM onto_events WHERE object_id=$1 ORDER BY id DESC LIMIT $2`, objectID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OntoEvent{}
	for rows.Next() {
		var e OntoEvent
		if err := rows.Scan(&e.ID, &e.Action, &e.Actor, &e.Detail, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// OntoProposal is a change an agent asks for.
type OntoProposal struct {
	ID         int64           `json:"id"`
	Content    ontology.Bundle `json:"content"`
	Reason     string          `json:"reason"`
	ProposedBy string          `json:"proposed_by"`
	Status     string          `json:"status"`
	DecidedBy  string          `json:"decided_by,omitempty"`
	CreatedAt  time.Time       `json:"created_at"`
}

// Propose stores a change for a person to decide. It never touches the ontology.
func (s *OntologyStore) Propose(ctx context.Context, b ontology.Bundle, reason, agent string) (int64, error) {
	if reason = strings.TrimSpace(reason); reason == "" || len(reason) > maxProposalReason {
		return 0, fmt.Errorf("%w: a proposal needs a reason of at most %d characters", ontology.ErrInvalid, maxProposalReason)
	}
	if len(b.Objects)+len(b.Links) == 0 || len(b.Objects)+len(b.Links) > 100 {
		return 0, fmt.Errorf("%w: a proposal holds 1 to 100 objects and links", ontology.ErrInvalid)
	}
	b.Source = "agent: " + agent
	if err := b.Validate(); err != nil {
		return 0, err
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return 0, err
	}
	var id int64
	err = s.db.QueryRowContext(ctx, `INSERT INTO onto_proposals(content, reason, proposed_by)
SELECT $1::jsonb, $2, $3 WHERE (SELECT count(*) FROM onto_proposals WHERE status='pending') < $4 RETURNING id`, string(raw), reason, agent, maxPendingProposals).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("%w: %d proposals already wait for a person", ontology.ErrInvalid, maxPendingProposals)
	}
	return id, err
}

// Proposals returns the proposals with a status, newest first.
func (s *OntologyStore) Proposals(ctx context.Context, status string, limit int) ([]OntoProposal, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, content, reason, proposed_by, status, decided_by, created_at FROM onto_proposals WHERE status=$1 ORDER BY id DESC LIMIT $2`, status, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []OntoProposal{}
	for rows.Next() {
		var p OntoProposal
		var raw []byte
		if err := rows.Scan(&p.ID, &raw, &p.Reason, &p.ProposedBy, &p.Status, &p.DecidedBy, &p.CreatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &p.Content); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// DecideProposal accepts or rejects a proposal. An accepted one becomes part of the
// ontology, certified by the person who accepted it.
func (s *OntologyStore) DecideProposal(ctx context.Context, id int64, accept bool, actor string) error {
	if actor == "" {
		return errors.New("a decision needs a person")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw []byte
	var status string
	err = tx.QueryRowContext(ctx, `SELECT content, status FROM onto_proposals WHERE id=$1 FOR UPDATE`, id).Scan(&raw, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrOntologyNotFound
	}
	if err != nil {
		return err
	}
	if status != "pending" {
		return ErrProposalDecided
	}
	status = "rejected"
	if accept {
		status = "accepted"
		var b ontology.Bundle
		if err := json.Unmarshal(raw, &b); err != nil {
			return err
		}
		if err := b.Validate(); err != nil {
			return err
		}
		if _, err := applyBundle(ctx, tx, b, actor, true); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE onto_proposals SET status=$2, decided_by=$3, decided_at=now() WHERE id=$1`, id, status, actor); err != nil {
		return err
	}
	return tx.Commit()
}

// AssetConnector reads the asset inventory ARTEX already keeps.
type AssetConnector struct{ db *DB }

// AssetConnector returns the connector over the assets table.
func (d *DB) AssetConnector() AssetConnector { return AssetConnector{d} }

// Name implements ontology.Connector.
func (AssetConnector) Name() string { return "artex assets" }

// Fetch implements ontology.Connector. Hosts become assets. Their exposure is left
// open: the inventory does not know from where a host can be reached, and a guess
// would silently move every score.
func (c AssetConnector) Fetch(ctx context.Context) (ontology.Bundle, error) {
	b := ontology.Bundle{Source: c.Name(), Confidence: 0.6}
	rows, err := c.db.QueryContext(ctx, `SELECT DISTINCT ON (host) host, type, COALESCE(page_title,'') FROM (
	SELECT lower(COALESCE(NULLIF(domain,''), ip)) AS host, type, page_title, last_seen FROM assets WHERE type IN ('ip','subdomain','service')
) a WHERE host <> '' ORDER BY host, (page_title IS NULL), last_seen DESC LIMIT $1`, ontology.MaxBundleObjects)
	if err != nil {
		return b, err
	}
	defer rows.Close()
	for rows.Next() {
		var host, typ, title string
		if err := rows.Scan(&host, &typ, &title); err != nil {
			return b, err
		}
		attrs := map[string]any{"inventory_type": typ}
		if title != "" {
			attrs["page_title"] = title[:min(len(title), 200)]
		}
		o := ontology.Object{Type: ontology.Asset, Key: host, Name: host, Attrs: attrs}
		if ontology.ValidateObject(&o) == nil { // an odd host name must not stop the rest
			b.Objects = append(b.Objects, o)
		}
	}
	return b, rows.Err()
}

// MirrorRun is one stored prediction of the mirror.
type MirrorRun struct {
	ID         int64           `json:"id"`
	Paths      json.RawMessage `json:"paths"`
	Bait       json.RawMessage `json:"bait"`
	Review     json.RawMessage `json:"review"`
	Reviewer   string          `json:"reviewer"`
	Tokens     int64           `json:"tokens"`
	CreatedBy  string          `json:"created_by"`
	CreatedAt  time.Time       `json:"created_at"`
	ReviewedAt *time.Time      `json:"reviewed_at"`
}

// AddMirrorRun stores the computed paths and where to put bait.
func (s *OntologyStore) AddMirrorRun(ctx context.Context, paths, bait any, by string) (int64, error) {
	p, err := json.Marshal(paths)
	if err != nil {
		return 0, err
	}
	b, err := json.Marshal(bait)
	if err != nil {
		return 0, err
	}
	var id int64
	err = s.db.QueryRowContext(ctx, `INSERT INTO mirror_runs(paths, bait, created_by) VALUES ($1,$2,$3) RETURNING id`, string(p), string(b), by).Scan(&id)
	return id, err
}

// SetMirrorReview stores an agent's review of a run.
func (s *OntologyStore) SetMirrorReview(ctx context.Context, id int64, review any, reviewer string, tokens int64) error {
	raw, err := json.Marshal(review)
	if err != nil {
		return err
	}
	r, err := s.db.ExecContext(ctx, `UPDATE mirror_runs SET review=$2, reviewer=$3, tokens=tokens+$4, reviewed_at=now() WHERE id=$1`, id, string(raw), reviewer, tokens)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return ErrOntologyNotFound
	}
	return nil
}

// MirrorRun returns one run, the newest when id is 0, or nil when there is none.
func (s *OntologyStore) MirrorRun(ctx context.Context, id int64) (*MirrorRun, error) {
	var r MirrorRun
	var review []byte
	err := s.db.QueryRowContext(ctx, `SELECT id, paths, bait, review, reviewer, tokens, created_by, created_at, reviewed_at FROM mirror_runs
WHERE $1::bigint = 0 OR id = $1 ORDER BY id DESC LIMIT 1`, id).Scan(&r.ID, &r.Paths, &r.Bait, &review, &r.Reviewer, &r.Tokens, &r.CreatedBy, &r.CreatedAt, &r.ReviewedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	r.Review = review
	return &r, err
}
