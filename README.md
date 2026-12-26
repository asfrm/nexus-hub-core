# Nexus Hub Core

A 3D printer farm management system for Moonraker/Klipper and Bambu Lab printers in LAN mode. Core accepts slicer uploads, tracks jobs and coordinates printer assignments.

![Go Version](https://img.shields.io/badge/Go-1.26.2+-blue)
![License](https://img.shields.io/badge/License-MIT-green)
![Platform](https://img.shields.io/badge/Platform-Linux%2FWindows-lightgrey)

> AI Generated.

This build is for supervised testing. The integration suite uses a mock Moonraker server. Physical printers and Bambu LAN transfers still require validation.

## Compatible components

| Component | Pinned version | Use |
|---|---|---|
| [Bambu SDK](https://github.com/asfrm/bambusdk-go/releases/tag/v1.1.0) | v1.1.0 | LAN telemetry, file transfer and commands |
| [Moonraker SDK](https://github.com/asfrm/moonrakersdk-go/releases/tag/v0.1.0) | v0.1.0 | Parity tests alongside the native Core adapter |
| [Dashboard](https://github.com/asfrm/nexus-hub-dashboard/releases/tag/v0.1.0) | v0.1.0 | Operator UI and browser contract tests |

Standalone and Docker builds resolve the SDKs through Go modules. The
[component workspace](OPERATIONS.md#local-component-integration) is optional.

## 🚀 Quick Start

### Windows

Use Go 1.26.2 or newer. From the repository root on Windows run:

```powershell
go test ./...
go build -o nexus-hub.exe .
.\scripts\Start-Nexus.ps1
```

Core runs headless. The launcher prompts for a private API key when neither NEXUS_API_KEY nor NEXUS_API_KEY_FILE is set. Use a long random secret. The authenticated API defaults to http://127.0.0.1:8080/api/health.

### Linux

Set `NEXUS_API_KEY_FILE` to the absolute path of a private file containing your key before starting the server.

```bash
go test ./...
go build -o nexus-hub .
./nexus-hub
```

### Access

- **API base** — `http://127.0.0.1:8080/api`
- **WebSocket** — `ws://127.0.0.1:8080/ws`


Nexus Dashboard is an optional application maintained in the independent [nexus-hub-dashboard](https://github.com/asfrm/nexus-hub-dashboard) repository. Start it separately and open http://127.0.0.1:8088/ to sign in as **nexus** with the core API key. Core has no UI files or dashboard dependency.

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
├── printer/            # Unified printer providers (Bambu, Moonraker)
├── scheduler/          # Wear-balanced job scheduler
├── slicer/             # G-code parsing and slicer integration
├── parser/             # Metadata extraction and file analysis
├── web/                # REST API and WebSocket server
├── uploads/            # Storage for uploaded G-code and thumbnails
├── scripts/            # Launch, development and packaging scripts
└── README.md           # This file
```

---

## 🎯 Features

### Core Features

- Slicer uploads use unique storage names and retain parsed model and filament metadata.
- Manual and automatic scheduling share dispatch. Only confirmed telemetry marks a job printing.
- Automatic selection uses wear scores and requires one explicit bed clearance per start.
- SQLite stores history, wear and estimated consumption for unambiguous single-spool assignments.

### Bambu Lab Integration

Bambu integration uses FTP and MQTT. Choose an external spool explicitly or provide a single occupied AMS tray in the mapping array. Multiple materials remain blocked until complete mappings are supported.

### Moonraker/Klipper Integration

Core polls Moonraker for status and sends print files through its HTTP API.

## 📖 Usage Guide

### 1. Slicer Configuration

Choose the OctoPrint host type in your slicer. For a slicer on the same machine, use `http://127.0.0.1:8080` and supply the core API key. For remote use, follow the HTTPS guidance in [OPERATIONS.md](OPERATIONS.md).

### 2. Printer Setup

Printers are organized into **Clusters** based on their model type (e.g., "Bambu X1C", "Voron 2.4").

Use the API or separate dashboard to add printers to a compatible cluster. Protect the database and backups because they contain printer credentials.

### 3. Automated Scheduling

Confirm the printer is idle and the bed is clear before marking it ready. Each clearance permits one automatic start. Enable automation only while supervising the printers. If a start is uncertain, check the physical printer before resolving the job.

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

## 🏗️ Database Schema

SQLite stores clusters, printers, queued jobs, print history, spool inventory and printer statistics. See [database.go](db/database.go) for table definitions and [lifecycle.go](db/lifecycle.go) for job transitions.

## 📄 License

MIT License - See [LICENSE](LICENSE) for details.

## Engineering references

- [Dashboard API contract](docs/dashboard-api.md)
- [Architecture and security review](docs/architecture-review.md)
- [Coverage, benchmarks and printer simulation](docs/quality.md)
