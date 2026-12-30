-- Who drives a task's planner/worker loop. "llm" (default) keeps the existing
-- model-backed engine. "external" starts the sandbox, graphs and tool surface
-- without requiring an LLM profile, so an outside agent can claim intents and
-- call the same guarded tools.
ALTER TABLE tasks
    ADD COLUMN IF NOT EXISTS driver TEXT NOT NULL DEFAULT 'llm';

DO $$
BEGIN
    ALTER TABLE tasks
        ADD CONSTRAINT tasks_driver_valid CHECK (driver IN ('llm', 'external'));
EXCEPTION
    WHEN duplicate_object THEN NULL;
END $$;
