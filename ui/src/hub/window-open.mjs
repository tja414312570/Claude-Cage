// New-tab helpers for browser mode. Avoids "popup,..." features so browsers open
// a regular tab instead of a standalone popup window, and reserves the tab before
// async URL resolution without passing "noopener" (which returns null on window.open).

export function openUrlInNewTab(url) {
  if (!url) return { opened: false, blocked: false, url: "" };
  const tab = window.open(url, "_blank");
  if (tab) {
    try {
      tab.opener = null;
    } catch {
      /* Ignore cross-origin opener assignment failure. */
    }
    tab.focus?.();
    return { opened: true, blocked: false, url };
  }
  return { opened: false, blocked: true, url };
}

export function openLinkInNewTab(url) {
  if (!url) return { opened: false, blocked: false, url: "" };
  const link = document.createElement("a");
  link.href = url;
  link.target = "_blank";
  link.rel = "noopener noreferrer";
  link.style.display = "none";
  document.body.appendChild(link);
  try {
    link.click();
  } finally {
    link.remove();
  }
  return { opened: true, blocked: false, url };
}

export async function openAsyncUrlInNewTab(resolveUrl) {
  // Reserve the tab synchronously inside the click gesture before awaiting.
  const tab = window.open("", "_blank");
  let url = "";
  try {
    url = await resolveUrl();
  } catch (error) {
    if (tab && !tab.closed) {
      try {
        tab.close();
      } catch {
        /* Ignore close errors on canceled reservation. */
      }
    }
    throw error;
  }
  if (!url) {
    if (tab && !tab.closed) {
      try {
        tab.close();
      } catch {
        /* Ignore close errors when no URL was returned. */
      }
    }
    return { opened: false, blocked: false, url: "" };
  }
  if (tab && !tab.closed) {
    try {
      tab.opener = null;
    } catch {
      /* Ignore opener cleanup errors. */
    }
    try {
      tab.location.replace(url);
    } catch {
      tab.location.href = url;
    }
    tab.focus?.();
    return { opened: true, blocked: false, url };
  }
  return openUrlInNewTab(url);
}
