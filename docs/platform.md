# Cage Platform Design

Cage Platform turns the single-instance Cage into a host-local instance
manager with a shared proxy data plane and a controlled MCP surface. The
first version deliberately stays on one machine: it is not a vCenter, and
it does not claim vMotion, shared storage or cluster HA.

## Goals

- Inventory every environment, including the legacy root profile.
- Create, start, stop, restart, clone, rebind and delete instances without
  races between the CLI, the Hub, MCP and background jobs.
- Build the guest system once and copy it for new instances.
- Keep each instance's machine identity, disk, logins, projects and network
  checks independent.
- Make MCP an adapter over the same platform operations, never a second
  implementation.

## Non-goals for v1

- Multiple hosts, shared storage, live migration or cluster scheduling.
- Snapshots and suspend/resume (these come after the lifecycle is durable).

## Object model

| Object | Meaning |
| --- | --- |
| `Host` | This computer: platform root, version, capacities. |
| `Template` | A built base environment that new instances copy. |
| `Instance` | One profile with its own disk, identity, workbench session and proxy binding. |
| `ProxyExit` | One shared-core listener: a port, password and fixed route. |
| `Operation` | A durable lifecycle job with an id, state and result. |
| `LocalVault` | The root `password-vault.json` shared by instances and shown in the Hub. |
| `McpClient` | A separate identity with a scope, not the desktop session. |
| `AuditEvent` | Who asked for which operation, and what happened. |

The legacy root profile (`~/.claude-cage`) is instance `default`. Its profile
path is the root itself and is never moved. New installs without a
`config.json` have no default instance.

## Data plane

```
CLI / Hub UI / MCP
        |
        v
  control plane (inventory, lifecycle, templates, proxies)
        |
        v
  per-instance VM + workbench + network gate
        |
        v
  one shared Mihomo core -> one listener per ProxyExit
```

An instance never starts or stops the shared core. Stopping an instance only
closes its own VM and control service.

A node or exit can be measured before any exit exists: the proxy manager
starts a private temporary core on a random loopback port, tests through it,
and stops it when proxy management stops. This core carries no instance
traffic and never changes the saved proxies.

## Invariants

1. **One writer per instance.** Start, stop, restart, clone, delete and
   rebind take an OS-backed per-instance lock. Locks are taken in id order so
   a clone that locks two instances cannot deadlock.
2. **No age-based lock stealing.** Registry and hub locks are advisory OS
   locks released with the process. A crashed command never leaves a lock
   that another command must guess about.
3. **Persist before side effects.** A proxy change is saved before the shared
   core reloads. If the core refuses it, the previous store is saved again
   and the core is restored.
4. **A revision names the actual exit.** It includes the exit id, final node,
   route hops, relay strategy and the configuration of every node used. A
   source refresh that keeps node ids but changes a server, port or
   credential therefore closes the network gate until the instance checks
   the new exit again.
5. **Local access does not use a Cage account.** The workbench session,
   Host/Origin checks and launcher token protect local operations. Legacy
   `account.json` files may remain on disk but cannot lock, gate or corrupt
   the account-free workspace.
6. **A failed build leaves the disk but not the processes.** Failure or
   cancellation stops the base VM and its control service. The shared proxy
   core is untouched because other instances use it.
7. **Existing environments keep their own disk.** Registering `default` or
   pointing an empty instance at the shared base never moves an existing VM.

## Current lifecycle

### First install

1. Global management starts without an account or password screen.
2. The user imports nodes and creates at least one exit.
3. The base profile (`<root>/base`) is bound to the chosen exit and builds
   Debian and the development tools once. It goes directly from service
   startup to mirror measurement; there is no account-unlock phase.
4. A new instance gets a six-hex id, its own profile under `<root>/inst`,
   a pointer to the root plaintext vault, a proxy binding and a base pointer.
5. The first start clones the shared base into the instance's Lima home with
   a new machine identity, then configures shares and resources as before.
6. The Hub opens the instance's workbench only after the durable start
   operation succeeds. A failed start stays on the instance row as an
   operation error; it does not navigate to a half-ready workbench.

### Upgrading a single instance

1. On Hub/CLI inventory access, a root with `config.json` is registered as
   the reserved `default` instance.
2. The root's disk, projects and own proxy store stay in place.
3. Deletion of `default` is refused; it can be cloned, started, stopped,
   renamed and rebound.

### Proxy refresh

1. Parse and validate the whole candidate store.
2. Save the candidate.
3. Ask the shared core to reload it.
4. On failure, restore the previous store and core.

Bound instances observe the new revision on their next gate check. A changed
node configuration is not silently accepted as the same exit.

## Local access and password vault

Cage distinguishes application state from who may use the local application.
There is no Cage account, login, unlock screen or development/production
account switch. The server still enforces the local HTTP Host, Origin, session
cookie, launcher token and paired-phone tunnel checks so deleting the account
does not delete transport security.

The password vault is always local and unencrypted:

