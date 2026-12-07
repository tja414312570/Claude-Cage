// Pure filtering and sorting helpers for NodesTab.

export function nodeExitUsers(node) {
  return node?.exit_used_by ?? node?.used_by ?? [];
}

export function isNodeCreatable(node) {
  return Boolean(node) && !node.problem && !node.blocked_reason && !node.relay_required && nodeExitUsers(node).length === 0;
}

export function isNodeTestable(node) {
  return Boolean(node) && !node.problem && !node.blocked_reason;
}

export function nodeDelayMs(entry) {
  if (entry == null) return null;
  if (typeof entry === "number" && Number.isFinite(entry) && entry >= 0) return entry;
  if (typeof entry === "object" && typeof entry.ms === "number" && Number.isFinite(entry.ms)) return entry.ms;
  const text = typeof entry === "object" ? entry.label : String(entry);
  const match = String(text || "").match(/^(\d+)\s*ms$/i);
  return match ? Number(match[1]) : null;
}

export function nodeFilterCounts(nodes = []) {
  const counts = { all: nodes.length, free: 0, used: 0, problem: 0 };
  for (const n of nodes) {
    if (isNodeCreatable(n)) counts.free++;
    if (nodeExitUsers(n).length > 0) counts.used++;
    if (n.problem || n.blocked_reason || n.relay_required) counts.problem++;
  }
  return counts;
}

function matchesStatusFilter(node, statusFilter) {
  switch (statusFilter) {
    case "free":
      return isNodeCreatable(node);
    case "used":
      return nodeExitUsers(node).length > 0;
    case "problem":
      return Boolean(node.problem || node.blocked_reason || node.relay_required);
    default:
      return true;
  }
}

export function filterAndSortNodes(
  nodes = [],
  { query = "", statusFilter = "all", sourceFilter = "", sortBy = "region", delays = {} } = {},
) {
  const needle = query.trim().toLowerCase();
  const filtered = nodes.filter(n => {
    if (sourceFilter && n.source_id !== sourceFilter) return false;
    if (!matchesStatusFilter(n, statusFilter)) return false;
    if (!needle) return true;
    const haystack = [
      n.name,
      n.source,
      n.type,
      n.server,
      n.port != null && n.port !== "" ? String(n.port) : "",
      ...(n.used_by || []),
      ...(n.exit_used_by || []),
    ].filter(Boolean).join(" ").toLowerCase();
    return haystack.includes(needle);
  });

  if (sortBy === "region") return filtered;

  const sorted = [...filtered];
  sorted.sort((a, b) => {
    switch (sortBy) {
      case "delay": {
        const ad = nodeDelayMs(delays[a.id]);
        const bd = nodeDelayMs(delays[b.id]);
        if (ad != null && bd != null && ad !== bd) return ad - bd;
        if (ad != null && bd == null) return -1;
        if (ad == null && bd != null) return 1;
        return String(a.name || "").localeCompare(String(b.name || ""));
      }
      case "name":
        return String(a.name || "").localeCompare(String(b.name || ""));
      case "protocol": {
        const protoDiff = String(a.type || "").localeCompare(String(b.type || ""));
        return protoDiff !== 0 ? protoDiff : String(a.name || "").localeCompare(String(b.name || ""));
      }
      default:
        return 0;
    }
  });
  return sorted;
}
