using System.Text.Json;
using Microsoft.Web.WebView2.Core;
using Microsoft.Web.WebView2.WinForms;
namespace Cage.Windows;

// AppWindow is a small, independent window that shows one page of global
// management, such as a Hub application's console. It has its own taskbar
// entry and stays open while the main window is minimized. It shares the main
// window's WebView2 environment, and so its session, and only ever loads the
// same local workbench origin.
internal sealed class AppWindow : Form
{
    private static readonly Dictionary<string, AppWindow> open = new(StringComparer.Ordinal);
    private readonly WebView2 web = new() { Dock = DockStyle.Fill };
    private readonly string key;
    private readonly CustomTitleBar titleBar;
    private readonly Icon? fallbackIcon;
    private WindowChrome chrome;
    private Icon? ownedWindowIcon;
    private Uri start;
    private bool forceClose;

    private AppWindow(string key, CoreWebView2Environment environment, Uri start, int port, string title, Size size, bool canPin, string? iconData, Icon? fallbackIcon, WindowChrome chrome)
    {
        this.key = key;
        this.start = start;
        this.fallbackIcon = fallbackIcon;
        this.chrome = chrome;
        Text = title;
        var (iconBmp, winIcon) = CustomWindowFrame.DecodePngIcon(iconData);
        ownedWindowIcon = winIcon;
        Icon = winIcon ?? fallbackIcon;
        ShowInTaskbar = true;
        StartPosition = FormStartPosition.CenterScreen;
        AutoScaleMode = AutoScaleMode.Dpi; AutoScaleDimensions = new SizeF(96, 96);
        BackColor = chrome.Background;
        ClientSize = LogicalToDeviceUnits(new Size(size.Width, size.Height + 34));
        MinimumSize = LogicalToDeviceUnits(new Size(320, 274));
        web.DefaultBackgroundColor = chrome.Background;
        titleBar = new CustomTitleBar(this, chrome, canPin, iconBmp);
        Controls.Add(web);
        Controls.Add(titleBar);
        titleBar.SendToBack();
        web.BringToFront();
        FormClosed += (_, _) =>
        {
            open.Remove(this.key);
            ownedWindowIcon?.Dispose();
            ownedWindowIcon = null;
        };
        // The native close button asks the page first: a live run can be kept
        // in the background or ended, and the page then closes the window
        // itself. A page without the hook closes normally.
        FormClosing += async (_, e) =>
        {
            if (forceClose || web.CoreWebView2 == null) return;
            e.Cancel = true;
            try
            {
                var handled = await web.CoreWebView2.ExecuteScriptAsync("!!(window.__cageDispatchCloseRequested ? window.__cageDispatchCloseRequested() : (window.__cageCloseRequested && window.__cageCloseRequested()))");
                if (handled != "true" && !IsDisposed) { forceClose = true; Close(); }
            }
            catch { if (!IsDisposed) { forceClose = true; Close(); } }
        };
        Load += async (_, _) =>
        {
            try
            {
                await web.EnsureCoreWebView2Async(environment);
                var core = web.CoreWebView2;
                core.Settings.AreDevToolsEnabled = false; core.Settings.AreDefaultContextMenusEnabled = false;
                core.Settings.IsStatusBarEnabled = false; core.Settings.IsZoomControlEnabled = false;
                core.Settings.IsPinchZoomEnabled = false; core.Settings.IsSwipeNavigationEnabled = false;
                core.Settings.AreBrowserAcceleratorKeysEnabled = false;
                core.Settings.IsPasswordAutosaveEnabled = false; core.Settings.IsGeneralAutofillEnabled = false;
                core.NavigationStarting += (_, e) => { if (!UpdatePolicy.IsWorkbench(e.Uri, port)) e.Cancel = true; };
                core.NewWindowRequested += (_, e) => e.Handled = true;
                core.DownloadStarting += (_, e) => e.Cancel = true;
                core.PermissionRequested += (_, e) => e.State = CoreWebView2PermissionState.Deny;
                core.WindowCloseRequested += (_, _) => BeginInvoke(Close);
                core.WebMessageReceived += (_, e) =>
                {
                    try
                    {
                        using var message = JsonDocument.Parse(e.WebMessageAsJson);
                        if (message.RootElement.ValueKind == JsonValueKind.Object &&
                            message.RootElement.TryGetProperty("action", out var action) &&
                            action.GetString() == "closeAppWindow")
                        {
                            forceClose = true;
                            BeginInvoke(Close);
                        }
                    }
                    catch (JsonException) { }
                };
                core.DocumentTitleChanged += (_, _) =>
                {
                    var t = core.DocumentTitle;
                    if (!string.IsNullOrWhiteSpace(t) && !t.StartsWith("http", StringComparison.OrdinalIgnoreCase)) Text = t.Length > 120 ? t[..120] : t;
                };
                await core.AddScriptToExecuteOnDocumentCreatedAsync(AppBridgeScript);
                core.Navigate(this.start.AbsoluteUri);
            }
            catch (Exception error)
            {
                MessageBox.Show(this, InterfaceLanguage.Format("无法初始化工作台：{0}", error.Message), Text, MessageBoxButtons.OK, MessageBoxIcon.Warning);
                Close();
            }
        };
    }