```json
{
  "entries": [],
  "blocked": [],
  "guest_passwords": {}
}
```

`password-vault.json` is written atomically and protected by the operating
system's private-file permissions and an OS file lock. Existing entries keep
the same fields and are shown directly in the Hub and workbench without an
unlock step. Anyone who can read the data directory may read those passwords;
the UI states this explicitly. An older encrypted envelope is not overwritten
automatically, because Cage no longer has a password from which to derive its
key. Back up or migrate such a file before adding new plaintext entries.

## Platform API

The current Hub routes are the implementation of the control plane. The
versioned API below is the compatibility boundary for MCP and automation:

```
GET    /api/v1/host
GET    /api/v1/instances
GET    /api/v1/instances/{id}
POST   /api/v1/instances/{id}/actions/{action}
GET    /api/v1/operations
GET    /api/v1/operations/{id}
GET    /api/v1/templates
GET    /api/v1/proxies
```

Long actions return an `operation_id`; they do not hold an HTTP connection
for the whole VM boot. Operations are persisted before execution so a Hub
restart can report an interrupted job and offer recovery. The current
subset (`/api/v1/host`, instances, actions, operations, templates and
proxies) is served by the Hub; the operations page shows the same records.

## MCP

`cage mcp` is an adapter over the same handlers the Hub and the Cage window
use. It supports stdio for process-based clients and an optional Streamable
HTTP endpoint on `http://127.0.0.1:3001/mcp`, managed from Hub settings or
with `cage mcp start|status|stop`. The HTTP listener is loopback-only and
keeps the SDK's DNS-rebinding protection enabled. Every tool calls a real handler: instance
lifecycle through the instance manager, proxies through proxy management, and
everything inside an instance through `workbench.AgentOperations()` named
operations, the validated `AgentRequest()` path, or the terminal and VNC
WebSockets. The tool list is in [MCP](guide/mcp.md).

| Area | Tools | Underlying interface |
| --- | --- | --- |
| Instances | `instance_*` | `instances.Manager`; `instance_batch_create` uses `hubserver.BatchCreateInstances` (the Hub's `batch-create`); `instance_batch_delete` stops then deletes each instance like the Hub page; `instance_open` uses `hubserver.LaunchDesktopShell` (`CAGE_DESKTOP_SHELL`); focus/topmost/close-window are `native.submit` actions `focusWindow`, `topmostWindow`, `quitNow` |
| Proxies | `proxy_*` | proxy hub manager; `proxy_batch_create` / `proxy_batch_delete` use `Hub.CreateNodes` / `Hub.DeleteMany` (one transaction, one core reload) |
| Apps | `hub_app_*`, `hub_ai_providers` | Hub application engine and authenticated `/api/apps` routes; `hub_app_menus` / `hub_app_menu_data` expose enabled apps' manifest menus and their declared store columns |
| Debian | `guest_exec` | `guest.exec` → `POST /api/guest/exec`: `timeout` kill, bounded stdout/stderr, quoted cwd/env, no command allow-list |
| Terminals | `terminal_*` | `terminals.create` / `terminals.close` and `/api/terminals/{id}/stream` |
| Desktops | `app_*`, `claude_desktop_*`, `desktop_instance_*`, `desktop_screenshot`, `desktop_input` | `desktop-apps.*`, `claude-desktop.*`, `desktop-instances.*`, the authenticated `/api/vnc` gateway |
| Sensitive | `vault_*`, `account_*`, `mobile_*`, `claude_accounts_*`, `client_*`, `native_submit` | `vault.*`, `account.*`, `mobile.*`, `claude-accounts.*`, `client.*`, `native.submit` |
| Raw | `cage_request` | `AgentRequest()` checks; sensitive paths need `confirm_path` equal to `path` |

Sensitive and destructive tools carry the MCP destructive hint. Passwords are
returned only on an explicit reveal with the same account-password
reauthentication as the UI, and are never logged. The vault stays a local
plaintext file. Nothing but protocol frames is written to MCP stdio.

Later: scoped clients (`read`, `operate`, `admin`), idempotency keys and
audit events.

## Roadmap

1. **Stability (done in this change set)**: per-instance locks, OS-backed
   registry/hub locks, node-config revisions, persist-before-apply proxy
   changes, account-free operation, base failure cleanup and plaintext-vault
   serialization.
2. **Inventory (started)**: register the legacy root as `default`, keep its
   profile and proxy store, include it in usage and vault views.
3. **Operations (started)**: durable records under `<root>/operations`,
   operation ids on every lifecycle action, tail output, cancel and restart
   recovery. Next: richer phases and a recovery action per job.
4. **Templates**: explicit template versions and per-instance provenance;
   rebuilding a template never changes an existing instance.
5. **MCP platform**: loopback Streamable HTTP is available; next are scoped
   clients, idempotency and audit.
6. **Advanced**: suspend/resume, snapshots, export/import, then multiple
   hosts and shared storage.
