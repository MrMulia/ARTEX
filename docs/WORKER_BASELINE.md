# Worker execution baseline

Sandbox workers (`artex-worker:local`) and the **external driver** share the
same execution stack: domain tools + `FinalizeExecutionTools` (wire tools,
confined file tools, Bash/WebFetch, skills/MCP augment).

## Recon binaries (PATH)

| Tool | Role |
| --- | --- |
| **nmap** | `artex-nmap` TCP **-sT** via task egress SOCKS; `-F`, `--top-ports`, `-p`, `--banner`; ingest with `ingest_scan_output` |
| **nuclei** | Template scans (`-duc`, baked templates under `/opt/nuclei-templates`) |
| **httpx** | Live probe / tech fingerprint |
| **katana** | Crawl (scoped) |
| **ffuf** | Fuzz (`/opt/wordlists`) |
| **dalfox** | XSS probing |
| **subfinder** | Passive subdomain enum (OSINT egress only) |
| **sqlmap** | `/opt/sqlmap` via `sqlmap` shim |
| **nc**, **curl**, **ssh** | Ad hoc checks through proxy |

Stock `/usr/bin/nmap` is not evidence — it has no route. Always use PATH
`nmap` (the shim).

## ARTEX-native tools

When traffic capture is enabled, workers also get **RawHTTP**, **RaceHTTP**, and
**AuthMatrix**, plus traffic_* review tools from augment. Use those instead of
parallel curl for races and framing bugs.

## External driver

`artex_Bash` / `artex_driver_call` run **inside** this image through the same
proxy and intercept rules. Do not scan from the MCP host.

Rebuild worker image after changing pins:

```bash
docker compose build artex-worker && docker compose up -d artex-runner
```