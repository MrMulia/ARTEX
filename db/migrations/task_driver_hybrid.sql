-- Hybrid driver modes split planner and workers: "hybrid" keeps the inner LLM
-- planner and lets an outside agent claim worker lanes; "hybrid_planner" waits
-- for an outside planner while inner LLM workers execute intents.
-- 0050_task_driver.sql is already applied and immutable, so this file replaces
-- the CHECK rather than editing that migration.
ALTER TABLE tasks DROP CONSTRAINT IF EXISTS tasks_driver_valid;
ALTER TABLE tasks
    ADD CONSTRAINT tasks_driver_valid CHECK (driver IN ('llm', 'external', 'hybrid', 'hybrid_planner'));
