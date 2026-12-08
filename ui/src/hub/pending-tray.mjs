const EVENT_NAME = "cage-hub-pending-tray-change";

/** @type {Map<string, { id: string, kind: "browser_action" | "authz", key: string, title: string, label: string }>} */
const minimized = new Map();

function emit() {
  if (typeof window !== "undefined" && typeof window.dispatchEvent === "function") {
    window.dispatchEvent(new CustomEvent(EVENT_NAME));
  }
}

export function pendingTrayEventName() {
  return EVENT_NAME;
}

export function entryId(kind, key) {
  return `${kind}:${key}`;
}

export function isModalMinimized(kind, key) {
  return Boolean(key) && minimized.has(entryId(kind, key));
}

export function minimizeModal(kind, key, title, label = "") {
  if (!kind || !key) return;
  const id = entryId(kind, key);
  minimized.set(id, {
    id,
    kind,
    key,
    title: String(title || ""),
    label: String(label || title || ""),
  });
  emit();
}

export function restoreModal(kind, key) {
  if (!kind || !key) return;
  if (minimized.delete(entryId(kind, key))) emit();
}

export function syncMinimizedKeys(kind, activeKeys) {
  const active = new Set((activeKeys || []).filter(Boolean));
  let changed = false;
  for (const [id, entry] of minimized.entries()) {
    if (entry.kind === kind && !active.has(entry.key)) {
      minimized.delete(id);
      changed = true;
    }
  }
  if (changed) emit();
}

export function listMinimizedModals() {
  return [...minimized.values()];
}

export function clearPendingTray() {
  if (minimized.size === 0) return;
  minimized.clear();
  emit();
}
