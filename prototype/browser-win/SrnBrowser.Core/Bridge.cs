using System.Diagnostics;
using System.Net;
using System.Security.Cryptography;
using System.Net.Sockets;

namespace SrnBrowser.Core;

public sealed record BridgeResponse(int Status, string Reason, IReadOnlyList<KeyValuePair<string,string>> Headers,
    Stream Body, string? VerifiedPeer, string? VerifiedName, string? ErrorCode = null) : IDisposable
{
    public (string Title, string Message) ErrorPage => ErrorCode switch
    {
        "name_not_found_chain" => ("Name not found", "The chain has no active registration for this name."),
        "name_no_record" => ("Name not found", "The name is registered, but the directory has no site record for it."),
        "name_lookup_failed" => ("Directory unavailable", "The directory couldn't be reached. Try again."),
        "name_lookup_disabled" => ("Name not found", "This bridge started without name lookup. Use the server ID or enable name lookup."),
        "name_unverified" => ("This name could not be verified", "The bridge could not verify the site record."),
        "site_private_address" => ("This site isn’t reachable from the Internet", "Its address is on a private network."),
        "site_unreachable" => ("This site is unreachable", "A verified connection to the server could not be opened."),
        "site_offline" => ("This site is offline", "The computer hosting it isn’t connected to its relay right now."),
        "relay_busy" => ("The relay is busy", "Too many visitors are using its free web circuits. Try again in a moment."),
        "relay_unsupported" => ("This site’s relay is out of date", "The relay can’t carry free web visits yet."),
        "upstream_error" => ("The site returned an invalid response", "Try again later."),
        "timeout" => ("The request timed out", "Try again later."),
        _ => ("SRN request failed", "The bridge could not complete this request.")
    };

    public void Dispose() => Body.Dispose();
}

public sealed class Bridge : IDisposable
{
    readonly Process process;
    readonly BridgeHandshake handshake;
    readonly PeerPins pins;
    readonly CancellationTokenSource stopped = new();
    readonly object lifetime = new();
    const int ResponseLimit = 64 * 1024 * 1024;
    static long bufferedResponseBytes;
    internal static long BufferedResponseBytes => Interlocked.Read(ref bufferedResponseBytes);
    internal TimeSpan ResponseStreamLifetime { get; set; } = TimeSpan.FromMinutes(2);
    internal static void ReleaseResponseBytes(long length)
    {
        long remaining = Interlocked.Add(ref bufferedResponseBytes, -length);
        Trace.WriteLine($"SRN response bytes reserved = {remaining}");
    }
    bool disposed;
    public int Port { get; }
    public bool IsRunning { get { lock (lifetime) return !disposed && !process.HasExited; } }
    public Task WaitForExitAsync(CancellationToken ct = default) => process.WaitForExitAsync(ct);

    Bridge(Process process, string token, int port, string pinDirectory)
    {
        this.process = process;
        handshake = new BridgeHandshake(token);
        pins = new PeerPins(pinDirectory);
        Port = port;
    }

    public static readonly TimeSpan PageReadyTimeout = TimeSpan.FromSeconds(20);
    internal static readonly TimeSpan StartupHardTimeout = TimeSpan.FromSeconds(90);

    public static Task<Bridge> StartAsync(string srnPath, string seed, string seedId, CancellationToken ct = default,
        string? pinDirectory = null, WalletSettings? walletSettings = null) =>
        StartAsync(srnPath, seed, seedId, ct, pinDirectory, walletSettings, StartupHardTimeout);

