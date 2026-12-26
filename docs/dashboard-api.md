# Dashboard API contract

This describes the unversioned Core routes on dev. The route table in web/server.go, the middleware in web/access.go and the event writer in web/panel.go define behavior. Treat unknown fields as optional additions.

## Connection and errors

The default base is http://127.0.0.1:8080. Send X-Api-Key on every request, including thumbnails and the WebSocket handshake. HTTP Basic with username nexus and the key as password also works. A supplied Origin must match the request host including port with HTTP or HTTPS. For a browser Dashboard use a same-origin authenticated backend proxy that adds the key and forwards upgrades. Keep credentials out of browser bundles, logs and URLs. All authorized clients have full control.

Use JSON bodies unless marked multipart or query. IDs are integer numbers, flags are booleans, timestamps are RFC 3339 strings unless specified. Normalize null collections to empty arrays. Some lists contain partial records with zero values. Check HTTP status before decoding. Success defaults to 200. A 204 has no body. Errors can be plain text or JSON. Render as text. Never retry mutations automatically.

| HTTP | Client behavior |
|---|---|
| 400 / 405 | Correct the input or method. Oversized uploads can return 400. |
| 401 / 403 | Check credentials, origin or the printer safety lock. |
| 409 | Reload job and printer state before a new decision. |
| 500 / 503 | Show unavailable or degraded state. Recheck reads with backoff. |

## Read model

All paths in the tables below start at the server root. Use GET for these reads.

| Path | Response |
|---|---|
| /api/health | version, timestamp, uptime string, status healthy, database connected, counts printers, offline, printing, pending, uncertain. A 503 returns degraded and unavailable without counts. |
| /api/queue | Object with jobs and more. Up to 50 rows, uncertain first. No cursor. |
| /api/jobs | Pending Job array in creation order. |
| /api/jobs/list | Active Job array including reserved, assigned, uploading, starting, uncertain and printing. |
| /api/jobs/completed | Up to 50 completed Jobs ordered by creation time descending. |
| /api/jobs/events?job_id=1 | Up to 100 newest events first. Each has job_id, printer_id, status, at. |
| /api/jobs/recovery | Up to 100 Jobs by descending ID. Includes STARTING, UNCERTAIN, pre-start FAILED and PRINTING with fresh idle evidence. |
| /api/automation | Object with enabled. |
| /api/commands/{id} | Command result with command_id, printer_id, action and state. |
| /api/clusters | Array of id, name, target_model, is_enabled and printers. Each printer includes id, cluster_id, name, ip_address, status, printer_type, supported actions and optional serial. |
| /api/setup/unassigned | Array of model strings without matching clusters. |
| /api/stats | Counts pending_jobs, active_jobs, total_clusters, total_printers, active_printers. |
| /api/analytics | total_prints, unknown_outcomes, total_print_time_hours, success_rate, avg_print_time_minutes and optional printer_wear array. |
| /api/history?limit=50 | Newest outcomes first, default 50. Rows include id, job_id, filename, printer_id, printer_name, printer_model, cluster_id, cluster_name, filament_type, filament_used_m, estimated_time_s, actual_time_s, status, started_at, completed_at and optional failure_reason. |
| /api/printers/wear | Array of printer_id, printer_name, total_print_time_s, total_prints, successful_prints, failed_prints, success_rate, avg_print_time_s and wear_score. Lower wear wins. |
| /api/spools | Array of id, material, color, color_hex, total_weight_g, remaining_weight_g, assigned_printer_id and optional printer_name. |
| /uploads/thumbnails/{filename} | Binary image. Use the returned thumbnail URL. |

A Job includes id, filename, filament_type, printer_model, estimated_time_s, filament_weight_g, thumbnail_url, status, target_cluster_id, target_printer_id and created_at. started_at and completed_at are optional. A zero target means unassigned. Use the compact queue fields directly for the main view.

```json
{"jobs":[{"id":42,"filename":"job-123-part.gcode","model":"M","printer":"","status":"PENDING","manual_only":false,"blocked":false,"review_reason":"Verified metadata"}],"more":false}
```

## Mutations

Use POST. Query arguments appear in the path. An empty body suffices for query-only actions. Success means {"success":true} unless noted.

