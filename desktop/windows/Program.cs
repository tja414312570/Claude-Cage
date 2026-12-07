using System.IO.Pipes;
using System.Security.Cryptography;
using System.Security.Principal;
using System.Text;
using System.Text.Json;
using System.Runtime.InteropServices;

namespace Cage.Windows;

internal static class Program
{
    private const byte RestoreBrowserMessage = 3;
    public static string? SmokeOutput { get; private set; }
    [STAThread]
    private static int Main(string[] args)
    {
        if (args is ["--install-update"]) return UpdateInstaller.Run().GetAwaiter().GetResult();
        if (args is ["--cli-update"])
        {
            try
            {
                var profileKey = InstanceKey();
                using var cliMutex = new Mutex(true, @"Local\Cage-" + profileKey, out bool ownsDesktop);
                return CliUpdatePipe.Start(profileKey, ownsDesktop).GetAwaiter().GetResult();
            }
            catch (Exception error) { return CliUpdate.Failure(Console.OpenStandardOutput(), error.Message).GetAwaiter().GetResult(); }
        }
        if (args is ["--hub"])
        {
            if (!Backend.ClientOnly)
            {
                var root = Environment.GetEnvironmentVariable("CLAUDE_CAGE_INSTANCES");
                if (string.IsNullOrWhiteSpace(root))
                    root = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.UserProfile), ".claude-cage");
                Environment.SetEnvironmentVariable("CLAUDE_CAGE_CONFIG", Path.Combine(root, "config.json"));
                Environment.SetEnvironmentVariable("CAGE_DESKTOP_HUB", "1");
                Environment.SetEnvironmentVariable("CAGE_SETTINGS_INSTANCE", null);
                Environment.SetEnvironmentVariable("CAGE_INSTANCE_NAME", null);
            }
        }
        else if (args is ["--smoke-test", var output] && Path.IsPathFullyQualified(output))
        {
            SmokeOutput = output;
            if (File.Exists(output)) File.Delete(output);
        }
        else if (args.Length != 0) return 2;
        // The installed shortcuts and update relaunch both run Cage.exe with
        // no arguments. Keep explicit instance, client-only and smoke modes.
        if (SmokeOutput == null && !Backend.ClientOnly &&
            string.IsNullOrEmpty(Environment.GetEnvironmentVariable("CAGE_DESKTOP_HUB")) &&
            string.IsNullOrEmpty(Environment.GetEnvironmentVariable("CAGE_INSTANCE_NAME")) &&
            string.IsNullOrEmpty(Environment.GetEnvironmentVariable("CLAUDE_CAGE_CONFIG")))
            Environment.SetEnvironmentVariable("CAGE_DESKTOP_HUB", "1");
        // Exit before starting anything from this folder, including the backend
        // that supplies translations: a dialog would also keep this image busy.
        // The update helper opens the installed version when it finishes.
        if (UpdateInstaller.InstallationInProgress(AppContext.BaseDirectory.TrimEnd(Path.DirectorySeparatorChar),
                Guid.TryParse(Environment.GetEnvironmentVariable("CAGE_UPDATE_CONFIRMATION"), out _)))
            return SmokeOutput == null ? 0 : 3;
        AppDomain.CurrentDomain.UnhandledException += (_, e) => Backend.Report(e.ExceptionObject is Exception error ? error.ToString() : "Unhandled native exception").GetAwaiter().GetResult();
        Application.ThreadException += (_, e) => {
            Backend.Report(e.Exception.ToString()).GetAwaiter().GetResult();
            using var dialog = new ThreadExceptionDialog(e.Exception);
            if (dialog.ShowDialog() == DialogResult.Abort) Application.Exit();
        };
        TaskScheduler.UnobservedTaskException += (_, e) => _ = Backend.Report(e.Exception.ToString());
        ApplicationConfiguration.Initialize();
        InterfaceLanguage.Refresh().GetAwaiter().GetResult();
        var architecture = RuntimeInformation.OSArchitecture;
        var minimumBuild = architecture switch
        {
            Architecture.X64 => 19045,
            Architecture.Arm64 => 26100,
            _ => int.MaxValue,
        };
        if (RuntimeInformation.ProcessArchitecture != architecture || Environment.OSVersion.Version.Build < minimumBuild)
        {
            if (SmokeOutput == null)
                MessageBox.Show(InterfaceLanguage.Text("Cage 需要匹配的原生 Windows 架构。x64 需要 Windows 10 22H2 或更高版本，ARM64 需要 Windows 11 24H2 或更高版本。"), "Cage");
            return 1;
        }
        var key = InstanceKey();
        var openBrowser = Environment.GetEnvironmentVariable("CAGE_INSTANCE_VIEW") == "browser" &&
            !string.IsNullOrEmpty(Environment.GetEnvironmentVariable("CAGE_INSTANCE_NAME")) &&
            Environment.GetEnvironmentVariable("CAGE_DESKTOP_HUB") != "1" && !Backend.ClientOnly;
        using var mutex = new Mutex(true, @"Local\Cage-" + key, out var owner);
        if (!owner)
        {
            if (SmokeOutput != null) return 3;
            try
            {
                using var client = new NamedPipeClientStream(".", "Cage-" + key, PipeDirection.Out, PipeOptions.CurrentUserOnly);
                client.Connect(3000); client.WriteByte(openBrowser ? RestoreBrowserMessage : (byte)1);
            }
            // CurrentUserOnly rejects a pipe whose owner is the other elevation's
            // default owner (the user or Administrators) with UnauthorizedAccessException.
            catch (Exception error) when (error is IOException or UnauthorizedAccessException)
            {
                MessageBox.Show(InterfaceLanguage.Text("Cage 已在运行，但窗口暂时无法唤起。请从任务栏打开 Cage。"), "Cage");
            }
            catch (TimeoutException) { MessageBox.Show(InterfaceLanguage.Text("Cage 正在启动，请稍候。"), "Cage"); }
            return 0;
        }
        using var form = new MainWindow(openBrowser);
        using var cancellation = new CancellationTokenSource();
        _ = Task.Run(async () =>
        {
            while (!cancellation.IsCancellationRequested)
            {
                try
                {
                    await using var pipe = new NamedPipeServerStream("Cage-" + key, PipeDirection.InOut, 1,
                        PipeTransmissionMode.Byte, PipeOptions.Asynchronous | PipeOptions.CurrentUserOnly);
                    await pipe.WaitForConnectionAsync(cancellation.Token);
                    using var messageTimeout = CancellationTokenSource.CreateLinkedTokenSource(cancellation.Token);
                    messageTimeout.CancelAfter(TimeSpan.FromSeconds(2));
                    var data = new byte[1];
                    if (await pipe.ReadAsync(data, messageTimeout.Token) != 1) continue;
                    if (data[0] == 1 && form.IsHandleCreated)
                        form.BeginInvoke(form.RestoreWindow);
                    else if (data[0] == RestoreBrowserMessage && form.IsHandleCreated)
                        form.BeginInvoke(form.RestoreBrowserWindow);
                    else if (data[0] == DesktopNoticePipe.Message)
                    {
                        var notice = await DesktopNoticePipe.Read(pipe, messageTimeout.Token);
                        var accepted = notice != null && form.QueueDesktopNotice(notice);
                        await pipe.WriteAsync(new byte[] { accepted ? (byte)1 : (byte)0 }, messageTimeout.Token);
                    }
                }
                catch (OperationCanceledException) when (cancellation.IsCancellationRequested) { break; }
                catch (Exception error) when (error is IOException or JsonException or InvalidOperationException or OperationCanceledException) { }
            }
        });
        // The wake pipe remains available while a terminal downloads an update.
        form.Shown += (_, _) => _ = Task.Run(() => CliUpdatePipe.Serve(key, form.RunCLIUpdate, cancellation.Token));
        Application.Run(form); cancellation.Cancel();
        if (SmokeOutput == null) return 0;
        try
        {
            using var report = JsonDocument.Parse(File.ReadAllText(SmokeOutput));
            return report.RootElement.TryGetProperty("success", out var success) && success.ValueKind == JsonValueKind.True ? 0 : 1;
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException or JsonException) { return 1; }
    }

    private static string InstanceKey() => WindowKey(Backend.Root);

    internal static string WindowKey(string root)
    {
        var sid = WindowsIdentity.GetCurrent().User?.Value ?? Environment.UserName;
        return Convert.ToHexString(SHA256.HashData(Encoding.UTF8.GetBytes(sid + "\0" + Path.GetFullPath(root).TrimEnd(Path.DirectorySeparatorChar).ToUpperInvariant())))[..24];
    }
}
