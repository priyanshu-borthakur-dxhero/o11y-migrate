# Phase 0: accounts and keys (about 1 hour, done by you)

Never paste a key into chat, a file in this repo, or a terminal command line.
Step 4 stores them safely.

## 1. New Relic (free account)
1. Sign up at https://newrelic.com/signup. **Note the region (US or EU).** The tool needs it (`--region`).
2. Create one **Browser** app named `storefront-web` (Add data > Browser). Phase 1 pastes its snippet.
3. Create keys: profile menu > **API keys** > Create a key.
   - **User key**: name it `o11y-migrate-readonly`. It acts as you; the tool only ever sends read queries.
   - **License key** (type "Ingest - License"): for the agents.
4. Find your **account ID** (API keys page, or the number in the account dropdown). Needed for `discover --account-id`.

## 2. Datadog (DxHero Technology org)
**First confirm you are in the DxHero Technology org** (org name is under your avatar). Do not do this in a customer org.
1. Organization Settings > **Service Accounts** > New: `o11y-migrate-test`.
2. Add an **application key** to that service account with these scopes only:
   `dashboards_read`, `dashboards_write`, `monitors_read`, `monitors_write`, `timeseries_query`, `apm_read`, `logs_read_data`.
3. Reuse the org's existing **API key** (Organization Settings > API Keys). Do not create a new one unless needed.
4. Note your **site** (for example `datadoghq.com`). Pass it as `datadog_api_url` in Terraform if it is not the US1 default.

## 3. Check the free-tier limits are enough
New Relic free: 1 full user, 100 GB/month, no expiry. Nothing else to do.

## 4. Store the keys (masked prompt, user-level environment variables)
```powershell
cd C:\Users\dandy\OneDrive\Desktop\DxHero\Code\o11y-migrate
.\scripts\phase0-keys.ps1
```
Open a **new** terminal, then confirm (shows names and lengths only, never values):
```powershell
.\scripts\phase0-keys.ps1 -Check
```
Variables set: `NEW_RELIC_USER_KEY`, `NEW_RELIC_API_KEY`, `NEW_RELIC_LICENSE_KEY`, `DD_API_KEY`, `DD_APP_KEY`.

## Done when
`-Check` shows all five as set. Then tell me, with the **NR region and account ID** (these are not secrets), and Phase 1 can start.
