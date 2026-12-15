# Phase 1: Test bed on Windows

Two copies of the storefront, same five service names, same traffic.

| | Datadog copy `apm-test-apps` | New Relic copy `apm-test-apps-nr` |
|---|---|---|
| Frontend | 5300 | **5400** |
| Gateway (api-gateway) | 8070 | **8170** |
| inventory / pricing / order / notification | 8071 / 8072 / 8073 / 8074 | **8171 / 8172 / 8173 / 8174** |
| Agent | Datadog Java + RUM | New Relic Java + Browser |

## Done by Claude (files only)
- [x] `apm-test-apps-nr` created (only `java-app` and `rum-web-app`; no logs, no Datadog agent; 46 MB).
- [x] `java-app\scripts\run-all-services.ps1`: ports +100, `-javaagent:newrelic\newrelic.jar`, `NEW_RELIC_APP_NAME=<service>`, logs-in-context settings, license key read from env or `Code\.o11y-migrate-keys.env` (never printed). Services find each other via `-Dsvc.<name>.port=` (no rebuild needed).
- [x] `rum-web-app`: port 5400, calls the gateway on 8170, Datadog RUM and Logs scripts removed, every page loads `/js/newrelic-browser.js` first (placeholder until you fill it).
- [x] `generate-traffic-both.ps1`: drives both gateways at the same time with the same load; refuses to start if either is down.
- [x] Test bed fix: the fifth service is `pricing-service` (it was `payment-service`), and the host is `CRUSADER`.

## Your steps (each needs a download, an admin prompt, or New Relic's UI)
Run from `C:\Users\dandy\OneDrive\Desktop\DxHero\Code`.

1. **Save the three New Relic keys** (Phase 0 is not complete without them): click the copy icon on the USER row, then INGEST - LICENSE row, in the New Relic API Keys page, while `.\o11y-migrate\scripts\capture-nr-keys.ps1 -TimeoutSeconds 300` runs.
2. **NR Java agent** (downloads one zip from download.newrelic.com):
   `.\o11y-migrate\scripts\get-newrelic-agent.ps1`
3. **NR browser snippet:** in New Relic, Integrations & Agents > Browser monitoring > JavaScript snippet > `storefront-web` > copy the snippet, then:
   `.\o11y-migrate\scripts\set-nr-browser-snippet.ps1`
4. **NR infrastructure agent** (MSI install; elevated PowerShell):
   `.\o11y-migrate\scripts\install-nr-infra-agent.ps1`
5. **Start everything**
   - Datadog copy (unchanged): `cd apm-test-apps\java-app; .\scripts\run-all-services.ps1`, then `cd ..\rum-web-app; python server.py`
   - New Relic copy: `cd apm-test-apps-nr\java-app; .\scripts\run-all-services.ps1`, then `cd ..\rum-web-app; python server.py`
6. **Traffic for 30 minutes:** `.\apm-test-apps-nr\generate-traffic-both.ps1 -DurationMinutes 30`

## Check (step 7 of the plan)
- New Relic: 5 services, 1 browser app (`storefront-web`), 1 host (`CRUSADER`), logs.
- Datadog: the same 5 services from the original copy.

## Verified on this machine (2026-12-10)
- NR Java agent 9.6.0 downloaded into `apm-test-apps-nr\java-app\newrelic\` (jar 39 MB).
- Datadog copy started: 5 services on 8070-8074 healthy, web on 5300 answers 200. **Left running.**
- NR copy started with `run-all-services.ps1 -NoAgent`: 5 services on 8170-8174 healthy; an order placed through 8170 went through 8173, 8171, 8172 and 8174; nothing touched the 807x ports. Then stopped.
- NR agent 9.6.0 **starts on Java 25** (loads config, writes its log, JVM keeps running), tested with a fake key. Whether it instruments Java 25 correctly is only known once real data flows.
- Gotcha: a license key made only of digits would be read as a number by the agent's config parser. Real keys contain letters, so this does not matter.

## Update (later on 2026-12-10)
- Created a new NR Ingest-License key `o11y-migrate-license`, saved to the keys file (40 chars, ends NRAL; never printed).
- NR copy running **with the agent**: all 5 services connected to collector.newrelic.com. Web on 5400 answers 200.
- Dual traffic run started (30 min, both copies).

- NR infrastructure agent installed (user ran the script as admin); host `CRUSADER` visible in NR Infrastructure (confirmed by user). Slow-download fix: MSI fetched with curl into `%TEMP%\nr-infra-dl`, script uses it if present. Log forwarding file written for the NR copy's logs.
- 5 NR services visible in APM (confirmed by user).

- NR browser snippet (Pro + SPA, 81 KB) written to `rum-web-app\public\js\newrelic-browser.js` (copied from the UI via its Copy button; passes `node --check`). Storefront on 5400 loads it (`window.newrelic` defined), calls the gateway on 8170 and sends beacons to bam.nr-data.net.

- Logs from the NR copy visible in NR Logs (confirmed by user). **Phase 1 step 7 check passes for New Relic:** 5 services, 1 browser app, 1 host, logs.

- New NR User key `o11y-migrate-user` created and saved as NEW_RELIC_USER_KEY and NEW_RELIC_API_KEY in the keys file. All 5 keys now set.

## Still blocked (needs you)
(Nothing is blocked any more; this section is historical.)
(Infra agent and browser snippet are now done; remaining: User key, logs check, confirming `storefront-web` data in NR.)
- NR User key (`NEW_RELIC_USER_KEY` / `NEW_RELIC_API_KEY`) not saved: needed for Phase 2/3 (discover, terraform apply), not for Phase 1.
- NR browser snippet not in `newrelic-browser.js` (browser app will show no data until then).
- NR infrastructure agent not installed (needs an elevated prompt, which I cannot approve); so no host and no logs in NR yet.

## Known risks
- The NR Java agent's support for Java 25 (installed here) is unverified. If the agent refuses to start, check `java-app\logs\*.error.log` and `newrelic\logs`; a Java 21 JVM may be needed.
- Everything runs on one host, so the New Relic and Datadog infrastructure agents both report `CRUSADER`.
- Nothing in this phase has been run yet.
