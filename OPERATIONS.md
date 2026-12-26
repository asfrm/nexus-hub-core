# Supervised development build

## Configuration

Run Start-Nexus.ps1 in PowerShell or launch the executable in a dedicated writable directory. Set exactly one of NEXUS_API_KEY or NEXUS_API_KEY_FILE. The latter points to a file containing a single secret. Use a random value of at least 16 characters, restrict file permissions and keep it outside version control. API and slicer requests use X-Api-Key. All authenticated users have full control.

Core defaults to 127.0.0.1:8080. The optional Nexus Dashboard is a separate download with its own repository. Start that executable separately, then visit http://127.0.0.1:8088/ and use nexus and the core key. The old /debug.html route has been removed from core. Closing the dashboard leaves scheduling and printing active.

Use -check to validate the key source and listen address without opening the database. Use -healthcheck to probe a running instance with the same configuration. GET /api/health returns HTTP 503 for database failures. Printer and queue counts are informational. A second instance cannot take the same listener or matching database lock. Leave the .instance companion file in place. The OS releases its lock on exit.

NEXUS_LISTEN overrides the address. Use a trusted HTTPS reverse proxy for remote use. The application serves plain HTTP and stores printer credentials in SQLite. Protect the directory, backups and logs with OS permissions. For Docker supply NEXUS_API_KEY at runtime, publish only on loopback and persist /app/data and /app/uploads. For systemd create a nexus user and group, give them write access to /opt/nexus-hub/data and /opt/nexus-hub/uploads, and configure /etc/nexus-hub.env with the key source. Both deployment templates use a data subdirectory. Verify any previous database location before switching.

## Upgrading and recovery

Stop core and confirm that no printer is active. Run these commands from the directory containing uploads. NEXUS_DB selects the database and defaults to hub.db. Use existing parent directories outside the application tree and new names for the snapshot and restore directories.

```powershell
.\nexus-hub.exe -snapshot ..\farm-backup
.\nexus-hub.exe -verify-snapshot ..\farm-backup
.\nexus-hub.exe -restore ..\farm-backup -into ..\farm-restored
```

The snapshot contains SQLite data, uploads and a SHA-256 manifest. Protect it like the printer credentials it contains. The manifest detects accidental changes. Restore only trusted snapshots. The API key and executables are separate. The older -backup command still copies just the database.

Restore verifies checksums, queued uploads and SQLite integrity before publishing a new directory. It clears printer readiness and disables automation. To use the restored data, copy the core executable and launcher there, check that NEXUS_DB points to the restored hub.db or unset it, then start core from that directory. Preserve the old directory including sidecar files. Reconcile active or unconfirmed jobs with each printer before enabling scheduling.

## Dispatch

Pollers must report idle within 15 seconds. Manual assignment requires matching cluster and printer IDs. Check the bed before submitting. An unknown or generic model requires manual verification. HTTP 202 acknowledges the reservation only. The queue stays at STARTING until matching file telemetry arrives. Completion requires an observed active job. Printers that rename files or finish between polls may require investigation.

Automatic mode defaults off and persists. Use the dashboard or POST /api/automation with {"enabled":true}. Confirm an empty bed using POST /api/printers/ready with {"printer_id":1,"bed_clear":true}. One clearance allows one automatic start within 15 minutes. A restart or non-idle report clears it. Verify the selected cluster, material and queued files first. The scheduler checks every ten seconds. Automatic jobs do not select an AMS tray. Multi-material jobs are blocked until complete tray mappings are available. Confirm external_spool=true on each Bambu automatic clearance. Consumption uses estimated grams and requires a single matching spool.

If an acknowledgement is lost, check the device queue and actual print. The application avoids automatic retries. Only after confirming no active or queued copy, POST /api/jobs/resolve with {"job_id":1,"confirmed_not_printing":true} to mark an UNCERTAIN or STARTING job failed. A PRINTING job with a missed completion can also be resolved after physical confirmation while fresh telemetry shows IDLE. It remains reserved until resolved as UNKNOWN and cannot be requeued. Unknown completions have no measured duration or spool debit. After two minutes without matching telemetry, STARTING becomes UNCERTAIN. A printer with no fresh status for 15 seconds is marked offline at the next poll and loses any clearance.

Use GET /api/jobs/recovery for up to 100 unconfirmed or failed starts and GET /api/jobs/events?job_id=1 for the latest 100 transitions, newest first. Existing jobs receive a baseline entry on upgrade. After checking the device, use POST /api/jobs/requeue with the same confirmation payload for a failed pre-start attempt. This reuses the saved file and requires manual assignment. Missing files require a new upload. A print that has actually started cannot be requeued this way.

The Bambu submission path expects a sliced 3MF and submits plate 1. Confirm the selected plate and tray assignments before use. Check the printer before restarting or resolving. A confirmed PRINTING job with missing terminal telemetry requires investigation.

## Verification

Run go test -count=1 ./... and go vet ./... with Go 1.26.2 or newer. The scheduler test uses loopback only. Before production use verify actual printer filenames, state transitions, emergency stop, network interruption, AMS routing and spool behavior on supervised equipment. The legacy debug/tester stress harness is separate from the automated suite.