    protected override void OnHandleCreated(EventArgs e)
    {
        base.OnHandleCreated(e);
        CustomWindowFrame.ApplyFrame(Handle, chrome);
    }

    protected override void WndProc(ref Message m)
    {
        if (CustomWindowFrame.HandleWndProc(this, ref m, (ref Message msg) => base.WndProc(ref msg)))
            return;
        base.WndProc(ref m);
    }

    private void UpdatePresentation(bool canPin, string? iconData, WindowChrome nextChrome)
    {
        chrome = nextChrome;
        BackColor = chrome.Background;
        titleBar.ApplyChrome(chrome);
        if (IsHandleCreated) CustomWindowFrame.ApplyFrame(Handle, chrome);
        titleBar.SetCanPin(canPin);
        var (bmp, winIcon) = CustomWindowFrame.DecodePngIcon(iconData);
        if (winIcon != null)
        {
            var prev = ownedWindowIcon;
            ownedWindowIcon = winIcon;
            Icon = winIcon;
            prev?.Dispose();
            titleBar.SetIconBitmap(bmp);
        }
        else if (bmp != null)
        {
            titleBar.SetIconBitmap(bmp);
        }
        else if (ownedWindowIcon == null)
        {
            Icon = fallbackIcon;
            titleBar.SetIconBitmap(null);
        }
    }

    // Show opens the window for key, or brings forward the one already open.
    // TopMost is strictly user-controlled via the native title-bar Pin button.
    public static object Show(string key, CoreWebView2Environment environment, int port, string path, string title, int width, int height, bool canPin, string? iconData, Icon? fallbackIcon, WindowChrome chrome)
    {
        if (open.TryGetValue(key, out var existing) && !existing.IsDisposed)
        {
            if (existing.WindowState == FormWindowState.Minimized) existing.WindowState = FormWindowState.Normal;
            existing.UpdatePresentation(canPin, iconData, chrome);
            existing.Activate();
            existing.Follow(path, port);
            return new { opened = false, focused = true, topmost = existing.TopMost };
        }
        var start = new Uri($"http://localhost:{port}{path}");
        if (!UpdatePolicy.IsWorkbench(start.AbsoluteUri, port)) throw new InvalidDataException("窗口地址无效");
        var size = new Size(Math.Clamp(width, 320, 1600), Math.Clamp(height, 240, 1200));
        var window = new AppWindow(key, environment, start, port, title, size, canPin, iconData, fallbackIcon, chrome);
        open[key] = window;
        window.Show();
        return new { opened = true, focused = true, topmost = window.TopMost };
    }

    // Follow shows a different page in the window already open for this key.
    // Runs of the same action differ only in the address fragment, which the
    // page's router picks up without a reload; switching to or from a standalone
    // app page (e.g. /api/apps/pages/... vs /#app-window/...) must navigate.
    private void Follow(string path, int port)
    {
        var target = new Uri($"http://localhost:{port}{path}");
        if (!UpdatePolicy.IsWorkbench(target.AbsoluteUri, port)) return;
        start = target;
        var core = web.CoreWebView2;
        if (core == null || core.Source == target.AbsoluteUri) return;
        if (Uri.TryCreate(core.Source, UriKind.Absolute, out var current) &&
            string.Equals(current.AbsolutePath, target.AbsolutePath, StringComparison.Ordinal) &&
            string.Equals(current.Query, target.Query, StringComparison.Ordinal) &&
            !string.IsNullOrEmpty(target.Fragment))
        {
            core.ExecuteScriptAsync($"location.hash = {JsonSerializer.Serialize(target.Fragment)};");
            return;
        }
        core.Navigate(target.AbsoluteUri);
    }

    private const string AppBridgeScript = """
        (() => {
          if (window !== window.top || location.protocol !== 'http:' || location.hostname !== 'localhost') return;
          const handlers = new Set();
          window.cageApp = Object.freeze({
            onCloseRequested(handler) {
              if (typeof handler !== 'function') return () => {};
              handlers.add(handler);
              return () => handlers.delete(handler);
            },
            close() {
              chrome.webview.postMessage({ action: 'closeAppWindow' });
            },
          });
          window.__cageDispatchCloseRequested = () => {
            let canceled = false;
            const event = new CustomEvent('cage:close-requested', { cancelable: true });
            if (!window.dispatchEvent(event)) canceled = true;
            for (const handler of [...handlers]) {
              try {
                const res = handler(event);
                if (res === true || event.defaultPrevented) canceled = true;
              } catch {}
            }
            if (typeof window.__cageCloseRequested === 'function') {
              try { if (window.__cageCloseRequested(event)) canceled = true; } catch {}
            }
            return canceled;
          };
        })();
        """;
}