    internal static async Task<Bridge> StartAsync(string srnPath, string seed, string seedId, CancellationToken ct,
        string? pinDirectory, WalletSettings? walletSettings, TimeSpan startupTimeout)
    {
        ct.ThrowIfCancellationRequested();
        var info = new ProcessStartInfo(srnPath)
        {
            UseShellExecute = false, CreateNoWindow = true, RedirectStandardInput = true,
            RedirectStandardOutput = true, RedirectStandardError = true,
            StandardInputEncoding = new System.Text.UTF8Encoding(false)
        };
        foreach (var arg in new[] { "proxy", "-listen", "127.0.0.1:0", "-seed", seed, "-seed-id", seedId, "-token-stdin", "-parent-stdin" })
            info.ArgumentList.Add(arg);
        if (walletSettings != null)
            foreach (var arg in new[] { "-wallet-keys", walletSettings.Directory, "-wallet-max", walletSettings.Limit })
                info.ArgumentList.Add(arg);
        string token = Convert.ToHexString(RandomNumberGenerator.GetBytes(32)).ToLowerInvariant();
        info.Environment.Remove("SRN_BRIDGE_TOKEN");
        var process = Process.Start(info) ?? throw new IOException("Could not start the SRN bridge.");
        try
        {
            using var deadline = CancellationTokenSource.CreateLinkedTokenSource(ct);
            deadline.CancelAfter(startupTimeout);
            process.BeginErrorReadLine();
            await process.StandardInput.WriteAsync((token + "\n").AsMemory(), deadline.Token).ConfigureAwait(false);
            await process.StandardInput.FlushAsync(deadline.Token).ConfigureAwait(false);
            string? line = await process.StandardOutput.ReadLineAsync().WaitAsync(deadline.Token).ConfigureAwait(false);
            const string prefix = "SRN browser bridge on http://127.0.0.1:";
            if (line == null || !line.StartsWith(prefix, StringComparison.Ordinal)
                || !int.TryParse(line[prefix.Length..].Split(' ')[0], System.Globalization.NumberStyles.None,
                    System.Globalization.CultureInfo.InvariantCulture, out int port) || port is < 1 or > 65535)
                throw new IOException("SRN bridge exited or returned an invalid ready line.");
            _ = process.StandardOutput.BaseStream.CopyToAsync(Stream.Null);
            return new Bridge(process, token, port, pinDirectory ?? Path.Combine(
                Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "SRN Browser", "PeerKeys"));
        }
        catch
        {
            Stop(process, graceMilliseconds: 0);
            throw;
        }
    }

    static readonly HashSet<string> SafeHeaders = new(StringComparer.OrdinalIgnoreCase)
    {
        "Accept", "Accept-Language", "Content-Type", "Content-Language", "Content-Encoding",
        "Range", "If-Range", "If-None-Match", "If-Modified-Since", "If-Match", "If-Unmodified-Since",
        "Cache-Control", "Pragma"
    };

    public async Task<BridgeResponse> SendAsync(string method, string host, string pathQuery,
        IEnumerable<KeyValuePair<string,string>> headers, byte[]? body, CancellationToken ct = default)
    {
        if (host.IndexOfAny(['/', '?', '#', '@']) >= 0 || !pathQuery.StartsWith('/')
            || pathQuery.Contains('#') || pathQuery.Contains('\\')
            || SrnAddress.ParseSrn("srn://" + host + pathQuery) is not { } parsed)
            throw new ArgumentException("Invalid network SRN address.");
        if (!IsRunning) throw new InvalidOperationException("SRN bridge is stopped.");
        string target = SrnAddress.BridgeHost(parsed.Host);
        if (body?.Length > RequestPolicy.UploadLimit) throw new UploadTooLargeException();
        bool named = !SrnAddress.Raw(target);
        string? expected = named ? pins.Lookup(target) : target;
        if (expected == null && (body != null || method is not ("GET" or "HEAD")))
        {
            // First use of a name with sensitive data: establish the pin without the body.
            var probe = await SendOnceAsync("HEAD", target, "/", [], null, null, ct).ConfigureAwait(false);
            if (probe.VerifiedPeer == null) return probe;
            using (probe)
            {
                pins.Accept(target, probe.VerifiedPeer);
                expected = probe.VerifiedPeer;
            }
        }
        var reply = await SendOnceAsync(method, target, pathQuery, headers, body, expected, ct).ConfigureAwait(false);
        try
        {
            if (named && reply.VerifiedPeer is { } verified)
            {
                if (expected != null && verified != expected) throw new PeerChangedException(target, expected, verified);
                pins.Accept(target, verified);
            }
            return reply;
        }
        catch
        {
            reply.Dispose();
            throw;
        }
    }

