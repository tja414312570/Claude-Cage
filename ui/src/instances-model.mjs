// What global management shows for one entry of GET /api/instances, and
// which actions it offers. Kept apart from the component so it can be tested.

// One of: running, service, stopped, cloning, deleting, unknown.
export function instanceState(item) {
  if (item.deleting) return "deleting";
  if (item.cloning) return "cloning";
  if (item.state_error) return "unknown";
  const { service, vm } = item.state || {};
  if (vm) return "running"; // also a VM left running without its service
  if (service) return "service";
  return "stopped";
}

// The actions to offer, in display order. Copying, changing the proxy and
// deleting need a stopped instance; an unfinished copy or deletion can only
// be deleted.
export function instanceActions(item) {
  if (item.operation?.running) return [];
  const state = instanceState(item);
  if (state === "deleting" || state === "cloning" || state === "unknown") return ["delete"];
  // Without a Cage account the instance cannot be started from here: its
  // workbench creates the account and installs the environment first.
  if (item.needs_setup) return state === "stopped" ? ["open", "set-proxy", "rename", "delete"] : ["open", "stop", "rename"];
  if (state === "stopped") return ["start", "clone", "set-proxy", "rename", "delete"];
  return ["open", "stop", "restart", "rename"];
}

// Only a running instance has a browser to preview.
export function canPreview(item) {
  return instanceState(item) === "running" && Boolean(item.state?.service) && !item.operation?.running;
}

// How long to wait before asking again: soon while something is changing,
// never while the window is hidden.
export function pollDelay(items, visible) {
  if (!visible) return 0;
  const changing = items.some(item => item.operation?.running || item.cloning || item.deleting);
  return changing ? 1500 : 5000;
}

// The name offered for a copy: "name 2", "name 3"… not already used.
export function copyName(source, items) {
  const taken = new Set(items.map(item => item.name.toLowerCase()));
  for (let n = 2; ; n++) {
    const candidate = `${source} ${n}`;
    if (!taken.has(candidate.toLowerCase())) return candidate;
  }
}

// The proxy offered by default: the one with fewest instances, then by name.
export function suggestedProxy(proxies) {
  const usable = proxies.filter(p => !p.problem);
  const pool = usable.length ? usable : proxies;
  return [...pool].sort((a, b) => (a.used_by?.length || 0) - (b.used_by?.length || 0) || a.name.localeCompare(b.name))[0]?.id || "";
}
