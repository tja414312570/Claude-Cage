// baseSetupVisible decides whether first-run base setup replaces the normal
// Hub. A legacy environment has has_environment=true; the user can still
// enter setup explicitly from the instances callout (force=true).
export function baseSetupVisible(hub, later, force) {
  return Boolean(hub && !hub.base_ready && (force || !hub.has_environment) && !later);
}