    public async Task<string> WalletQueryAsync(string op, string value, CancellationToken ct = default)
    {
        var path = Wallet.Query(op, value) ?? throw new ArgumentException("Invalid address or SRN name.");
        using var reply = await SendOnceAsync("GET", ".srn", path, [], null, null, ct).ConfigureAwait(false);
        return await ReadWalletAsync(reply, ct).ConfigureAwait(false);
    }

    public Task<string> LocalWalletsAsync(CancellationToken ct) => ControlAsync("list", new { }, ct);

    public Task<string> WalletStatusAsync(string id, CancellationToken ct) =>
        BridgeHandshake.IsHex(id, 64) ? ControlAsync("status", new { id }, ct) : throw new ArgumentException("Invalid transaction ID.");

    public Task<string> QuoteAsync(WalletTransfer transfer, CancellationToken ct)
    {
        return ControlAsync("quote", new { from = transfer.From, to = transfer.To, atoms = transfer.Atoms, request_id = transfer.RequestID }, ct);
    }

    public Task<string> ConfirmWalletSendAsync(WalletTransfer.Quote quote, CancellationToken ct) =>
        ControlAsync("send", new { quote.id, confirm = handshake.WalletConfirmation(quote.id) }, ct);

    async Task<string> ControlAsync(string route, object fields, CancellationToken ct)
    {
        using var reply = await SendOnceAsync("POST", ".srn", "/wallet/" + route, [],
            System.Text.Json.JsonSerializer.SerializeToUtf8Bytes(fields), null, ct).ConfigureAwait(false);
        string json = await ReadWalletAsync(reply, ct).ConfigureAwait(false);
        if (reply.Status != 200)
        {
            using var result = System.Text.Json.JsonDocument.Parse(json);
            throw new InvalidOperationException(result.RootElement.GetProperty("error").GetString());
        }
        return json;
    }

    static async Task<string> ReadWalletAsync(BridgeResponse reply, CancellationToken ct)
    {
        if (reply.VerifiedPeer != null || reply.Body.Length > 32768 ||
            !reply.Headers.Any(h => h.Key.Equals("Content-Type", StringComparison.OrdinalIgnoreCase) &&
                h.Value.StartsWith("application/json", StringComparison.OrdinalIgnoreCase)))
            throw new IOException("The chain query is unavailable.");
        using var reader = new StreamReader(reply.Body);
        return await reader.ReadToEndAsync(ct).ConfigureAwait(false);
    }

    async Task<BridgeResponse> SendOnceAsync(string method, string target, string pathQuery,
        IEnumerable<KeyValuePair<string,string>> headers, byte[]? body, string? expected, CancellationToken ct)
    {
        ct.ThrowIfCancellationRequested();
        // Keep /<identity>/../ and percent-encoded paths intact on the loopback hop.
        var uri = new Uri($"http://127.0.0.1:{Port}/{target}{pathQuery}",
            new UriCreationOptions { DangerousDisablePathAndQueryCanonicalization = true });
        using var request = new HttpRequestMessage(new HttpMethod(method), uri);
        if (expected != null) request.Headers.Add("Srn-Expect-Peer", expected);
        if (body != null) request.Content = new ByteArrayContent(body);
        foreach (var (key, value) in headers)
        {
            if (!SafeHeaders.Contains(key) || value.Any(char.IsControl)) continue;
            if (key.StartsWith("Content-", StringComparison.OrdinalIgnoreCase))
                request.Content?.Headers.Add(key, value);
            else request.Headers.Add(key, value);
        }

        using var deadline = CancellationTokenSource.CreateLinkedTokenSource(ct, stopped.Token);
        deadline.CancelAfter(TimeSpan.FromSeconds(100));
        ct = deadline.Token;
        using var socket = new TcpClient(AddressFamily.InterNetwork);
        await socket.ConnectAsync(IPAddress.Loopback, Port, ct).ConfigureAwait(false);
        var stream = socket.GetStream();
        string transcript = await handshake.AuthenticateAsync(stream, ct).ConfigureAwait(false);
        // HTTP may use this authenticated socket exactly once, even if the child exits mid-upload.
        int used = 0;
        using var client = new HttpClient(new SocketsHttpHandler
        {
            UseCookies = false, AllowAutoRedirect = false, UseProxy = false,
            MaxResponseDrainSize = 0,
            ConnectCallback = (_, _) => Interlocked.Exchange(ref used, 1) == 0
                ? ValueTask.FromResult<Stream>(stream)
                : throw new IOException("SRN request cannot be replayed.")
        });
        using var response = await client.SendAsync(request, HttpCompletionOption.ResponseHeadersRead, ct).ConfigureAwait(false);
        return await VerifyResponseAsync(response, method, target, transcript, ct).ConfigureAwait(false);
    }

