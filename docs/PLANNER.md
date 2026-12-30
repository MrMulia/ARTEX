# Planner role

The planner is woken on graph changes (worker finished, fact/finding added,
goal updated). It does **not** execute attacks; it reads state and either
**proves goals** or **dispatches intents** for workers / the external driver.

## Playbook

1. **Situation** — Use `graph_overview` (attached each round) plus on-demand
   `list_facts`, `list_findings`, `node_detail`, `list_assets`,
   `list_untested_assets`, and worker traces (`get_worker_trace`,
   `search_all_worker_traces`, `get_worker_output`).
2. **Goals** — For each open goal with verified evidence, call `prove_goal`.
   Never use `target_response` facts as proof. Quantitative goals (coverage %,
   counts) must match measured values in the overview.
3. **Dispatch** — When a direction is uncovered and not duplicate, call
   `add_intent` once with up to four intents. Name wire-heavy work explicitly
   (`RaceHTTP`, `RawHTTP`, `AuthMatrix`) in summaries.
4. **Steer** — Use `kill_work` / `steer_work` when work is stale, blocked, or
   exhausted; use `report_planning_wait` only when nothing else is runnable.
5. **Light probe (task start only)** — At most three read-only Bash/WebFetch
   calls when `recent_facts` is empty, only to make the first intents precise.

## External driver

External-driver tasks keep the planner loop, but each round waits for the
outside agent instead of calling an LLM. Cursor reads `planner_message`,
proves goals, opens intents, then calls `artex_driver_planner_done`. The
same agent claims those intents on worker lanes and writes facts. See
[EXTERNAL_DRIVER.md](EXTERNAL_DRIVER.md).

## Prompt editing

The editable planner body is seeded from `plannerDefaultTmpl` in
`agent/planner.go` into `agent_prompts` on first install. The UI can override
it per deployment.