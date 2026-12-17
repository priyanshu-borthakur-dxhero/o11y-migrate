# o11y-migrate

Moves an observability setup from New Relic to Datadog. Binary: `migrate` (`go build -o migrate ./cmd/migrate`). See `PLAN.md` for the design and `STATUS.md` for where things stand.

A migration has two stages.

## Stage 1: discover and assess (what is there, what will it take)

Read-only, and the only stage a consultant needs before agreeing the scope with a customer.

```
migrate discover --config migrate.yaml            # read the New Relic account into a snapshot (needs the user key in the environment)
migrate assess   --snapshot <snapshot dir> [--mapping <file>] [--out <dir>]
```

`discover` writes a verified snapshot (`inventory.json`, `manifest.json`, raw API pages) and a basic `report.html`. `assess` works offline from that snapshot and writes two files, into the snapshot directory or `--out`:

- `assessment.xlsx`: sheets Summary, Entities, Dashboards, Widgets, Alert conditions, Policies & workflows, Destinations, Blockers. The Widgets and Alert conditions sheets end with an empty "Consultant notes" column.
- `assessment.html`: the same content as one self-contained page that prints cleanly to A4 landscape (no scripts, no network).

What the assessment tells you:

- **Scope.** Everything `discover` found, classified: APM services (language, agent version, environment), hosts, browser apps, workloads, dashboards with their widgets and the NRQL event types they read, alert policies and conditions with the workflows that route them, workflows and destinations (addresses masked).
- **Readiness.** For dashboards, widgets and alert conditions: how many the tool converts as is (**auto**), converts but a human must check (**review**: an approximation, or a DDSQL draft added by hand), or leaves to a human (**manual**). The statuses come from exactly the same translation as `plan`, so the two can never disagree.
- **Blockers.** The manual items grouped by cause (an event type or attribute missing from the mapping catalog, an unsupported NRQL function or clause, an unsupported condition type or widget type, ...), ranked by how many widgets and conditions each one blocks, with examples and what to do. Adding the missing event types or attributes to the mapping catalog is the cheapest way to cut the manual count.
- **Effort.** Review hours = items per status times minutes per status. The weights are shown next to the estimate and live in the mapping catalog under `defaults.assessment.minutes` (default auto 2, auto_warn 10, auto_ddsql 20, manual 45). They are review-time weights, not tool run time. Override them with `--mapping`:

  ```yaml
  defaults:
    assessment:
      minutes: {auto: 1, auto_warn: 15, manual: 90}
  ```

- **Not assessed.** A fixed list of what `discover` does not read, so the consultant covers it with the customer: SLOs and service levels, synthetic monitors, data ingest volume and custom event types in use, mobile apps, cloud integrations, Kubernetes clusters as entities, log parsing and drop rules, users and teams.

`assess` is informational: it exits 0 even when items are manual. Usage errors exit 2 and runtime errors (unreadable or tampered snapshot) exit 1.

## Stage 2: plan, generate, validate, apply (do the migration)

```
migrate plan     --snapshot <dir>                      # translate; status of every condition and widget; exit 3 if anything is manual
migrate generate --snapshot <dir> [--dashboard <sel>]  # Terraform and JSON drafts (add --monitors with --dashboard to include alerts)
migrate validate --snapshot <dir> [--dashboard <sel>]  # compare query results on both platforms (needs both API keys)
migrate apply    --dir <terraform dir> [--yes]         # terraform init + plan; creates only with --yes
```

`plan` and `generate` take `--mapping <file>`, a YAML override merged onto the built-in catalog (`internal/mapping/default.yaml`), so the same file can carry the extra event types and attributes found in stage 1 and the effort weights.

## Tests

```
go test -short ./...
```

Without `-short` some tests call the network.
