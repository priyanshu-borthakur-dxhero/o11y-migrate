# testbed/k8s - local Kubernetes lab for the infrastructure tests

Docker Desktop's single-node Kubernetes (`docker-desktop` context, node `docker-desktop`)
running both agents side by side, plus a steady workload, so the same hosts, containers and
pods report to New Relic and Datadog. Cluster name `o11y-lab` on both sides.

| File | What it is |
|---|---|
| `datadog-values.yaml` | `datadog/datadog` chart: Agent DaemonSet + Cluster Agent, kube-state-metrics core, `kubelet.tlsVerify: false`, logs/APM/NPM off |
| `newrelic-values.yaml` | `newrelic/nri-bundle` 9.0.5: infrastructure (privileged, `hostNetwork`), kube-state-metrics, kube-events |
| `workload.yaml` | namespace `o11y-load`: CPU burner, memory holder, nginx x3 + load generator, a crash-looping pod, a never-ready deployment |
| `install.ps1` | creates the key Secrets from the keys file, prepares the node, installs both charts and the workload |

No keys are stored here: `install.ps1` reads them from the keys file and creates
`datadog/datadog-secret` and `newrelic/newrelic-license`.

## Run

```powershell
.\testbed\k8s\install.ps1 -KeysFile ..\.o11y-migrate-keys.env
kubectl --context docker-desktop get pods -A
```

Always pass `--context docker-desktop`: other kubectl contexts on this machine are real clusters.

## Things that bit us (Docker Desktop 4.34, WSL2)

- **New Relic infra agent: "path / is mounted on / but it is not a shared or slave mount".**
  dockerd's root mount must be shared. `install.ps1` runs, in a privileged busybox with
  `--pid=host`, `nsenter -t <dockerd pid> -m -- mount --make-rshared /`. It does not survive
  a Docker restart: run `install.ps1` again (or just that step) after each restart.
- **NetworkSample showed the agent pod's own eth0.** `newrelic-infrastructure.hostNetwork: true`
  fixes it. Set it only there: the global `hostNetwork` makes `nri-kube-events` clash on ports.
- **New Relic skips lo/veth/tun/tap interfaces by default; Datadog reports them.** Expected:
  `migrate validate` explains the Datadog-only rows.
- **`nri-metadata-injection` never started** (its cert job image from registry.k8s.io would not
  pull). Disabled; it only labels app pods for APM.
- **`helm pull` timed out** on a slow link. `install.ps1` downloads the nri-bundle chart with curl
  from the GitHub release instead.
- **Kubernetes would not start: "initializing PKI"** (certificates from a previous year had
  expired). Quit Docker Desktop, rename `%LOCALAPPDATA%\Docker\pki` aside and start again; Docker
  regenerates it. Docker did not rewrite `~/.kube/config`, so kubectl then failed with "x509:
  unknown authority": issue an admin client certificate (`O=system:masters`) from the new
  `pki\ca.crt`/`ca.key` and update the `docker-desktop` cluster and user in the kubeconfig.
- **Docker Desktop "removing stale socket ... userAnalyticsOtlpHttp.sock".** Quit Docker,
  `wsl --shutdown`, rename `%LOCALAPPDATA%\Docker\run` aside, start Docker again. Every forced
  kill leaves the socket behind again.
- Give the Docker VM at least 8 GB: both agents' stacks plus the workload do not fit in 2 GB.