| Path | Body and result |
|---|---|
| /api/automation | enabled boolean. Returns enabled. |
| /api/printers/ready | printer_id, bed_clear=true and optional external_spool=true. 204. Only after physically clearing the bed. The one-use clearance expires in 15 minutes and is lost on restart or non-idle observation. |
| /api/jobs/assign | job_id, cluster_id, printer_id, optional use_ams and ams_mapping integer array. Bambu requires a sliced single-plate 3MF and explicit use_ams. Set false for an external spool or true with one occupied slot (0–15). Returns 202 {"accepted":true}. |
| /api/jobs/resolve | job_id and confirmed_not_printing=true. 204 records FAILED for a pre-start job or UNKNOWN for a previously started job. Verify no active or queued copy on the device. A started job requires fresh IDLE evidence and cannot be requeued. |
| /api/jobs/requeue | Same confirmation fields. Only pre-start FAILED with a present, nonempty regular file. Returns job_id, status PENDING and manual_only=true. |
| /api/clusters/create | name and target_model strings. |
| /api/clusters/delete?id=1 | Delete the selected cluster. |
| /api/clusters/toggle?id=1&enabled=true | Set scheduling and polling eligibility. |
| /api/printers/add | cluster_id, name, ip_address, printer_type (MOONRAKER or BAMBULAB). For MOONRAKER, supply a LAN host or bracketed IPv6 address with optional port. Invalid addresses return 400. Hostnames undergo a private or loopback address check on connection. Provider fields are serial, access_code, username, password, access_token and extra string. |
| /api/bambu/bind | cluster_id, name, serial, model, ip_address and access_code. Returns success and message. LAN registration only. |
| /api/printers/control?id=1&action=pause | Returns 202 with command_id, printer_id, action and state=accepted. Both providers accept pause, resume, stop. Moonraker adds estop. Bambu adds g28 (also home), light_on and light_off. Unsupported actions return 422, missing printers 404 and conflicts 409. |
| /api/spools | material, color, color_hex, total_weight_g and assigned_printer_id. |

### Uploads

POST multipart/form-data with field file. The 100 MiB request cap includes multipart overhead. Use .g, .gcode or sliced .3mf including .gcode.3mf.

| Path | Result |
|---|---|
| /api/setup/analyze-gcode | detected_model and filament_type. Does not enqueue. |
| /server/files/upload | result.action is upload. result.item.path holds the unique stored filename. |
| /api/files/local | 201 with done and files.local containing name, path, display, origin, type, size, date (Unix seconds), thumbnail, printTime and filament. |

Match the stored path against the pending list to obtain the job ID. Uploading does not itself confirm a print. Automatic scheduling may run before the next refresh.

## Live updates and recovery

Upgrade GET /ws. The server sends JSON text and pings every 30 seconds. Client application messages are ignored. No subscriptions or replay tokens are required. A slow subscriber can lose messages after 100 buffered packets. Refresh queue, clusters and recovery on connect, periodically and after reconnect. Do not infer completion from an absent job.

```json
{"event_type":"PRINTER_STATUS","payload":{"printer_id":1,"printer_name":"A","printer_type":"MOONRAKER","status":"PRINTING","filename":"job-123-part.gcode","progress":42,"time_left":90,"nozzle_temper":0,"bed_temper":60}}
```

Bambu may add ams_data. Status is provider telemetry and may differ from normalized database status. Zero readings may be unavailable. SYSTEM_LOG has a nullable payload and a log object with module, level, message and timestamp. Use logs for display only.

A normal path is PENDING → RESERVED → UPLOADING → STARTING → PRINTING → COMPLETED. Early matching telemetry can skip STARTING. Paused jobs remain PRINTING. CANCELLED, FAILED and UNKNOWN are terminal outcomes. UNKNOWN is an operator-resolved print with a missed terminal report. Its zero duration and usage values indicate missing measurements. A lost acknowledgement or two minutes in STARTING can produce UNCERTAIN. Reconcile against device and event history before offering resolve. Never automatically resubmit an ambiguous job.

## Review and command results

Queue rows include blocked and review_reason. manual_only identifies pending jobs
that cannot be selected automatically. Missing legacy review data and unknown
models require manual verification. Blocked jobs require investigation before
assignment. Device identities shared by multiple printer records prevent dispatch.

A command response acknowledges admission. Poll GET /api/commands/{id} or listen
for COMMAND_RESULT over the WebSocket. States include accepted, submitted,
rejected and unknown. Submitted means the transport accepted the command.
Confirm physical execution through telemetry. An unknown outcome requires
inspection before retrying. Bambu home requires fresh idle evidence and excludes
active jobs. Fresh telemetry is required again after the command.

## Contract verification

The [Dashboard contract workflow](../.github/workflows/dashboard-contract.yml)
tests [Dashboard v0.1.0](https://github.com/asfrm/nexus-hub-dashboard/releases/tag/v0.1.0)
on pushes and pull requests to main and dev. The workflow pins the full commit
SHA. Manual runs can supply another 40-character SHA to test a candidate.

Legacy 3MF jobs without plate and material review must be uploaded again.
The queue reports the reason and blocks assignment. Legacy G-code still
requires manual verification.