## Windows installation

Extract the trusted Windows ZIP and run `.\Install.ps1` in PowerShell. The installer checks SHA-256 hashes for accidental corruption. It does not authenticate the publisher. Use `-Destination` to choose a dedicated private folder. The default launcher is `$env:LOCALAPPDATA\Nexus\Core\Run-Core.ps1`. Installation starts no services.

The installed launcher uses the state folder beside it for hub.db and uploads. Use absolute paths for environment overrides. Existing portable data is not imported. For migration, restore a verified snapshot into the new state directory before first launch. Stop core with printers idle and take a snapshot before upgrading. Binary rollback does not revert database changes.

Run the new package installer with the same destination to upgrade. Use `.\Install.ps1 -Rollback` with that destination to switch to the previous verified release. Start the launcher again after switching.

Build a package from a Git checkout with Go and PowerShell 7 on Windows x64 using `.\scripts\Package-Windows.ps1 -Destination ..\package`.

## Stopping during a print transfer

On interrupt or SIGTERM, manual and automatic dispatch stop accepting jobs. After HTTP shutdown, the dispatcher allows active submissions another ten seconds to finish. It then cancels outstanding network waits, records ambiguous transfers as UNCERTAIN unless matching telemetry has already advanced the job, and joins database-writing delivery workers before closing storage. Allow time for HTTP shutdown and final database writes in the service supervisor.

An SDK operation may continue on the device after local cancellation. Inspect the physical device and its queue before resolving a job. Do not retry on timeout. A forced process exit relies on startup recovery.

## Moonraker device addresses

Enter a hostname or IP address with an optional port, such as printer.local:7125, 192.168.1.40:7125 or [fd00::40]:7125. An omitted port uses HTTP port 80. Do not include a scheme, credentials, path or query. Each new connection checks the resolved address and accepts only private IPv4, IPv6 unique-local or loopback addresses. Existing public, link-local or proxy-only destinations will no longer connect. Check these settings before upgrading. Limit access to the printer network to trusted devices.

Core connects directly without an environment proxy and refuses redirects. The connection timeout is five seconds. Overall deadlines are five seconds for status and info, ten for file lists, thirty for commands and sixty for uploads. Response headers are limited to 64 KiB and decoded bodies to 1 MiB. A failed poll marks the printer offline and clears automatic readiness. Check the device before rearming. A failed upload acknowledgement remains ambiguous and must be reconciled before resubmission.

These HTTP settings apply to Moonraker. The Bambu SDK manages its own MQTT and file transfer connections.

## Review and device controls

Uploads record a review decision with the job. Inspect the queue's review reason
before manual assignment. Legacy jobs without verified metadata remain manual.
Check duplicate printer identities when dispatch is blocked. Automatic clearance
can include external_spool=true when the external material has been verified.

Printer controls return a command ID. Check its result through
GET /api/commands/{id} or the COMMAND_RESULT event. A submitted command still
requires device telemetry to confirm its effect. Investigate unknown outcomes
before sending another command. Bambu homing requires a fresh idle printer
without an active job.

## Local component integration

Standalone releases use the versions in `go.mod`. Run `GOWORK=off go test -race -tags sdkparity ./printer/moonraker` to check the pinned SDK against the native client.

The optional development workspace uses an ignored `go.work`. To reproduce it with the
matching companion checkouts under `components/`, run this once if the file
is missing.

```sh
go work init . ./components/bambusdk-go ./components/moonrakersdk-go ./components/nexus-hub-dashboard
go list -m -f '{{.Dir}}' github.com/asfrm/bambusdk-go
go test -race -tags sdkparity ./printer/moonraker
```

Verify the printed directory points to the updated local SDK. Core owns the
MQTT reconnect cycle and rechecks the same session and AMS tray before the
start command. With an older v1.0.5 dependency, Core blocks Bambu uploads
and homing. Other legacy control commands can return an unknown result even
when the SDK reported success. Check the device before retrying. The v1.1.0 pin provides session ownership and cancellable transfers.

Run Go checks from the repository root with the workspace enabled to exercise
these local versions together. Keep the native Moonraker transport and the
poller-owned Bambu session in the dispatch path. Mixing legacy SDK clients with
the current ownership and response handling can create competing connections
or lose upload outcome information. Verify started, queued and stored-only
uploads before changing transport integrations.

## Bambu device trust

For a verified LAN deployment set NEXUS_BAMBU_CA_FILE to a PEM bundle of trusted printer issuers and enroll the printer using an address covered by its certificate. Restart Core after rotating the bundle. If configured, a missing or invalid file, identity mismatch or legacy SDK without verification support prevents connection. Without the setting the SDK retains its legacy verification bypass. Both the pinned v1.1.0 SDK and the matching workspace support this setting.

The current adapter selects plate 1 and the SDK defaults to a textured bed. Verify the bed type before submission. A single physical tray index from 0 to 15 is accepted. Automatic clearance is single-use and for the external spool only. Normalize hostname aliases before enrollment. An omitted Moonraker HTTP port means 80. Use an explicit port for other listeners.
