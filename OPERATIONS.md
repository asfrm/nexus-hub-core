# Supervised development build

## Configuration

Run Start-Nexus.ps1 in PowerShell or set NEXUS_API_KEY before launching the binary in its own directory. The minimum key length is 16 characters. Use a random secret and keep it outside version control. The default listener is 127.0.0.1:8080. Open http://127.0.0.1:8080/debug.html and sign in as nexus with the key. API and slicer requests use the X-Api-Key header. All authenticated users have full control.

NEXUS_LISTEN overrides the address. Use a trusted HTTPS reverse proxy for remote use. The application serves plain HTTP and stores printer credentials in SQLite. Protect the directory, backups and logs with OS permissions. For Docker supply NEXUS_API_KEY at runtime, publish only on loopback and persist /app/data and /app/uploads. The systemd unit reads /etc/nexus-hub.env. Both deployment templates use a data subdirectory. Verify any previous database location before switching.

## Upgrading and recovery

1. Stop other instances and ensure no jobs are active. Never run two instances against one database.
2. NEXUS_DB defaults to hub.db. Before opening an existing database, run `./nexus-hub.exe -backup snapshot.db` in its directory. The destination must be new. Copy uploads separately while stopped. Startup normalizes missing queue metadata, creates operational tables and resets printer freshness. Existing in-flight submissions may require reconciliation.
3. For restore, stop the application and restore the snapshot as hub.db in a fresh directory with the matching uploads, executable and dashboard. Preserve the old directory including SQLite sidecar files.
4. Verify printer model, status, bed clearance and files before enabling scheduling.

## Dispatch

Pollers must report idle within 15 seconds. Manual assignment requires matching cluster and printer IDs. Check the bed before submitting. An unknown or generic model requires manual verification. HTTP 202 acknowledges the reservation only. The queue stays at STARTING until matching file telemetry arrives. Completion requires an observed active job. Printers that rename files or finish between polls may require investigation.

Automatic mode defaults off and persists. Use the dashboard or POST /api/automation with {"enabled":true}. Confirm an empty bed using POST /api/printers/ready with {"printer_id":1,"bed_clear":true}. One clearance allows one automatic start within 15 minutes. A restart or non-idle report clears it. Verify the selected cluster, material and queued files first. The scheduler checks every ten seconds. Automatic jobs do not select an AMS tray. Keep multi-material jobs manual. Consumption uses estimated grams and requires a single matching spool.

If an acknowledgement is lost, check the device queue and actual print. The application avoids automatic retries. Only after confirming no active or queued copy, POST /api/jobs/resolve with {"job_id":1,"confirmed_not_printing":true} to mark an UNCERTAIN or STARTING job failed. After two minutes without matching telemetry, STARTING becomes UNCERTAIN. A printer with no fresh status for 15 seconds is marked offline at the next poll and loses any clearance.

Use GET /api/jobs/recovery for up to 100 unconfirmed or failed starts and GET /api/jobs/events?job_id=1 for the latest 100 transitions, newest first. Existing jobs receive a baseline entry on upgrade. After checking the device, use POST /api/jobs/requeue with the same confirmation payload for a failed pre-start attempt. This reuses the saved file and requires manual assignment. Missing files require a new upload. A print that has actually started cannot be requeued this way.

The Bambu submission path expects a sliced 3MF and submits plate 1. Confirm the selected plate and tray assignments before use. Check the printer before restarting or resolving. A confirmed PRINTING job with missing terminal telemetry requires investigation.

## Verification

Run go test -count=1 ./... and go vet ./... with Go 1.26.2 or newer. The scheduler test uses loopback only. Before production use verify actual printer filenames, state transitions, emergency stop, network interruption, AMS routing and spool behavior on supervised equipment. The legacy debug/tester stress harness is separate from the automated suite.
