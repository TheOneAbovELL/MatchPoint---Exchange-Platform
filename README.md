<div align="center">

# MatchPoint

**Deterministic C++20 Electronic Exchange & Order-Management Platform**

[![C++20](https://img.shields.io/badge/Engine-C%2B%2B20-00599C?style=flat-square&logo=cplusplus&logoColor=white)](docs/ENGINE_DESIGN.md)
[![Go](https://img.shields.io/badge/Gateway-Go_API-00ADD8?style=flat-square&logo=go&logoColor=white)](docs/API_REFERENCE.md)
[![React](https://img.shields.io/badge/Terminal-React_%2B_TypeScript-61DAFB?style=flat-square&logo=react&logoColor=black)](docs/DEMONSTRATION_GUIDE.md)
[![PostgreSQL](https://img.shields.io/badge/Read_Models-PostgreSQL-4169E1?style=flat-square&logo=postgresql&logoColor=white)](docs/DATABASE_SCHEMA.md)
[![gRPC](https://img.shields.io/badge/IPC-gRPC_%2B_Protobuf-244C5A?style=flat-square)](proto/)

A high-integrity simulated electronic exchange featuring a single-writer C++20 matching engine with write-ahead logging, a Go gRPC/REST/WebSocket gateway, event-sourced PostgreSQL read models, and a real-time React trading terminal.

[Architecture](#system-architecture) • [Quick Start](#quick-start-windows--wsl-2) • [Features](#core-capabilities) • [Testing & Benchmarks](#testing--benchmarks) • [Documentation](#technical-documentation)

</div>

> **Disclaimer:** Everything in MatchPoint is strictly simulated. There is no real money, live market connectivity, or financial advice, and the system makes no claims of regulatory compliance or institutional HFT latency guarantees.

<p align="center">
  <img src="docs/demonstrations/screenshots/dark-trade.png" alt="MatchPoint Trading Terminal" width="100%" />
</p>

---

## Core Capabilities

| Domain | Capabilities & Guarantees |
| :--- | :--- |
| **Matching Engine** | Price-time priority order book supporting `Limit` and `Market` orders; `GTC`, `IOC`, `FOK`, and `GTD` time-in-force policies; partial fills; order cancellation; self-trade prevention; and **5% price-band protection** on market orders. |
| **Double-Entry Accounting** | Strict balance reservations upon order entry, atomic settlement, average-cost P/L tracking, and continuous ledger reconciliation invariants. |
| **Durability & Recovery** | Append-only Write-Ahead Log (WAL) with CRC checksums, group commit batching, point-in-time binary snapshots, deterministic state replay, and durable request idempotency. |
| **Real-Time Market Data** | Live order book delta streaming over WebSockets with monotonic sequence numbers, client-side gap detection, and snapshot resynchronisation. |
| **Security & Auth** | Account registration, rotating session tokens, strict account isolation, Redis-backed IP/user rate limiting, shared-token gRPC authentication, and immutable audit logs. |
| **Terminal & Observability** | Multi-market trading UI (order entry, active orders, trade blotter, portfolio), administrator system-health console, Prometheus metrics, Grafana dashboards, and structured JSON logging. |

---

## System Architecture

MatchPoint separates **authoritative state mutation** from **read-model projection**. The C++20 engine acts as a single-writer state machine that exclusively owns order books, matching logic, and account balances, emitting an ordered event stream consumed downstream by the Go API and PostgreSQL.

```mermaid
flowchart LR
  Browser["React + TypeScript<br/>Trading Terminal"] -->|REST & WebSocket| API["Go API Gateway"]
  API -->|gRPC + Shared Token| Engine["C++20 Matching Engine<br/>(Single-Writer Core)"]
  Engine --> WAL[("Write-Ahead Log<br/>+ Binary Snapshots")]
  Engine -. Ordered Event Stream .-> API
  API --> PG[("PostgreSQL<br/>Identity & Read Models")]
  API --> Redis[("Redis<br/>Rate Limiting")]
  Prom["Prometheus"] -->|Scrape /metrics| API
  Grafana["Grafana"] --> Prom
```

### Architectural Invariants
* **Single Source of Truth:** Only the C++ engine decides trade matches and mutates balances; it has zero runtime dependency on external databases.
* **Event-Sourced Projections:** PostgreSQL stores user credentials and materialized read models rebuilt deterministically from the engine's Protobuf event stream.
* **Unified Wire & Storage Contract:** Definitions under `proto/` serve simultaneously as the gRPC service interface and the binary record format persisted in the WAL.

---

## Quick Start (Windows + WSL 2)

### Prerequisites
* **Windows:** PowerShell and **Node.js 22** (required for running end-to-end tests and the automated demo workload).
* **WSL 2:** Ubuntu (tested on **26.04**) configured with **either**:
  * **Docker Mode (Recommended):** Docker Engine with Compose accessible by your WSL user.
  * **Native Mode (Zero-Root):** PostgreSQL server binaries installed in WSL. On first launch, the orchestrator automatically bootstraps an isolated C++ and Go toolchain into `~/.matchpoint` without requiring `sudo` or modifying system packages.

### Lifecycle Commands

```powershell
# Start the stack (auto-detects Docker Compose; falls back to native WSL processes)
.\matchpoint.ps1 start

# Seed demo accounts and execute simulated market-making & order flow
.\matchpoint.ps1 demo

# Gracefully stop all services and background processes
.\matchpoint.ps1 stop
```

> Both execution modes are verified against the integration suite. See [Test Results](docs/testing/TEST_RESULTS.md) and [Known Limitations](docs/KNOWN_LIMITATIONS.md) for parity details.

### Service Endpoints

| Service | Local URL | Notes |
| :--- | :--- | :--- |
| **Trading Terminal** | `http://localhost:3000` | React + TypeScript web interface |
| **Go API Gateway** | `http://localhost:8085` | REST & WebSocket server (avoids common `:8080` conflicts) |
| **Swagger / OpenAPI** | `http://localhost:8085/swagger` | Interactive REST API explorer |
| **Prometheus** | `http://localhost:9090` | Metrics collector *(Docker mode)* |
| **Grafana** | `http://localhost:3001` | Pre-provisioned operational dashboards *(Docker mode)* |

---

## Default Accounts & Environments

On first startup, `.\matchpoint.ps1 start` generates a `.env` file populated with cryptographically random secrets:

* **Trader Accounts:** Register directly via the web UI. Every new account is provisioned with **`100,000.00`** in simulated cash and **`500` units** each of **`ALPHA`**, **`BETA`**, **`GAMMA`**, and **`DELTA`**.
* **Administrator Console:** Sign in using `ADMIN_EMAIL` and `ADMIN_PASSWORD` from `.env` to access the **System Health** screen.
* **Demo Traders:** Running `.\matchpoint.ps1 demo` provisions `maya@demo.matchpoint.test` and `tariq@demo.matchpoint.test` (authenticated with `DEMO_PASSWORD` from `.env`).

---

## Testing & Benchmarks

Developing and running the native unit/benchmark suites uses the local WSL toolchain.

```powershell
# Run unit, integration, resilience, Docker, and end-to-end test suites
.\matchpoint.ps1 test

# Run C++ engine throughput and latency micro-benchmarks
.\matchpoint.ps1 bench
```

> **Note:** The end-to-end, demo, and Docker test suites expect an active stack (`.\matchpoint.ps1 start`); unit and engine suites manage their own isolated fixtures. Detailed numbers are documented in [Test Results](docs/testing/TEST_RESULTS.md) and the [Performance Report](docs/PERFORMANCE_REPORT.md).

---

## Technical Documentation

Full engineering specifications, operational runbooks, and verification reports live under `docs/`:

| Category | Document | Description |
| :--- | :--- | :--- |
| **Architecture & Core** | [System Architecture](docs/SYSTEM_ARCHITECTURE.md) | Service boundaries, ownership model, request lifecycles, and failure modes |
| | [Engine Design](docs/ENGINE_DESIGN.md) | Order book data structures, algorithmic complexity, and group-commit protocol |
| | [Matching Rules](docs/MATCHING_RULES.md) | Order types, time-in-force semantics, priority rules, and rejection codes |
| | [Accounting Model](docs/ACCOUNTING_MODEL.md) | Double-entry ledger, fund reservations, settlement math, and invariants |
| **Data & Protocols** | [Persistence & Recovery](docs/PERSISTENCE_AND_RECOVERY.md) | WAL framing, snapshot serialization, and crash-recovery replay |
| | [Event Model](docs/EVENT_MODEL.md) | Domain event taxonomy and WebSocket delta/snapshot protocol |
| | [API Reference](docs/API_REFERENCE.md) | REST endpoints, error envelopes, pagination, and WebSocket subscriptions |
| | [Database Schema](docs/DATABASE_SCHEMA.md) | PostgreSQL tables, constraints, and projection rebuild procedures |
| **Operations & Security** | [Deployment Guide](docs/DEPLOYMENT_GUIDE.md) | Docker vs. native deployment modes, environment variables, and runbooks |
| | [Security](docs/SECURITY.md) | Threat model, session rotation, rate limiting, and known risks |
| **Verification & Walkthroughs** | [Testing Strategy](docs/TESTING_STRATEGY.md) | Coverage matrix across unit, integration, resilience, load, and E2E suites |
| | [Performance Report](docs/PERFORMANCE_REPORT.md) | Benchmark methodology, latency percentiles, and engine optimizations |
| | [Demonstration Guide](docs/DEMONSTRATION_GUIDE.md) | Structured 5-, 15-, and 25-minute platform walkthroughs |
| | [Engineering Decisions](docs/ENGINEERING_DECISIONS.md) | Trade-off analysis behind key architectural and language choices |
| | [Known Limitations](docs/KNOWN_LIMITATIONS.md) | Explicit scope boundaries and unverified edge cases |
| | [Final Delivery Report](docs/FINAL_ENGINEERING_DELIVERY_REPORT.md) | Project completion summary and verification status |

---

## Repository Layout

```text
MatchPoint/
├── engine/          # C++20 core: include/mp/{domain,orderbook,matching,ledger,persistence,rpc}, src, tests, benchmarks
├── apps/
│   ├── api/         # Go REST/WebSocket gateway, gRPC client, auth, and PostgreSQL projectors
│   └── web/         # React + TypeScript trading terminal and admin console
├── proto/           # Canonical Protobuf definitions (gRPC contract & WAL event schema)
├── gen/             # Generated Go Protobuf and gRPC stubs
├── database/        # PostgreSQL schema migrations
├── infrastructure/  # Dockerfiles, Compose manifests, Prometheus & Grafana configs, orchestration scripts
├── tests/           # Cross-service harness, integration, resilience, load, and E2E suites
└── docs/            # Architecture specs, benchmark reports, walkthroughs, and screenshots
```
