# Nexus Hub Core development branch

This build is for supervised testing. The integration suite uses a mock Moonraker server. Physical printers and Bambu LAN transfers still require validation.

## Run locally

Use Go 1.26.2 or newer. From the repository root on Windows run:

```powershell
go test ./...
go build -o nexus-hub.exe .
.\Start-Nexus.ps1
```

Core runs headless. The launcher prompts for a private API key when neither NEXUS_API_KEY nor NEXUS_API_KEY_FILE is set. Use a long random secret. The authenticated API defaults to http://127.0.0.1:8080/api/health. On Linux set one of the key sources before starting ./nexus-hub.

Nexus Dashboard is an optional application maintained in the independent nexus-hub-dashboard repository. Start it separately and open http://127.0.0.1:8088/ to sign in as **nexus** with the core API key. Core has no UI files or dashboard dependency.

Read [OPERATIONS.md](OPERATIONS.md) before connecting equipment or upgrading a database.

## 📐 System Architecture

Nexus Hub Core operates as a central event-driven hub, coordinating communication between diverse printer vendors and client interfaces.

- **Central Hub:** Pub-Sub engine for real-time event broadcasting.
- **Scheduler:** Automated job assignment with integrated wear-leveling logic.
- **Unified Provider API:** Common interface for Moonraker and Bambu Lab printers.
- **SQLite Storage:** Persistent storage for jobs, history, stats, and spool management.

---

## 🗂️ Project Structure

```
nexus-hub-core/
├── main.go             # Application entry point
├── api/                # Pub-Sub hub and packet definitions
├── db/                 # Database layer (SQLite)
├── dispatcher/         # Manual and auto job dispatching logic
├── moonraker/          # Moonraker-specific client implementation
├── printer/            # Unified printer providers (Bambu, Moonraker)
├── scheduler/          # Wear-balanced job scheduler
├── slicer/             # G-code parsing and slicer integration
├── parser/             # Metadata extraction and file analysis
├── web/                # REST API and WebSocket server
├── uploads/        # Storage for uploaded G-code and thumbnails
├── nexus-dev.sh        # Development automation script
└── README.md           # This file
```

---

## Operational scope

- Slicer uploads use unique storage names and retain parsed model and filament metadata.
- Manual and automatic scheduling share dispatch. Only confirmed telemetry marks a job printing.
- Automatic selection uses wear scores and requires one explicit bed clearance per start.
- SQLite stores history, wear and estimated consumption for unambiguous single-spool assignments.
- Bambu integration uses FTP and MQTT. The dashboard selects one tray, while the API accepts a mapping array.

## 🔌 API Reference (Partial)

| Endpoint | Method | Description |
|----------|--------|-------------|
| `/api/automation` | GET/POST | Inspect or change automatic scheduling |
| `/api/printers/ready` | POST | Confirm a clear bed for one automatic job |
| `/api/queue` | GET | Up to 50 jobs with uncertain starts first and manual-only flags |
| `/api/jobs/events?job_id=1` | GET | View recent transitions for a job |
| `/api/jobs/recovery` | GET | List unconfirmed and failed starts |
| `/api/jobs/requeue` | POST | Return a failed pre-start job for manual assignment |
| `/api/jobs/resolve` | POST | Resolve an uncertain or unconfirmed start |
| `/api/jobs` | GET | List pending jobs |
| `/api/jobs/list` | GET | List active/assigned jobs |
| `/api/jobs/assign` | POST | Manually assign a job |
| `/api/clusters` | GET | List all clusters and their printers |
| `/api/stats` | GET | Summary of system activity |
| `/api/analytics` | GET | Detailed performance metrics |
| `/api/spools` | GET/POST | Manage filament inventory |
| `/api/health` | GET | System health and version info |

---

See db/database.go and db/lifecycle.go for the current schema and transitions.

## 📄 License

MIT License - See LICENSE file for details.
