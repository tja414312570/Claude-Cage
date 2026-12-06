// Runs the person sent to the background. The Hub's status bar shows one
// icon per entry, with the run's live state, until the entry is opened again.
const KEY = "cage-app-background";

export function backgroundRuns() {
  try {
    const list = JSON.parse(localStorage.getItem(KEY));
    return Array.isArray(list) ? list : [];
  } catch {
    return [];
  }
}

function save(list) {
  localStorage.setItem(KEY, JSON.stringify(list));
  window.dispatchEvent(new Event("cage-app-background-change"));
}

// entry: { app, action, runId, title, actionTitle, window }
export function addBackgroundRun(entry) {
  save([...backgroundRuns().filter(r => r.runId !== entry.runId), entry]);
}

export function removeBackgroundRun(runId) {
  save(backgroundRuns().filter(r => r.runId !== runId));
}