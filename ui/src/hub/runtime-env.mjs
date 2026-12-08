// Host runtime environment detection between the native Cage desktop shell
// (WebView2 on Windows, WKWebView on macOS) and an external web browser.

export function nativeBridge() {
  if (typeof window === "undefined") return null;
  return window.cageNativeBridge || window.webkit?.messageHandlers?.cage || null;
}

export function isDesktopHost() {
  if (typeof window === "undefined") return false;
  return Boolean(nativeBridge() || window.chrome?.webview?.postMessage);
}

export function hostClientMode() {
  return isDesktopHost() ? "desktop" : "browser";
}