    async Task<BridgeResponse> VerifyResponseAsync(HttpResponseMessage response, string method, string target,
        string transcript, CancellationToken ct)
    {
        string? Field(string key)
        {
            if (!response.Headers.TryGetValues(key, out var values)) return null;
            return values.ToArray() is [var value] ? value : throw new IOException("Duplicate SRN proof header.");
        }
        string? peer = Field("Srn-Verified-Peer");
        string? name = Field("Srn-Verified-Name");
        string? digest = Field("Srn-Bridge-Digest");
        int status = (int)response.StatusCode;
        bool local = peer == null && name == null;
        if (!BridgeHandshake.IsHex(digest, 64)
            || !handshake.Verify(transcript, status, peer ?? "", name, digest!, Field("Srn-Bridge-Proof"))
            || (!local && (peer == null || !SrnAddress.Raw(peer) ||
                (SrnAddress.Raw(target) ? peer != target || name != null : name != target))))
            throw new IOException("The SRN response identity or proof could not be verified.");

        string? errorCode = local && status >= 400 ? Field("Srn-Error") : null;
        long length = method == "HEAD" || status is 204 or 304 ? 0 : response.Content.Headers.ContentLength ?? -1;
        if (length is < 0 or > ResponseLimit || response.Headers.TransferEncoding.Count != 0)
            throw new IOException("Invalid or oversized SRN response length.");
        var resultHeaders = new List<KeyValuePair<string,string>>();
        foreach (var header in response.Headers.Concat(response.Content.Headers))
        {
            if (header.Key.StartsWith("Srn-", StringComparison.OrdinalIgnoreCase)
                || header.Key.Equals("Transfer-Encoding", StringComparison.OrdinalIgnoreCase)
                || header.Key.Equals("Refresh", StringComparison.OrdinalIgnoreCase)
                || header.Key.Equals("Connection", StringComparison.OrdinalIgnoreCase)) continue;
            foreach (var value in header.Value) resultHeaders.Add(new(header.Key, value));
        }
        long reserved = Interlocked.Add(ref bufferedResponseBytes, length);
        try
        {
            if (reserved > 2L * ResponseLimit) throw new IOException("The SRN response buffer budget is full.");
            var payload = new byte[(int)length];
            var content = await response.Content.ReadAsStreamAsync(ct).ConfigureAwait(false);
            await content.ReadExactlyAsync(payload, ct).ConfigureAwait(false);
            if (!CryptographicOperations.FixedTimeEquals(SHA256.HashData(payload), Convert.FromHexString(digest!)))
                throw new IOException("The SRN response body failed verification.");
            Stream stream = length == 0 ? Stream.Null : new VerifiedResponseStream(payload, ResponseStreamLifetime);
            length = 0; // The stream now owns the reservation.
            return new(status, response.ReasonPhrase ?? "", resultHeaders, stream, peer, name, errorCode);
        }
        catch
        {
            if (length != 0) ReleaseResponseBytes(length);
            throw;
        }
    }

    static void Stop(Process process, int graceMilliseconds = 2000)
    {
        try
        {
            process.StandardInput.Close();
            if (!process.WaitForExit(graceMilliseconds))
            {
                try { process.Kill(); }
                catch (InvalidOperationException) when (process.HasExited) { }
                process.WaitForExit();
            }
        }
        finally { process.Dispose(); }
    }

    public void RequestRestart()
    {
        lock (lifetime) if (!disposed && !process.HasExited) process.StandardInput.Close();
    }

    public void Dispose()
    {
        lock (lifetime)
        {
            if (disposed) return;
            disposed = true;
        }
        stopped.Cancel();
        Stop(process);
    }
}
