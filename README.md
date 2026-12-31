<div align="center">
  <img src="docs/images/logo.svg" width="104" alt="">
  <h1>Box Sensor</h1>
  <p><strong>See where a sandboxed AI agent really connects, from outside its sandbox.</strong></p>
  <p>
    <a href="https://github.com/boxfleet/sensor/actions/workflows/test.yml"><img src="https://img.shields.io/github/actions/workflow/status/boxfleet/sensor/test.yml?branch=main&label=tests" alt="Tests"></a>
    <a href="LICENSE"><img src="https://img.shields.io/github/license/boxfleet/sensor" alt="Apache-2.0 license"></a>
  </p>
  <p>
    <a href="#install-on-kubernetes">Install</a> ·
    <a href="#see-it-live">Try it</a> ·
    <a href="docs/findings.md">Test results</a> ·
    <a href="#limits">Limits</a> ·
    <a href="CONTRIBUTING.md">Contributing</a>
  </p>
</div>

Box says what it decided. The sensor says what happened.

The sensor observes the network traffic of a [Strands Box](https://github.com/strands-agents/box) from outside the box. It reads the kernel events of [Tetragon](https://github.com/cilium/tetragon), and writes one record for each outbound TCP connection: which box, which process, where to, how many bytes, and whether it went through Box's gateway or around it.

## How it works

![Box and Box Sensor each send OpenTelemetry records to the Strands Fleet hub, which compares them](docs/data-flow.svg)

1. **Box** decides on each request, and sends its decisions as OpenTelemetry (OTLP) logs and traces.
2. **Tetragon** uses eBPF to see each TCP connection that leaves the pod, also those of a tool that goes around Box.
3. **Box Sensor** makes one record for each connection, and sends it as an OTLP log.
4. **The Strands Fleet hub** compares what Box decided with what happened. Another OTLP receiver can store the sensor's records, but it does not make this comparison.

## What is tested

Eight cases gave the expected result in 20 of 20 runs, in Docker and in Kubernetes. [Test results](docs/findings.md) has each case, what we learned, and how to run the test yourself.

## Install on Kubernetes

The sensor is a DaemonSet with one pod on each node. It needs no kernel rights and no Kubernetes API access. It reads Tetragon's event file through a read-only mount. Tetragon needs `SYS_ADMIN` and `SYS_PTRACE`, so a cluster administrator must install it.

1. Build the image and make it available to the nodes. Set `VERSION` to the release tag or commit you want `-version` to print.
   ```bash
   docker build --build-arg VERSION=v1.2.3 -t box-sensor:latest sensor/
   docker run --rm box-sensor:latest -version
   ```
2. Install Tetragon v1.8.0 with `deploy/tetragon-values.yaml`:
   ```bash
   helm install tetragon tetragon --repo https://helm.cilium.io --version 1.8.0 -n kube-system -f deploy/tetragon-values.yaml
   ```
3. Set the namespace in `deploy/policy.yaml`, and apply it. It observes pods with the label `box-sensor/observe: "true"`.
4. Set `HUB_URL` in `deploy/sensor.yaml`, and apply it. With an empty address, the sensor writes JSON lines to its log.

## Settings

Pass these flags to `box-sensor` (defaults match `sensor/main.go`):

| Flag | Default | Meaning |
| --- | --- | --- |
| `-version` | `false` | Print the build version and exit. Without `VERSION`, print the Git commit (or `devel` if unavailable) and Go version. |
| `-events` | `/var/log/tetragon/tetragon.log` | Tetragon's JSON event file |
| `-tetragon-metrics` | `http://127.0.0.1:2112/metrics` | Tetragon's metrics address |
| `-hub` | empty (stdout) | Base address of an OTLP receiver, for example `http://hub:4318`. When empty, writes JSON lines to stdout. |
| `-node` | `NODE_NAME` | Name of this node (uses the `NODE_NAME` environment variable when not set) |
| `-box-binary` | `/opt/box/box` | Path of the Box program inside its container |
| `-report-every` | `10s` | Time between updates of an open connection |
| `-health-every` | `30s` | Time between health records |

## See it live

`make demo-ui` starts a kind cluster named `box-demo` that stays, with five real boxes, the sensor, and the Strands Fleet hub with its UI on <http://127.0.0.1:5190/>. Each box gets the newest policy of the hub when its pod starts. All hosts of the agents are the test server in the cluster, so no request leaves it.

It needs Docker on ARM64, Python 3, `gh`, `kind`, `kubectl`, `helm`, Go 1.27, Node 24 and a clone of Strands Fleet beside this folder:

```bash
git clone https://github.com/boxfleet/fleet ../strands-fleet-sensor
```

1. **A block that is not in effect yet.** Open Dropbox on the map, and block it. The boxes that use it get an amber line, because they still run with the older policy. Delete a pod, and its new box loads the block:
   ```bash
   KUBECONFIG=.kind/box-demo kubectl -n boxes delete pod -l app=docs-writer
   ```
2. **A tool that goes around Box.** `release-notes` runs a tool with `contain_egress = false`. The map shows it as a dashed red line. In the Observed tab, "Block in policy" adds a rule that stops Box from starting the tool. Restart the box with `-l app=release-notes` to load it.
3. **A denial that held.** In the Blocked tab, `docs-writer` and `code-review` have denied requests, and the sensor saw 0 bytes leave.
4. **A box that missed a restart.** The demo blocks Slack after `triage-bot` starts, so this box still sends data to Slack.
5. **A box that reports nothing.** `invoice-bot` sends no records to the hub. Only the sensor sees its traffic, as "No decision" in the Observed tab.

Ctrl-C stops the UI, not the cluster. This opens the UI again:

```bash
KUBECONFIG=.kind/box-demo kubectl -n boxes port-forward pod/hub 5190:4319
```

`make demo-ui` always starts with a new cluster, and `make demo-ui-down` deletes it. "Simulate an attack" does not work with these boxes.

## Records

The sensor sends OTLP logs as JSON to `<HUB_URL>/v1/logs`. The field names are in `sensor/otlp.go`.

- **Connection** (`box-sensor.network`): a record has an ID. A later record with the same ID replaces the earlier one. An open connection gets an update each 10 seconds if it changed. After a restart, the sensor can send a record again with the same ID.
- **Role:** `box` is Box's own trusted process, which is its gateway but also its telemetry export. `direct` is any other process.
- **Health** (`box-sensor.health`): sent each 30 seconds. It reports if Tetragon answers, if its policy is active, and if events or records were lost. Without a recent healthy record, "no connections" proves nothing.

If the receiver is away, the sensor keeps up to 20,000 records, tries again, and counts what it drops.

## Limits

- The sensor does not match connections to decisions. The hub does that, by the order of events and an undocumented ID format. The local port of the connection in Box's record would make the match exact.
- Tetragon can miss the connections of a new pod in its first 50 ms. Box starts more slowly than that, so its connections were all seen.
- Two denied connections that are open at the same time look the same, so a swap between them would not be noticed.
- The sensor checks Tetragon each 30 seconds, so it can miss a shorter Tetragon restart. Connections that were open during a restart are counted as `connections_unseen`, not reported.
- Each send call is one kernel event. The cost at high traffic is not measured.
- `tcp_sendmsg` gives the bytes that the process asked to send, TLS included.
- The gateway is recognized by its process ID and its network namespace. A process that takes over the gateway looks like the gateway.
- Not tested: several nodes, managed Kubernetes, other kernels, x86-64, high load, WebSocket, HTTP/2 and IPv6. UDP is not observed.

## Related projects

| Project | What it does |
| --- | --- |
| [Strands Box Operator](https://github.com/boxfleet/strands-box-operator) | Runs each agent in a Strands Box on Kubernetes and changes its policy while it runs. |
| [Strands Fleet](https://github.com/boxfleet/fleet) | Shows live what each agent calls and what its policy denies. |
| **Box Sensor** (this one) | Sees each TCP connection of a box in the kernel, also one that goes around Box. |
| [boxtester](https://github.com/boxtester-dev/boxtester) | Tests your sandbox settings on your machine and in CI. |

## License

[Apache-2.0](LICENSE). This project is not part of Strands Box.
