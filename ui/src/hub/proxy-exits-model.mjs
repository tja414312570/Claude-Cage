// Pure filtering, sorting, and bounded background-probe helpers for ExitsTab.

export function routeTextOf(p) {
  const hops = p?.route || [];
  if (hops.length <= 1) return p?.node_name || p?.node || "";
  return hops.map(hop => (hop.relay
    ? (hop.active_node_name ? `${hop.source_name || ""} ${hop.active_node_name}` : hop.source_name || "")
    : (hop.node_name || hop.node_id || ""))).join(" ");
}

export function exitDelayMs(entry) {
  if (entry == null) return null;
  if (typeof entry === "number" && Number.isFinite(entry) && entry >= 0) return entry;
  if (typeof entry === "object" && typeof entry.ms === "number" && Number.isFinite(entry.ms)) return entry.ms;
  const text = typeof entry === "object" ? entry.label : String(entry);
  const m = String(text || "").match(/^(\d+)\s*ms$/i);
  return m ? Number(m[1]) : null;
}

export function proxyVerification(p, verified = {}) {
  return verified?.[p.id] || p.exit?.verification || null;
}

export function proxyFilterCounts(proxies, verified = {}) {
  const counts = { all: proxies.length, inUse: 0, idle: 0, problem: 0, unverified: 0 };
  for (const p of proxies) {
    const used = (p.used_by?.length || 0) > 0;
    if (used) counts.inUse++;
    else counts.idle++;
    if (p.problem || p.exit?.state === "failed") counts.problem++;
    if (!p.problem && !proxyVerification(p, verified)?.ip) counts.unverified++;
  }
  return counts;
}

export function matchesProxyFilter(p, filterMode, verified = {}) {
  switch (filterMode) {
    case "in-use": return (p.used_by?.length || 0) > 0;
    case "idle": return (p.used_by?.length || 0) === 0;
    case "problem": return Boolean(p.problem) || p.exit?.state === "failed";
    case "unverified": return !p.problem && !proxyVerification(p, verified)?.ip;
    default: return true;
  }
}

export function filterAndSortProxies(proxies, { query = "", filterMode = "all", sortBy = "default", verified = {}, exitDelays = {} } = {}) {
  const needle = query.trim().toLowerCase();
  const filtered = proxies.filter(p => {
    if (!matchesProxyFilter(p, filterMode, verified)) return false;
    if (!needle) return true;
    const v = proxyVerification(p, verified);
    const haystack = [
      p.name,
      p.port,
      p.node_name,
      routeTextOf(p),
      v?.ip,
      v?.country,
      v?.country_code,
      v?.region,
      v?.city,
      ...(p.used_by || []),
    ].filter(Boolean).join(" ").toLowerCase();
    return haystack.includes(needle);
  });

  if (sortBy === "default") return filtered;
  const sorted = [...filtered];
  sorted.sort((a, b) => {
    switch (sortBy) {
      case "name":
        return String(a.name || "").localeCompare(String(b.name || ""));
      case "port":
        return (a.port || 0) - (b.port || 0);
      case "delay": {
        const ad = exitDelayMs(exitDelays[a.id]);
        const bd = exitDelayMs(exitDelays[b.id]);
        if (ad != null && bd != null) return ad - bd;
        if (ad != null) return -1;
        if (bd != null) return 1;
        return String(a.name || "").localeCompare(String(b.name || ""));
      }
      case "used": {
        const diff = (b.used_by?.length || 0) - (a.used_by?.length || 0);
        return diff !== 0 ? diff : String(a.name || "").localeCompare(String(b.name || ""));
      }
      default:
        return 0;
    }
  });
  return sorted;
}

export function ensureExitKey(p) {
  return `${p.id}:${p.node || ""}:${p.exit?.state || ""}`;
}

// Prioritizes proxies actively bound to instances, skips already attempted
// states, and bounds background ensure-exit probes per load cycle.
export function selectEnsureExitQueue(proxies, attemptedKeys, maxItems = 12) {
  const candidates = [];
  for (const p of proxies) {
    if (p.problem) continue;
    const state = p.exit?.state;
    if (state && state !== "missing" && state !== "stale") continue;
    const key = ensureExitKey(p);
    if (attemptedKeys?.has(key)) continue;
    candidates.push({ proxy: p, key });
  }
  candidates.sort((a, b) => ((b.proxy.used_by?.length || 0) > 0) - ((a.proxy.used_by?.length || 0) > 0));
  return candidates.slice(0, maxItems);
}
