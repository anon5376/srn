namespace SrnBrowser.Core;

public sealed class UploadTooLargeException() : IOException("Uploads are limited to 16 MiB.");

public static class RequestPolicy
{
    public static bool CrossesNetwork(bool srnTab, string url) =>
        (SrnAddress.IsSrn(url) || url.StartsWith("http://", StringComparison.OrdinalIgnoreCase) ||
         url.StartsWith("https://", StringComparison.OrdinalIgnoreCase)) && srnTab != SrnAddress.IsSrn(url);

    public static bool CanOfferCrossing(bool userGesture, bool redirected) => userGesture && !redirected;

    public const int UploadLimit = 16 * 1024 * 1024;
    static readonly SemaphoreSlim UploadSlots = new(2);

    public static async Task<T> WithUploadAsync<T>(Stream? content, Func<byte[]?, Task<T>> send, CancellationToken ct)
    {
        if (content == null) return await send(null);
        await UploadSlots.WaitAsync(ct);
        try { return await send(await ReadUploadAsync(content, ct)); }
        finally { UploadSlots.Release(); }
    }

    public static async Task<byte[]> ReadUploadAsync(Stream content, CancellationToken ct)
    {
        using var buffer = new MemoryStream();
        var block = new byte[64 * 1024];
        int read;
        while ((read = await content.ReadAsync(block.AsMemory(0, (int)Math.Min(block.Length, UploadLimit - buffer.Length + 1)), ct)) != 0)
        {
            if (buffer.Length + read > UploadLimit) throw new UploadTooLargeException();
            buffer.Write(block, 0, read);
        }
        return buffer.ToArray();
    }

    // Validate the raw authority before System.Uri can normalize an empty port or userinfo.
    public static (string? Internal, string? External) Redirect(string source, string location)
    {
        if (string.IsNullOrWhiteSpace(location) || location.Contains('\\') || location.Any(char.IsControl))
            return default;
        location = location.Trim();
        var absolute = location.StartsWith("//") ? "srn:" + location : location;
        if (SrnAddress.IsSrn(absolute) && SrnAddress.ParseSrn(absolute) == null && !SrnAddress.IsLocalPage(absolute))
            return default;
        if (!Uri.TryCreate(new Uri(source), location, out var uri)) return default;
        if (Wallet.IsPage(uri.AbsoluteUri) && !Wallet.IsPage(source)) return default;
        if (uri.Scheme is "http" or "https" && uri.Host.Length != 0) return (null, uri.AbsoluteUri);
        return SrnAddress.ParseSrn(uri.AbsoluteUri) != null || SrnAddress.IsLocalPage(uri.AbsoluteUri)
            ? (uri.AbsoluteUri, null) : default;
    }
}
