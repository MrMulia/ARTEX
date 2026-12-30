-- Defensive ontology: what exists, what it holds, who reaches it, what protects it.
-- Both tables carry lineage (source, confidence, last_seen) and certification.
-- Types are checked in Go (package ontology), which owns the vocabulary.
CREATE TABLE IF NOT EXISTS onto_objects (
    id           BIGSERIAL PRIMARY KEY,
    type         TEXT NOT NULL,
    key          TEXT NOT NULL,
    name         TEXT NOT NULL,
    attrs        JSONB NOT NULL DEFAULT '{}',
    source       TEXT NOT NULL,
    confidence   REAL NOT NULL DEFAULT 0.8 CHECK (confidence > 0 AND confidence <= 1),
    certified_by TEXT NOT NULL DEFAULT '',
    certified_at TIMESTAMPTZ,
    last_seen    TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (type, key)
);

CREATE TABLE IF NOT EXISTS onto_links (
    id           BIGSERIAL PRIMARY KEY,
    type         TEXT NOT NULL,
    from_id      BIGINT NOT NULL REFERENCES onto_objects(id) ON DELETE CASCADE,
    to_id        BIGINT NOT NULL REFERENCES onto_objects(id) ON DELETE CASCADE,
    source       TEXT NOT NULL,
    confidence   REAL NOT NULL DEFAULT 0.8 CHECK (confidence > 0 AND confidence <= 1),
    certified_by TEXT NOT NULL DEFAULT '',
    certified_at TIMESTAMPTZ,
    last_seen    TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (type, from_id, to_id)
);
CREATE INDEX IF NOT EXISTS idx_onto_links_from ON onto_links(from_id);
CREATE INDEX IF NOT EXISTS idx_onto_links_to   ON onto_links(to_id);

-- What an agent wants to add or change. Nothing here is part of the ontology until
-- a person accepts it.
CREATE TABLE IF NOT EXISTS onto_proposals (
    id          BIGSERIAL PRIMARY KEY,
    content     JSONB NOT NULL,
    reason      TEXT NOT NULL,
    proposed_by TEXT NOT NULL,
    status      TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'accepted', 'rejected')),
    decided_by  TEXT NOT NULL DEFAULT '',
    decided_at  TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_onto_proposals_open ON onto_proposals(created_at DESC) WHERE status = 'pending';

-- Append-only history. No foreign key: the history of an object outlives it.
CREATE TABLE IF NOT EXISTS onto_events (
    id         BIGSERIAL PRIMARY KEY,
    object_id  BIGINT,
    action     TEXT NOT NULL,
    actor      TEXT NOT NULL,
    detail     JSONB NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_onto_events_object ON onto_events(object_id, id DESC);

-- One run of the mirror: the paths computed from the graph and, when an agent
-- looked at them, its review.
CREATE TABLE IF NOT EXISTS mirror_runs (
    id          BIGSERIAL PRIMARY KEY,
    paths       JSONB NOT NULL,
    bait        JSONB NOT NULL DEFAULT '[]',
    review      JSONB,
    reviewer    TEXT NOT NULL DEFAULT '',
    tokens      BIGINT NOT NULL DEFAULT 0,
    created_by  TEXT NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    reviewed_at TIMESTAMPTZ
);
