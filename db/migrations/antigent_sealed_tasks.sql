-- Sealed task modes (mirror, defense) never reach a real target, so no approval
-- of theirs may be accepted automatically. The rule sits in the database because
-- several code paths write tasks.turbo.
--
-- An old database may still carry the CHECK of 0030, which knows two modes only.
ALTER TABLE tasks DROP CONSTRAINT IF EXISTS tasks_task_mode_valid;
ALTER TABLE tasks DROP CONSTRAINT IF EXISTS tasks_sealed_no_turbo;
ALTER TABLE tasks
    ADD CONSTRAINT tasks_sealed_no_turbo CHECK (NOT (turbo AND task_mode IN ('mirror', 'defense')));
