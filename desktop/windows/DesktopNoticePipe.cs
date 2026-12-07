using System.Buffers.Binary;
using System.IO.Pipes;
using System.Text.Json;

namespace Cage.Windows;

// Windows owns one notification icon in the Hub. A workbench forwards its
// notifications over the existing per-user window pipe; a click goes back to
// the originating window with the same terminal and connection identifiers.
internal sealed record DesktopNotice(string Action, string Title, string Body, string TerminalID, string ConnectionID, string WindowKey)
{
    internal bool Valid =>
        (Action is "show" or "focus") &&
        Title is { Length: > 0 and <= 200 } && Body is { Length: <= 500 } &&
        TerminalID is { Length: 0 or 16 } && TerminalID.All(Uri.IsHexDigit) &&
        ConnectionID is { Length: <= 128 } &&
        WindowKey is { Length: 24 } && WindowKey.All(Uri.IsHexDigit);
}

internal static class DesktopNoticePipe
{
    internal const byte Message = 2;
    private const int MaxBytes = 8192;

    internal static async Task<DesktopNotice?> Read(Stream pipe, CancellationToken token)
    {
        var count = new byte[4];
        await pipe.ReadExactlyAsync(count, token);
        var length = BinaryPrimitives.ReadInt32LittleEndian(count);
        if (length is < 1 or > MaxBytes) return null;
        var payload = new byte[length];
        await pipe.ReadExactlyAsync(payload, token);
        var notice = JsonSerializer.Deserialize<DesktopNotice>(payload);
        return notice?.Valid == true ? notice : null;
    }

    internal static async Task<bool> Send(string windowKey, DesktopNotice notice, CancellationToken token)
    {
        if (!notice.Valid || windowKey.Length != 24 || !windowKey.All(Uri.IsHexDigit)) return false;
        var payload = JsonSerializer.SerializeToUtf8Bytes(notice);
        if (payload.Length > MaxBytes) return false;
        var header = new byte[5];
        header[0] = Message;
        BinaryPrimitives.WriteInt32LittleEndian(header.AsSpan(1), payload.Length);
        using var timeout = CancellationTokenSource.CreateLinkedTokenSource(token);
        timeout.CancelAfter(TimeSpan.FromSeconds(1));
        try
        {
            await using var pipe = new NamedPipeClientStream(".", "Cage-" + windowKey, PipeDirection.InOut,
                PipeOptions.Asynchronous | PipeOptions.CurrentUserOnly);
            await pipe.ConnectAsync(timeout.Token);
            await pipe.WriteAsync(header, timeout.Token);
            await pipe.WriteAsync(payload, timeout.Token);
            var reply = new byte[1];
            return await pipe.ReadAsync(reply, timeout.Token) == 1 && reply[0] == 1;
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException or OperationCanceledException)
        {
            return false;
        }
    }
}
