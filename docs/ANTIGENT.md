# Antigent

Antigent turns ARTEX to the defensive side. It knows what matters in an environment
(ontology), works out how an attack would go on that model (mirror), and keeps an
attacker who takes the bait busy (fish tank).

## Live targets are off

Only sealed tasks can be created: `task_mode` `mirror` or `defense`. A sealed task has
no egress, no scope, no Turbo, no MCP servers, and only the tools listed in
`guard/seal.go`. No approval opens it. `ARTEX_ALLOW_LIVE_TARGETS=1` brings the
assessment modes back, for work you are authorized to do. Tasks that already existed
keep their mode.

## Ontology

Import JSON or CSV under **Critical assets → Add data**.

- Objects: columns `type,key,name` and one column per attribute.
- Links: columns `type,from,to`, the ends written as `Type/key`.

Attributes the score and the mirror read:

| Type | Attribute | Values |
| --- | --- | --- |
| Asset | `exposure` | `internet`, `partner`, `vpn`, `internal`, `isolated` |
| BusinessService | `tier` | 1 (most needed) to 4 |
| DataClass | `sensitivity` | 0 to 5 |
| Identity | `kind` | `human`, `vendor`, `service` |
| Weakness | `grants` | a capability such as `execute_command`, `know_credential`, `read_file` |
| Weakness | `exploited`, `public_exploit` | yes or no |
| Control | `mitigates`, `strength` | step kinds of the mirror; 0 to 1 |

`ontology/demo/hospital.json` is a complete example. Agents can only propose; a person
accepts on **Home**. An attribute that looks like a password or key is refused.

## Mirror

Paths are computed without a model. **Ask a model to review** sends one request for the
best five paths, without tools, with the names of machines, accounts and data stores
replaced. Names of weaknesses, controls, services and kinds of data are sent.

Agents that read `mirror_paths` or `onto_query`, over MCP or in a task, see real names.
Use a self-hosted model when those must not leave.

## Fish tank

```bash
go build ./cmd/artex-tank
export ARTEX_TANK_SECRET=<what openssl rand -hex 32 printed>   # same value for the panel
./artex-tank --upstream http://127.0.0.1:3000 --plan tank-plan.json --panel http://127.0.0.1:8787
```

It starts in monitor mode, which changes no response. Read the catches for a while before
`--mode enforce`. Behind a reverse proxy add `--trust-forwarded`, and make sure the tank
cannot be reached around that proxy.

Limits to know:

- Only a touched decoy or a planted login catches a session. Decoys the application
  serves itself are dropped at the start; restart the tank after adding such a page.
- A browser is followed by its cookie. A tool without cookies is followed by its address
  together with its headers, so an integration that shares both with an attacker is
  diverted too. List your own machines and testers in `--allow`.
- A person who opens `/.env` out of curiosity is caught like anyone else.
- It sees web requests only. It complements patching and a WAF and replaces neither.
- Token figures are estimates. The tests drive a script and upstream's anti-tarpit
  detector; a real language-model agent has not been measured.
