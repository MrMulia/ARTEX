-- What the fish tanks caught, as they reported it (package fishtank).
CREATE TABLE IF NOT EXISTS tank_catches (
    id          TEXT PRIMARY KEY,
    content     JSONB NOT NULL,
    themes      JSONB NOT NULL DEFAULT '[]',
    last_seen   TIMESTAMPTZ NOT NULL,
    received_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_tank_catches_seen ON tank_catches(last_seen DESC);

CREATE TABLE IF NOT EXISTS tank_state (
    only_row    BOOLEAN PRIMARY KEY DEFAULT true CHECK (only_row),
    mode        TEXT NOT NULL,
    decoys      INTEGER NOT NULL,
    reported_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
