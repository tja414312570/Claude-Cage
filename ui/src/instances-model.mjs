// What the instances page shows for one entry of GET /api/instances, and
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

// The actions to offer, in display order. The default instance cannot be
// renamed or deleted, and an instance cannot stop or delete itself from its
// own page: that would cut the page off its server.
export function instanceActions(item) {
  if (item.operation?.running) return [];
  const state = instanceState(item);
  if (state === "deleting") return item.current ? [] : ["delete"];
  if (state === "unknown") return item.default ? [] : ["delete"];
  const renamable = item.default ? [] : ["rename"];
  if (item.current) return renamable;
  if (state === "cloning") return ["delete"];
  const deletable = item.default ? [] : ["delete"];
  if (state === "stopped") return ["start", "clone", ...renamable, ...deletable];
  return ["open", "stop", "restart"];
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

// Instances that are not the default one, for the empty hint.
export function otherInstances(items) {
  return items.filter(item => !item.default);
}
