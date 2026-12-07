using System.Net;
using System.Net.Sockets;
using System.Security.Cryptography;
using System.Text;
using System.Text.Json;

internal static class FixtureBridge
{
    static byte[] Mac(byte[] key, string message) => HMACSHA256.HashData(key, Encoding.ASCII.GetBytes(message));
    static string Hex(byte[] bytes) => Convert.ToHexString(bytes).ToLowerInvariant();

    public static async Task ServeAsync(string[] args)
    {
        const string id = "xgykkvgo7dmno745ivmiqyeehobku6umgosxrqlp3bgulpbm735a";
        const string other = "fmmh6wc6om52rpk57nansdzed5w2ovsx62vg225kutmnpfs6a7oa";
        string mode = args[Array.IndexOf(args, "-seed") + 1];
        string evidence = args[Array.IndexOf(args, "-seed-id") + 1];
        if (!args.Contains("-token-stdin") || Environment.GetEnvironmentVariable("SRN_BRIDGE_TOKEN") != null)
            throw new Exception("Token must arrive only through stdin");
        string token = (await Console.In.ReadLineAsync())!;
        if (token.Length != 64 || !token.All(char.IsAsciiHexDigit)) throw new Exception("Bad launch token");
        if (mode == "stall")
        {
            await File.WriteAllTextAsync(evidence + ".tmp", Environment.ProcessId.ToString());
            File.Move(evidence + ".tmp", evidence);
            await Task.Delay(Timeout.Infinite);
        }
        byte[] serverKey = Mac(Encoding.ASCII.GetBytes(token), "srn-bridge server v1");
        byte[] clientKey = Mac(Encoding.ASCII.GetBytes(token), "srn-bridge client v1");
        var seenNonces = new HashSet<string>();
        using var listener = new TcpListener(IPAddress.Loopback, 0);
        listener.Start();
        Console.WriteLine($"SRN browser bridge on http://{listener.LocalEndpoint}  (fixture)");
        var shutdown = Task.Run(() => Console.In.ReadToEnd());
        var finished = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var done = Task.WhenAny(shutdown, finished.Task);
        while (true)
        {
            var accept = listener.AcceptTcpClientAsync();
            if (await Task.WhenAny(done, accept) == done) break;
            _ = Handle(await accept);
        }
        if (finished.Task.IsCompleted) await finished.Task;

        async Task Handle(TcpClient connection)
        {
            using var owned = connection;
            try { await Exchange(connection); }
            catch (Exception ex) { finished.TrySetException(ex); }
        }

        async Task Exchange(TcpClient connection)
        {
            var stream = connection.GetStream();
            using var input = new StreamReader(stream, Encoding.ASCII, leaveOpen: true);
            var hello = (await input.ReadLineAsync())!.Split(' ');
            if (hello is not ["SRNAUTH1", var client] || client.Length != 32)
                throw new Exception("Missing handshake or repeated nonce");
            lock (seenNonces) if (!seenNonces.Add(client)) throw new Exception("Repeated nonce");
            string server = Hex(RandomNumberGenerator.GetBytes(16));
            string sig = mode == "bad-server" ? new string('0',64) : Hex(Mac(serverKey, "s" + client + server));
            await stream.WriteAsync(Encoding.ASCII.GetBytes($"SRNAUTH2 {server} {sig}\r\n"));
            if (mode == "bad-server")
            {
                string rest = await input.ReadToEndAsync();
                File.WriteAllText(evidence, rest.Length.ToString());
                finished.TrySetResult();
                return;
            }
            if (await input.ReadLineAsync() != "SRNAUTH3 " + Hex(Mac(clientKey, "c" + server + client)))
                throw new Exception("Incorrect client confirmation");
            var line = (await input.ReadLineAsync())!.Split(' ');
            string method = line[0], target = line[1];
            var headers = new Dictionary<string,string>(StringComparer.OrdinalIgnoreCase);
            while (await input.ReadLineAsync() is { Length: > 0 } header)
            {
                var parts = header.Split(':', 2);
                headers.Add(parts[0], parts[1].Trim());
            }
            string? expected = headers.GetValueOrDefault("Srn-Expect-Peer");
            if (headers.Keys.Any(k => k.StartsWith("Srn-Bridge-", StringComparison.OrdinalIgnoreCase))
                || headers.ContainsKey("Cookie") || headers.ContainsKey("Authorization"))
                throw new Exception("Unsafe request headers");
            string peer = target.EndsWith("/changed") || target.EndsWith("/bad-412") ? other : id;
            string name = target.StartsWith("/" + id + "/") ? "" : "post";
            string status = peer == other ? "412 Precondition Failed" : target == "/notes/" ? "302 Found" : "200 OK";
            string body = "";
            bool wallet = target.StartsWith("/.srn/wallet/", StringComparison.Ordinal);
            if (wallet)
            {
                if (method != "POST" || expected != null) throw new Exception("Wrong wallet request");
                var posted = new char[int.Parse(headers["Content-Length"])];
                if (await input.ReadBlockAsync(posted.AsMemory()) != posted.Length) throw new Exception("Incomplete request");
                using var data = JsonDocument.Parse(new string(posted));
                var payload = data.RootElement;
                string sender = new('a', 64), recipient = new('b', 64);
                if (target == "/.srn/wallet/quote" && payload.GetProperty("request_id").GetString() == new string('0', 32) && payload.GetProperty("atoms").GetString() == "1" &&
                    payload.GetProperty("from").GetString() == sender && payload.GetProperty("to").GetString() == recipient)
                    body = JsonSerializer.Serialize(new { network = "srn-localnet-1", id = sender, txid = recipient, from = sender, to = recipient, amount = "0.00000001", fee = "0.00001000", total = "0.00001001" });
                else if (target == "/.srn/wallet/send" && payload.GetProperty("id").GetString() == sender &&
                    payload.GetProperty("confirm").GetString() == Hex(Mac(Encoding.ASCII.GetBytes(token), "srn-wallet-confirm-v1 " + sender)))
                    body = JsonSerializer.Serialize(new { txid = recipient, status = "submitted" });
                else throw new Exception("Invalid native wallet payload");
                peer = name = "";
            }
            else if (method == "POST")
            {
                var posted = new char[3];
                if (expected != id || await input.ReadBlockAsync(posted.AsMemory()) != 3 || new string(posted) != "abc")
                    throw new Exception("Wrong POST or missing pin");
                if (target == "/post/drop-upload")
                {
                    File.AppendAllText(evidence, "POST\n");
                    return; // lose the response after consuming the upload
                }
                if (target != "/post/../notes/?q=%2F" || headers["Content-Type"] != "text/plain" || headers["Accept"] != "text/plain")
                    throw new Exception("Wrong target or headers");
                body = "chunked";
            }
            if (method == "HEAD" && (expected != null || target != "/post/" || headers.ContainsKey("Content-Length")))
                throw new Exception("Unsafe first-use probe");
            if (target == "/post/changed" && expected != id) throw new Exception("Saved key missing");
            bool local = wallet || target == "/post/local-error";
            if (target == "/post/local-error") { status = "502 Bad Gateway"; peer = name = ""; body = "resolution failed"; }
            if (target == "/.srn/chain/tip" && method == "GET")
            {
                local = true;
                peer = name = "";
                body = """{"height":42}""";
            }
            if (target.EndsWith("/small")) body = "x";
            string digest = Hex(SHA256.HashData(Encoding.ASCII.GetBytes(body)));
            string transcript = target == "/post/wrong-nonce" ? client + server : server + client;
            string proof = Hex(Mac(serverKey, "r" + transcript + status[..3] + peer + name + digest));
            if (target is "/post/bad-proof" or "/post/bad-412") proof = new string('0', 64);
            string fields = $"Srn-Bridge-Digest: {digest}\r\n";
            fields += "Srn-Error: site_private_address\r\n"; // ignored on peer responses
            if (wallet || target == "/.srn/chain/tip") fields += "Content-Type: application/json; charset=utf-8\r\n";
            if (target != "/post/no-proof") fields += $"Srn-Bridge-Proof: {proof}\r\n";
            if (name != "") fields += $"Srn-Verified-Name: {name}\r\n";
            if (target == "/post/tamper-body") body = "altered";
            if (target == "/post/tamper-status") status = "403 Forbidden";
            if (!local) fields += $"Srn-Verified-Peer: {peer}\r\n";
            bool hold = target.EndsWith("/hold1") || target.EndsWith("/hold2");
            int length = hold ? 64 << 20 : target == "/post/oversize" ? (64 << 20) + 1 :
                target == "/post/no-proof" ? 4096 : body.Length;
            var reply = $"HTTP/1.1 {status}\r\nConnection: close\r\n{fields}Refresh: 0;url=https://example.org\r\nContent-Length: {length}\r\n\r\n{body}";
            await stream.WriteAsync(Encoding.ASCII.GetBytes(reply));
            if (target == "/post/no-proof") await input.ReadToEndAsync(); // client must reject without waiting for the body
            if (hold)
            {
                connection.SendBufferSize = 4096;
                // Exceed socket buffering so the signal follows the client's first body read.
                var block = new byte[64 << 10];
                for (int i = 0; i < 128; ++i) await stream.WriteAsync(block);
                File.WriteAllText(Path.Combine(evidence, target.Split('/')[^1]), "");
                try { await input.ReadToEndAsync(); } catch (IOException) { }
            }
            if (target == "/post/exit") finished.TrySetResult();
        }
    }
}
