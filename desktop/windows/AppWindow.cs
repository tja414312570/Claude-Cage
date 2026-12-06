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
    private Uri start;
    private bool forceClose;

    private AppWindow(string key, CoreWebView2Environment environment, Uri start, int port, string title, Size size, Icon? icon, Color background)
    {
        this.key = key;
        this.start = start;
        Text = title;
        Icon = icon;
        ShowInTaskbar = true;
        StartPosition = FormStartPosition.CenterScreen;
        AutoScaleMode = AutoScaleMode.Dpi;
        ClientSize = LogicalToDeviceUnits(size);
        MinimumSize = LogicalToDeviceUnits(new Size(320, 240));
        web.DefaultBackgroundColor = background;
        Controls.Add(web);
        FormClosed += (_, _) => open.Remove(this.key);
        // The native close button asks the page first: a live run can be kept
        // in the background or ended, and the page then closes the window
        // itself. A page without the hook closes normally.
        FormClosing += async (_, e) =>
        {
            if (forceClose || web.CoreWebView2 == null) return;
            e.Cancel = true;
            try
            {
                var handled = await web.CoreWebView2.ExecuteScriptAsync("!!(window.__cageCloseRequested && window.__cageCloseRequested())");
                if (handled != "true") { forceClose = true; Close(); }
            }
            catch { forceClose = true; Close(); }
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
                core.Navigate(this.start.AbsoluteUri);
            }
            catch (Exception error)
            {
                MessageBox.Show(this, InterfaceLanguage.Format("无法初始化工作台：{0}", error.Message), Text, MessageBoxButtons.OK, MessageBoxIcon.Warning);
                Close();
            }
        };
    }

    // Show opens the window for key, or brings forward the one already open.
    public static object Show(string key, CoreWebView2Environment environment, int port, string path, string title, int width, int height, bool topmost, Icon? icon, Color background)
    {
        if (open.TryGetValue(key, out var existing) && !existing.IsDisposed)
        {
            if (existing.WindowState == FormWindowState.Minimized) existing.WindowState = FormWindowState.Normal;
            existing.TopMost = topmost;
            existing.Activate();
            existing.Follow(path, port);
            return new { opened = false, focused = true, topmost };
        }
        var start = new Uri($"http://localhost:{port}{path}");
        if (!UpdatePolicy.IsWorkbench(start.AbsoluteUri, port)) throw new InvalidDataException("窗口地址无效");
        var size = new Size(Math.Clamp(width, 320, 1600), Math.Clamp(height, 240, 1200));
        var window = new AppWindow(key, environment, start, port, title, size, icon, background) { TopMost = topmost };
        open[key] = window;
        window.Show();
        return new { opened = true, focused = true, topmost };
    }

    // Follow shows a different page in the window already open for this key.
    // Runs of the same action differ only in the address fragment, which the
    // page's router picks up without a reload.
    private void Follow(string path, int port)
    {
        var target = new Uri($"http://localhost:{port}{path}");
        if (!UpdatePolicy.IsWorkbench(target.AbsoluteUri, port)) return;
        start = target;
        var core = web.CoreWebView2;
        if (core == null || core.Source == target.AbsoluteUri) return;
        core.ExecuteScriptAsync($"location.hash = {JsonSerializer.Serialize(target.Fragment)};");
    }
}