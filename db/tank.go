package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/Autumn-27/artex/fishtank"
)

// tankRetention is how long catches are kept. They hold what visitors did.
const tankRetention = "90 days"

// TankState is the last sign of life of a tank.
type TankState struct {
	Mode       string    `json:"mode"`
	Decoys     int       `json:"decoys"`
	ReportedAt time.Time `json:"reported_at"`
}

// TankCatch is a stored catch with the themes of the tank that made it.
type TankCatch struct {
	fishtank.Catch
	PlanThemes []fishtank.Theme `json:"-"`
}

// SaveTankReport stores a report. A catch that is reported again replaces its
// earlier state, never a newer one.
func (d *DB) SaveTankReport(ctx context.Context, r fishtank.Report) error {
	themes, err := json.Marshal(r.Themes)
	if err != nil {
		return err
	}
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO tank_state(mode, decoys) VALUES ($1,$2)
ON CONFLICT (only_row) DO UPDATE SET mode=EXCLUDED.mode, decoys=EXCLUDED.decoys, reported_at=now()`, string(r.Mode), r.Decoys); err != nil {
		return err
	}
	for _, c := range r.Catches {
		raw, err := json.Marshal(c)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO tank_catches(id, content, themes, last_seen) VALUES ($1,$2,$3,$4)
ON CONFLICT (id) DO UPDATE SET content=EXCLUDED.content, themes=EXCLUDED.themes, last_seen=EXCLUDED.last_seen, received_at=now()
WHERE tank_catches.last_seen <= EXCLUDED.last_seen`, c.ID, string(raw), string(themes), c.LastSeen); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM tank_catches WHERE last_seen < now() - $1::interval`, tankRetention); err != nil {
		return err
	}
	return tx.Commit()
}

// TankCatches returns the newest catches.
func (d *DB) TankCatches(ctx context.Context, limit int) ([]TankCatch, error) {
	rows, err := d.QueryContext(ctx, `SELECT content, themes FROM tank_catches ORDER BY last_seen DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TankCatch{}
	for rows.Next() {
		var raw, themes []byte
		var c TankCatch
		if err := rows.Scan(&raw, &themes); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal(raw, &c.Catch), json.Unmarshal(themes, &c.PlanThemes)); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// TankState returns the last report of a tank, or nil when none ever came.
func (d *DB) TankState(ctx context.Context) (*TankState, error) {
	var s TankState
	err := d.QueryRowContext(ctx, `SELECT mode, decoys, reported_at FROM tank_state`).Scan(&s.Mode, &s.Decoys, &s.ReportedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &s, err
}

// HomeChange is one line of what changed lately.
type HomeChange struct {
	Action string    `json:"action"`
	Actor  string    `json:"actor"`
	Source string    `json:"source"`
	Name   string    `json:"name"`
	Count  int       `json:"count"`
	At     time.Time `json:"at"`
}

// RecentChanges folds the ontology history: an import of a hundred objects is one
// line.
func (s *OntologyStore) RecentChanges(ctx context.Context, limit int) ([]HomeChange, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT e.action, e.actor, COALESCE(e.detail->>'source',''), COALESCE(min(o.name), min(e.detail->>'name'), ''), count(*), max(e.created_at)
FROM onto_events e LEFT JOIN onto_objects o ON o.id = e.object_id
GROUP BY e.action, e.actor, COALESCE(e.detail->>'source',''), date_trunc('minute', e.created_at)
ORDER BY max(e.id) DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HomeChange{}
	for rows.Next() {
		var c HomeChange
		if err := rows.Scan(&c.Action, &c.Actor, &c.Source, &c.Name, &c.Count, &c.At); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// HomeCost is what the models used and what people decided over the last days.
type HomeCost struct {
	Days      int   `json:"days"`
	Tokens    int64 `json:"tokens"`
	Decisions int   `json:"decisions"`
}

// CostOfDecisions counts tokens and human decisions of the last days.
func (s *OntologyStore) CostOfDecisions(ctx context.Context, days int) (HomeCost, error) {
	c := HomeCost{Days: days}
	err := s.db.QueryRowContext(ctx, `SELECT
	(SELECT COALESCE(sum(input_tokens + output_tokens),0) FROM llm_usage WHERE ts > now() - make_interval(days => $1)),
	(SELECT count(*) FROM intercept_pending WHERE decided_by = 'human' AND decided_at > now() - make_interval(days => $1))
	+ (SELECT count(*) FROM onto_proposals WHERE status <> 'pending' AND decided_at > now() - make_interval(days => $1))
	+ (SELECT count(*) FROM onto_events WHERE action = 'certified' AND created_at > now() - make_interval(days => $1))`, days).Scan(&c.Tokens, &c.Decisions)
	return c, err
}
