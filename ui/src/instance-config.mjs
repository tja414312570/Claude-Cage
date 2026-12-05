export const cloneInstanceConfig = value => JSON.parse(JSON.stringify(value));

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
