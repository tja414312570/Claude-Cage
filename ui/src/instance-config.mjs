export const cloneInstanceConfig = value => JSON.parse(JSON.stringify(value));

export function initialInstanceSidebarCollapsed(instanceFeatures, savedPreference) {
  return instanceFeatures?.preset === "browser" || savedPreference === true;
}

// Wait for the guest's first snapshot before deciding whether to create a
// tab. A restored browser settings page is not a guest browser surface.
export function browserStartupTarget(snapshot, selectedID, fromPreview = false) {
  if (!Array.isArray(snapshot.tabs)) return null;
  const pages = snapshot.tabs.filter(tab => tab.kind !== "browser-settings");
  const preferred = fromPreview ? [snapshot.active, selectedID] : [selectedID, snapshot.active];
  for (const id of preferred) {
    if (pages.some(tab => tab.id === id)) return { id };
  }
  return { id: pages[0]?.id };
}

export function presetFeatures(preset, current) {
  const next = cloneInstanceConfig(current);
  next.preset = preset;
  if (preset === "workbench") {
    next.browser = { restore_tabs: true, renderer_limit: 0 };
    next.services = { audio: true, unattended_upgrades: true, extra_ttys: true, display_governor: true };
  } else if (preset === "browser") {
    next.browser = { restore_tabs: true, renderer_limit: 4 };
    next.services = { audio: false, unattended_upgrades: false, extra_ttys: false, display_governor: true };
  }
  return next;
}

export function estimateFeatures(features) {
  let gib = 0.92;
  if (features.services.audio) gib += 0.02;
  if (features.services.unattended_upgrades) gib += 0.02;
  if (features.services.extra_ttys) gib += 0.01;
  if (features.services.display_governor) gib += 0.02;
  if (features.browser.restore_tabs) gib += 0.12;
  return gib;
}
