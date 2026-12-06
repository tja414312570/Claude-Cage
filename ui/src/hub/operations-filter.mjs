// Which operations the page may repeat, and how it filters the list. Kept
// apart from the page so both rules can be tested without a browser.

// A clone needs a new name and proxy, and a delete would run again on
// whatever is there now, so neither is offered again.
export const retryableKinds = ["start", "stop", "restart"];
export const retryableStates = ["failed", "cancelled", "interrupted"];

export function canRetry(op) {
  return Boolean(op) && !op.running && Boolean(op.instance_id) &&
    retryableKinds.includes(op.kind) && retryableStates.includes(op.state);
}

export function instanceNames(operations) {
  return [...new Set((operations || []).map(op => op.instance_name).filter(Boolean))];
}

export function filterOperations(operations, state, instance) {
  return (operations || []).filter(op =>
    (!state || op.state === state) && (!instance || op.instance_name === instance));
}
