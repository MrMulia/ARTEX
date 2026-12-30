# External driver trial

ARTEX keeps the sandbox, recording proxy, scope, approvals, graphs and
evidence. On a fully external task, an outside agent (for example Cursor) is
the planner, the worker, and the Sessions main-agent. ARTEX does **not** call
an LLM provider on those tasks. Hybrid modes split that work: `hybrid` keeps
the inner LLM planner and lets an outside agent claim worker lanes;
`hybrid_planner` waits for an outside planner while inner LLM workers execute.

## Create a task

In the UI, open **New task** and choose a **Driver**. The same
option is available over HTTP and MCP.

| `driver` | Planner | Workers |
| --- | --- | --- |
| `llm` (default) | inner LLM | inner LLM |
| `external` | outside agent | outside agent |
| `hybrid` | inner LLM | outside agent |
| `hybrid_planner` | outside agent | inner LLM |

The **LLM → External driver** tab lists those tasks. On the task **Sessions**
tab the header badge shows **(External)** for planner, main agent and worker.
Chat in **Main agent** posts to the outside driver; each tool call is its own
Sessions row (`tool_use` + `tool_result`).

```http
POST /api/tasks
{
  "description": "https://target.example",
  "goal": "Find and prove an auth bypass",
  "driver": "external"
}
```

`driver` defaults to `llm`. Fully external and `hybrid_planner` skip goal
decomposition and seed the raw task goal. `external` and `hybrid` issue one
seed intent so the outside agent can claim it immediately.

After that the planner loop still wakes on facts, finishes and
heartbeats. Outside-planner rounds wait for the outside driver instead of
calling an LLM. `planner_message` includes the inner planner prompt,
constraints, graph overview, and any pending dreamer or tournament proposals.

Approvals stay human-only in the ARTEX UI (or Turbo, if that task has Turbo on).
The driver API does not expose approval tools. Bash and WebFetch still run
through the task sandbox, intercept rules and target gate.

The external driver uses the same **`FinalizeExecutionTools`** path as inner
workers: planner/worker/main domain tools, **RawHTTP / RaceHTTP / AuthMatrix**
(when traffic capture is on), confined file tools, skills/MCP augment, and the
[worker recon baseline](WORKER_BASELINE.md). See [PLANNER.md](PLANNER.md).

## Drive the task

| Method | Path | Purpose |
| --- | --- | --- |
| `GET` | `/api/tasks/{id}/driver` | Status, open frontier, claimed lanes, pending events, planner wait |
| `GET` | `/api/driver/catalog` | Full planner/worker/main-agent tool catalog |
| `GET` | `/api/tasks/{id}/driver/tools` | Guarded tools for this task, with schemas |
| `POST` | `/api/tasks/{id}/driver/claim` | Claim one intent on a free lane (`intent_id`, `worker` optional). Returns `worker_prompt`, `intent_context`, `task_brief` and `constraints`. |
| `POST` | `/api/tasks/{id}/driver/proposals` | Accept or reject a pending dreamer/tournament proposal (`id`, `accept`) |
| `POST` | `/api/tasks/{id}/driver/call` | Call one tool (`tool`, `input`, optional `worker` / `intent_id`) |
| `POST` | `/api/tasks/{id}/driver/finish` | Settle a lane (`done`, `blocked`, `exhausted`, `stopped`, `open`) |
| `GET` | `/api/tasks/{id}/driver/chat` | Poll Sessions chat, planner wait, and driver work events |
| `POST` | `/api/tasks/{id}/driver/chat` | Post the main-agent reply (`message`) |
| `POST` | `/api/tasks/{id}/driver/planner` | Finish the waiting planning round (`reason`, `goals_met`) |
| `GET` | `/api/tasks/{id}/driver/events` | Drain pending driver events |

The driver may claim up to **Workers** lanes at once (`work#1` … `work#N`,
Settings default 3). Pass `worker` on call/finish when more than one lane is
held. Read-only graph tools and planner tools (`add_intent`, `prove_goal`,
`kill_work`, `steer_work`, …) can be called before a claim. Bash, WebFetch,
and fact/finding writes on a worker intent still require a claim. Claims
heartbeat while held and return to the frontier if the task is paused.

When `planner_pending` is true, read `planner_message`, inspect the graph,
dispatch or prove work, then `POST /driver/planner`. A planning round waits
up to 10 minutes for that reply.

After Bash, WebFetch or another execution tool, `driver/call` sets
`writeback_required` until `record_fact` or `report_finding` lands on that
intent. Finish without write-back still succeeds: ARTEX writes an automatic
checkpoint fact and emits a Sessions event. The planner is woken on finish.

## MCP

`artex-mcp-server` wraps the same HTTP API:

- `artex_create_task` accepts `driver`: `llm`, `external`, `hybrid`, or `hybrid_planner`
- `artex_driver_status`
- `artex_driver_tools`
- `artex_driver_claim`
- `artex_driver_call`
- `artex_driver_finish`
- `artex_driver_chat_poll` — also returns `planner_pending`, `planner_message`,
  `work_pending`, `writeback_required`, `frontier_ready`, `claimed_lanes` and
  drained `events`
- `artex_driver_chat_reply`
- `artex_driver_planner_done`
- `artex_driver_proposal` — accept or reject a pending dreamer/tournament lead
- one `artex_<tool>` MCP tool per inner capability (`artex_Bash`, `artex_add_intent`, `artex_recon_pipeline`, `artex_set_goals`, …). Each takes `task_id` plus that tool's arguments and executes through the external driver.

`recon_pipeline` runs httpx, katana and nuclei in the task sandbox and ingests the outputs.

Point the MCP server at the running ARTEX instance with `ARTEX_URL` and
`ARTEX_TOKEN`. Do not run scanners on the host to bypass the sandbox.

## Cursor `/loop` (recommended pattern)

While an external-driver task is **running** (not paused or terminal), a local
monitored shell loop can wake the agent on a fixed interval. Each tick should:

1. `artex_driver_chat_poll` — reply via `artex_driver_chat_reply` when pending.
   If `planner_pending`, act as the inner planner, then `artex_driver_planner_done`.
   If `writeback_required`, `record_fact` / `report_finding` before finish.
   If `frontier_ready` and a lane is free, claim.
2. `artex_driver_status` and `artex_get_task` — if not running, only poll; no claim/work.
3. If running: continue each **claimed** lane with read-only or non-destructive
   `artex_driver_call`; claim additional lanes up to `workers` when the frontier
   has more intents.

Example one-liner: `/loop 15s Poll artex_driver_chat_poll for task 4; if pending, reply; if planner_pending, plan then planner_done; if writeback_required, record_fact; then status/get_task; if running, continue claimed lanes and claim free lanes; no destructive actions.`

Use a **unique** loop sentinel per task (e.g. `AGENT_LOOP_TICK_artex-task4` vs `AGENT_LOOP_TICK_artex-task5`) so parallel external-driver loops do not cross-wake.
