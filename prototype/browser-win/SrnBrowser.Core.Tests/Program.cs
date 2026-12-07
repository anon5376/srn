using System.Diagnostics;
using System.Net.Sockets;
using System.Text;
using SrnBrowser.Core;

if (args.FirstOrDefault() == "proxy")
{
    await FixtureBridge.ServeAsync(args);
    return;
}

int count = 0;

void Check(bool condition, string label)
{
    if (!condition) throw new Exception("FAIL " + label);
    count++;
}

string account = new string('a', 64);
Check(Wallet.CanReceive(Wallet.Home + account, Wallet.Home + account), "wallet deep link");
foreach (string url in new[] { "https://wallet.self/", "srn://wallet.self:9/", "srn://wallet.self@post/", "srn://wallet.self.site/", "srn://post/" })
    Check(!Wallet.CanReceive(url, url) && !Wallet.CanReceive(Wallet.Home, url), "wallet origin " + url);
Check(Wallet.Query("tip", "") == "/chain/tip" && Wallet.Query("lookup", account.ToUpperInvariant()) == "/chain/account/" + account &&
    Wallet.Query("lookup", "blog.post.site") == "/chain/name/blog.post.site", "wallet routes");
foreach (var value in new[] { "", "x.self", "x.srn", "a/b", "%2f", "a?b", "xn--x", new string('a', 52) })
    Check(Wallet.Query("lookup", value) == null, "bad wallet lookup " + value);
Check(Wallet.Query("send", account) == null && Wallet.Query("tip", "extra") == null, "wallet read-only");
string recipient = new('b', 64);
var transfer = WalletTransfer.Parse(account + "/" + recipient + "/1/" + new string('0', 32));
Check(WalletTransfer.Units("0.00000001") == 1 && WalletTransfer.Units("184467440737.09551615") == ulong.MaxValue &&
    WalletTransfer.Units("184467440737.09551616") == null && WalletTransfer.Units("1e-8") == null, "exact base units");
foreach (string invalid in new[] { "0", "01", "-1", "1.5", "18446744073709551616" })
{
    try { WalletTransfer.Parse(account + "/" + recipient + "/" + invalid + "/" + new string('0',32)); throw new Exception("invalid transfer accepted"); }
    catch (ArgumentException) { Check(true, "reject invalid transfer amount"); }
}
Check(Wallet.CanReceive(Wallet.Home, Wallet.Home + "#about") && !Wallet.CanReceive(Wallet.Home, Wallet.Home + "else"),
    "wallet document identities across fragments");
Check(RequestPolicy.Redirect("srn://post/", Wallet.Home) == default, "remote redirect cannot open wallet");
Check(!Wallet.CanOpen(Wallet.Home, "srn://post/", null, false, true, false) &&
    !Wallet.CanOpen(Wallet.Home, SrnAddress.StartUrl, null, false, true, true) &&
    Wallet.CanOpen(Wallet.Home, SrnAddress.StartUrl, null, false, true, false) &&
    Wallet.CanOpen(Wallet.Home, "srn://post/", Wallet.Home, false, false, false), "only trusted wallet navigation");
var historyGrant = new WalletHistoryGrant(12, Wallet.Home);
Check(!historyGrant.Start(Wallet.Home, 1, false, false) &&
    !historyGrant.Start(Wallet.Home + account, 2, true, false) &&
    !historyGrant.Start(Wallet.Home, 3, true, true) &&
    historyGrant.Start(Wallet.Home, 4, true, false), "only selected wallet traversal binds");
historyGrant.Complete(3, 12, Wallet.Home);
Check(!historyGrant.Verified.IsCompleted, "unrelated completion cannot consume history grant");
historyGrant.Complete(4, 11, Wallet.Home);
Check(!historyGrant.Verified.IsCompleted, "same URL in another history entry cannot consume the grant");
Check(historyGrant.Start(Wallet.Home, 5, true, false), "bind native traversal");
historyGrant.Complete(5, 12, Wallet.Home);
Check(await historyGrant.Verified, "selected entry and navigation activate wallet");
var walletDir = Directory.CreateTempSubdirectory("srn-wallet-");
try
{
    Check(Wallet.Addresses(walletDir.FullName, "add", account.ToUpperInvariant()).SequenceEqual([account]) &&
        Wallet.Addresses(walletDir.FullName, "add", account).SequenceEqual([account]) &&
        Wallet.Addresses(walletDir.FullName, "list", "").SequenceEqual([account]), "wallet saved address persists");
    Check(Wallet.Addresses(walletDir.FullName, "remove", account).Length == 0, "remove saved address");
    foreach (var corrupt in new[] { "invalid", new string(' ', 20000) })
    {
        File.WriteAllText(Path.Combine(walletDir.FullName, "wallet-addresses.json"), corrupt);
        Check(Wallet.Addresses(walletDir.FullName, "list", "").Length == 0 &&
            walletDir.GetFiles("*.bak").Any(f => File.ReadAllText(f.FullName) == corrupt), "preserve corrupt address file");
    }
}
finally { walletDir.Delete(true); }

foreach (var (input, url) in new[] {
    (" post ", "srn://post/"), ("https://example.org/a", "https://example.org/a"),
    ("foo.site", "srn://foo.site/"), ("srn://x", "srn://x/"), ("127.0.0.1", "https://127.0.0.1/"),
    ("localhost:3000", "https://localhost:3000/"),
    (" two words ", "srn://search/?q=two%20words"), ("a & b+#雪", "srn://search/?q=a%20%26%20b%2B%23%E9%9B%AA"),
    ("~/Private/ledger.csv", ""), ("file://~/ledger draft.csv", ""),
    ("localhost:3000/admin draft", ""), ("example.test/folder draft", ""), ("a_b", ""),
    (@"draft\ledger copy", ""), ("topic: draft", ""), ("~ledger draft", ""), (".ledger draft", ""),
    ("user@host x", ""), ("draft user@host", ""), ("ledger.csv draft", ""), ("example。test draft", ""),
    ("draft example．test", ""), ("draft example｡test", ""), ("ledger draft.csv", "srn://search/?q=ledger%20draft.csv"),
    ("how to host a site", "srn://search/?q=how%20to%20host%20a%20site"),
    ("example.test draft", ""), ("LOCALHOST draft", ""), ("draft /\u0301ledger", ""),
    ("javascript:alert(1)", ""), ("", "")
})
    Check(SrnAddress.AddressBarUrl(input) == url, "address bar " + input);

foreach (var (code, reason) in new[] {
    ("name_not_found_chain", "no active registration"), ("name_no_record", "no site record"),
    ("name_lookup_disabled", "without name lookup")
})
{
    using var reply = new BridgeResponse(502, "", [], Stream.Null, null, null, code);
    Check(reply.ErrorPage.Title == "Name not found" && reply.ErrorPage.Message.Contains(reason), code);
}

using (var failed = new BridgeResponse(502, "", [], Stream.Null, null, null, "name_lookup_failed"))
    Check(failed.ErrorPage == ("Directory unavailable", "The directory couldn't be reached. Try again."), "directory unavailable");

const string id = "xgykkvgo7dmno745ivmiqyeehobku6umgosxrqlp3bgulpbm735a";
foreach (var (input, expected) in new (string,string)[] {
    ("example.com","https://example.com/"), ("Example.COM/a?b","https://example.com/a?b"),
    ("localhost:3000","https://localhost:3000/"), ("127.0.0.1","https://127.0.0.1/"),
    ("[::1]:8443/p","https://[::1]:8443/p"), ("[::1]","https://[::1]/"),
    ("post.site","srn://post.site/"), ("notes.base.agent","srn://notes.base.agent/"),
    ("notes.site","srn://notes.site/"), (id,"srn://" + id + "/"), ("post","srn://post/"),
    ("blog.post","srn://blog.post/"), ("srn://Post.Site/x","srn://post.site/x"),
    ("start.self",SrnAddress.StartUrl), ("http://x.test","https://x.test/"),
    ("http://x.test:80/a?q=1","https://x.test/a?q=1"), ("http://x.test:8080/x","https://x.test:8080/x"),
    ("bücher.de/a?b","https://xn--bcher-kva.de/a?b"), ("example.com.","https://example.com./"),
    ("post.site.","https://post.site./"), ("example.com.:8443","https://example.com.:8443/"),
    ("bücher.de:8443/x","https://xn--bcher-kva.de:8443/x"),
    ("mailto:a@b",""), ("javascript:alert(1)",""), ("two words",""), ("",""), ("ü",""),
    ("bücher.de:65536",""), ("bücher.de:65536:443",""), ("http:123","")
})
    Check(SrnAddress.ToUrl(input) == expected, $"ToUrl({input}) returned [{SrnAddress.ToUrl(input)}]");

foreach (var (input, expected) in new (string,string)[] {
    ("srn://post/","post"), ("srn://notes.alice/p","srn://notes.alice/p"), ("srn://notes/dir/","notes/dir/"),
    ("srn://" + id + "/", id), ("https://example.com/","example.com"),
    ("https://example.com/?q=1","example.com/?q=1"), ("http://example.com/","http://example.com/"),
    ("https://post.site/","https://post.site"), ("https://evil.box/x","https://evil.box/x"),
    ("https://localhost/","https://localhost"), ("https://blog.post/","https://blog.post")
})
    Check(SrnAddress.Display(input) == expected, "Display " + input);

Check(SrnAddress.IsSrn("SRN://notes") && !SrnAddress.IsSrn("https://notes"), "scheme");
Check(SrnAddress.IsSelf("SELF") && SrnAddress.IsSelf("Keys.Self") && !SrnAddress.IsSelf("myself"), "self");
foreach (var host in new[] { "SELF", "keys.self", "self.srn", "keys.self.srn", "Upper", "srn", "x.srn",
    "xn--x", "a.-b", "b-", "0", "x.0x", "x.0xdead", "a..b", "a.b.c.d.e", "a@host:123",
    "name:80", "a b", "a\r\nb", new string('a',65), string.Join('.', Enumerable.Repeat(new string('a',51),4)) })
    Check(SrnAddress.ParseSrn("srn://" + host + "/") == null, "reject " + host);
Check(SrnAddress.ParseSrn("srn://blog.post?q=%2F#part") == ("blog.post","/?q=%2F"), "query");
foreach (var authority in new[] { id+"@host:123", id+"@host", "@post", "post:", "post:0", "post:443", "x" + "@start.self", "start.self:80", "start.self:", "start.self%40post" })
{
    var url = "srn://" + authority + "/a";
    Check(SrnAddress.ParseSrn(url) == null && !SrnAddress.IsLocalPage(url) && SrnAddress.ToUrl(url) == "", "reject authority " + authority);
}
foreach (var url in new[] { "srn://notes.alice/", "srn://notes.alice/p?q=%2F#part", "srn://post/", "srn://"+id+"/", SrnAddress.StartUrl, "https://x.self/", "https://user" + "@example.org/path", "https://example.123test/", "https://"+id+"/" })
    Check(SrnAddress.ToUrl(SrnAddress.Display(url)) == url, "address round trip " + url);
const string source = "srn://post/dir/page";
Check(RequestPolicy.Redirect(source, "../other?q=1") == ("srn://post/other?q=1", null), "relative redirect");
Check(RequestPolicy.Redirect(source, "//notes.site/a") == ("srn://notes.site/a", null), "network path redirect");
Check(RequestPolicy.Redirect(source, "https://example.org/x") == (null, "https://example.org/x"), "external link only");
Check(RequestPolicy.CrossesNetwork(true, "http://example.org/") && RequestPolicy.CrossesNetwork(true, "https://example.org/"), "web access crosses SRN tab boundary");
Check(RequestPolicy.CrossesNetwork(false, source) && !RequestPolicy.CrossesNetwork(true, source), "SRN access gated by tab context");
Check(!RequestPolicy.CanOfferCrossing(false, false) && !RequestPolicy.CanOfferCrossing(true, true) && RequestPolicy.CanOfferCrossing(true, false), "crossing requires a fresh user gesture");
foreach (var target in new[] { "javascript:alert(1)", "file:///a", "data:text/html,x", "//post:80/a", "//@post/a", "srn://post:/a", "//post\\x/a", "\r\nhttps://example.org" })
    Check(RequestPolicy.Redirect(source, target) == default, "blocked redirect " + target);
var document = new DocumentIdentity();
document.Start(1, source);
document.Accept(1, source, id);
document.SourceChanged(source, true);
document.SourceChanged("srn://post/new", false);
document.Complete(1, "srn://post/new", true);
Check(document.Loaded && document.CommittedUrl == "srn://post/new" && document.VerifiedPeer == id, "pushState during load keeps the committed identity");
document.SourceChanged("srn://post/new#part", false);
Check(document.CommittedUrl == "srn://post/new#part" && document.VerifiedPeer == id, "same-document fragment keeps identity");
document.Start(2, source);
Check(!document.Loaded && document.VerifiedPeer == null, "full navigation clears identity immediately");
document.Accept(1, source, id);
document.Complete(1, source, true);
document.Complete(2, source, true);
Check(document.Loaded && document.VerifiedPeer == null, "stale proof and completion ignored");
document.Start(3, source);
document.Accept(3, source, id);
document.Complete(3, source, true);
Check(document.VerifiedPeer == id, "same URL reload without SourceChanged");
document.SourceChanged(source, true);
Check(document.VerifiedPeer == null, "new document cannot reuse consumed proof");
Check(SrnAddress.ParseSrn("srn://" + new string('0',64)) == (new string('a',52),"/"), "hex id");
Check(SrnAddress.ParseSrn("srn://notes/a b") == null, "unescaped space");
var defaults = TestnetConfig.Load(null);
Check(defaults.Seed == "129.203.158.81:47100" && defaults.SeedId.Length == 64, "default configuration");
var configPath = Path.GetTempFileName();
try
{
    File.WriteAllText(configPath, "# test\nSEED_ADDR = local:123\nSEED_ID=abc\n");
    Check(TestnetConfig.Load(configPath) == ("local:123", "abc"), "configuration file");
}
finally { File.Delete(configPath); }
string fixtureExe = Path.Combine(AppContext.BaseDirectory, OperatingSystem.IsWindows()
    ? "SrnBrowser.Core.Tests.exe" : "SrnBrowser.Core.Tests");
var pins = Directory.CreateTempSubdirectory("srn-fixture-pins-");
try
{
    Check(Bridge.PageReadyTimeout == TimeSpan.FromSeconds(20) && Bridge.StartupHardTimeout == TimeSpan.FromSeconds(90),
        "20-second page wait and 90-second child startup cap");
    string pidFile = Path.Combine(pins.FullName, "stalled.pid");
    using var watchdog = new CancellationTokenSource(TimeSpan.FromSeconds(10));
    var starting = Bridge.StartAsync(fixtureExe, "stall", pidFile, watchdog.Token, pins.FullName, null, TimeSpan.FromSeconds(2));
    while (!File.Exists(pidFile)) await Task.Delay(10, watchdog.Token);
    using var stalled = Process.GetProcessById(int.Parse(await File.ReadAllTextAsync(pidFile)));
    var supervisor = new BridgeSupervisor();
    var supervising = supervisor.RunAsync(_ => starting, (_, _) => { }, watchdog.Token);
    try
    {
        using var requestWait = new CancellationTokenSource(TimeSpan.FromMilliseconds(50));
        try { await supervisor.AcquireAsync(requestWait.Token); throw new Exception("Stalled bridge acquired"); }
        catch (OperationCanceledException) when (requestWait.IsCancellationRequested)
        { Check(!starting.IsCompleted && !stalled.HasExited, "page timeout leaves the starting child alive"); }
        try { using var unexpected = await starting; throw new Exception("Stalled bridge became ready"); }
        catch (OperationCanceledException) when (!watchdog.IsCancellationRequested)
        { Check(stalled.HasExited, "hard cap terminates a child that never announces readiness"); }
    }
    finally { watchdog.Cancel(); await supervising; }

    using (var fixture = await Bridge.StartAsync(fixtureExe, "unused", "unused", pinDirectory: pins.FullName))
    {
        var headers = new KeyValuePair<string,string>[] {
            new("Accept", "text/plain"), new("Cookie", "site-cookie"), new("Authorization", "site-auth"),
            new("Srn-Bridge-Token", "untrusted"), new("Content-Type", "text/plain")
        };
        using var res = await fixture.SendAsync("POST", "post", "/../notes/?q=%2F", headers, "abc"u8.ToArray());
        Check(res.Status == 200 && res.Reason == "OK" && new StreamReader(res.Body, Encoding.ASCII).ReadToEnd() == "chunked",
            "chunked POST with original path, headers and body");
        Check(res.ErrorCode == null && res.VerifiedName == "post" && res.VerifiedPeer == id, "proof bound to requested name");
        Check(!res.Headers.Any(h => h.Key.StartsWith("Srn-", StringComparison.OrdinalIgnoreCase) || h.Key == "Refresh"), "strip SRN and Refresh headers");
        Check(await fixture.WalletQueryAsync("tip", "") == """{"height":42}""", "verified wallet query over SRNAUTH");
        var quote = transfer.CheckQuote(await fixture.QuoteAsync(transfer, CancellationToken.None));
        Check(quote.total == "0.00001001", "native quote body and amount");
        try { transfer.CheckQuote(System.Text.Json.JsonSerializer.Serialize(quote with { network = "other" })); throw new Exception("changed network accepted"); }
        catch (IOException) { Check(true, "reject changed network"); }
        try { transfer.CheckQuote(System.Text.Json.JsonSerializer.Serialize(quote with { to = account })); throw new Exception("changed recipient accepted"); }
        catch (IOException) { Check(true, "reject changed quote"); }
        Check((await fixture.ConfirmWalletSendAsync(quote, CancellationToken.None)).Contains(recipient), "native confirmation proof and receipt");
        using var alias = await fixture.SendAsync("GET", "post.site", "/", [], null);
        Check(alias.VerifiedPeer == id, "alias mapped to raw identity");
        foreach (var (host, path, message) in new[] {
            ("notes", "/", "proof"), ("post", "/no-proof", "proof"), ("post", "/bad-proof", "proof"),
            ("post", "/wrong-nonce", "proof"), ("post", "/tamper-status", "proof"),
            ("post", "/bad-412", "proof"), ("post", "/tamper-body", "body"), ("post", "/oversize", "length") })
        {
            using var deadline = new CancellationTokenSource(TimeSpan.FromSeconds(3));
            try { await fixture.SendAsync("GET", host, path, [], null, deadline.Token); throw new Exception("Unverified response accepted"); }
            catch (IOException ex) when (ex.Message.Contains(message)) { Check(true, "reject " + path); }
        }
        using var error = await fixture.SendAsync("GET", "post", "/local-error", [], null);
        Check(error.Status == 502 && error.VerifiedPeer == null && new StreamReader(error.Body, Encoding.ASCII).ReadToEnd() == "resolution failed",
            "signed local error has no site identity");
        Check(error.ErrorCode == "site_private_address" && error.ErrorPage.Message.Contains("private network"), "private address from the signed local response");
        fixture.Dispose();
        Check(!fixture.IsRunning, "stopped");
    }
    string evidence = Path.Combine(pins.FullName, "fixture-events");
    using (var bad = await Bridge.StartAsync(fixtureExe, "bad-server", evidence, pinDirectory: pins.FullName))
    {
        using var deadline = new CancellationTokenSource(TimeSpan.FromSeconds(5));
        try { await bad.SendAsync("POST", id, "/private", [], "abc"u8.ToArray(), deadline.Token); throw new Exception("Bad server accepted"); }
        catch (IOException ex) when (ex.Message.Contains("authentication")) { }
        await bad.WaitForExitAsync(deadline.Token);
        Check(File.ReadAllText(evidence) == "0", "bad server received zero bytes after its challenge");
    }
    File.Delete(evidence);
    using (var drop = await Bridge.StartAsync(fixtureExe, "drop", evidence, pinDirectory: pins.FullName))
    {
        try { await drop.SendAsync("POST", "post", "/drop-upload", [], "abc"u8.ToArray()); throw new Exception("Missing reply accepted"); }
        catch (System.Net.Http.HttpRequestException) { }
        Check(File.ReadAllText(evidence) == "POST\n", "upload sent exactly once after lost response");
    }
    using (var budget = await Bridge.StartAsync(fixtureExe, "budget", pins.FullName, pinDirectory: pins.FullName))
    using (var hold = new CancellationTokenSource(TimeSpan.FromSeconds(20)))
    {
        var reads = new[] { "hold1", "hold2" }.Select(path =>
            budget.SendAsync("GET", id, "/" + path, [], null, hold.Token)).ToArray();
        try
        {
            while (!(File.Exists(Path.Combine(pins.FullName, "hold1")) && File.Exists(Path.Combine(pins.FullName, "hold2"))))
                await Task.Delay(10, hold.Token);
            try { await budget.SendAsync("GET", id, "/small", [], null, hold.Token); throw new Exception("Budget overrun"); }
            catch (IOException ex) when (ex.Message.Contains("budget")) { Check(true, "128 MiB in-flight response budget"); }
        }
        finally { hold.Cancel(); try { await Task.WhenAll(reads); } catch (OperationCanceledException) { } }
        Check(Bridge.BufferedResponseBytes == 0, "cancellation releases response bytes");
        using var firstBody = await budget.SendAsync("GET", id, "/small", [], null);
        Check(Bridge.BufferedResponseBytes == 1, "verified stream holds its reservation after SendAsync");
        firstBody.Dispose();
        firstBody.Dispose();
        Check(Bridge.BufferedResponseBytes == 0, "disposing the stream releases its reservation once");
        using var secondBody = await budget.SendAsync("GET", id, "/small", [], null);
        Check(secondBody.Body.ReadByte() == 'x' && Bridge.BufferedResponseBytes == 1, "stream remains reserved while reading");
        Check(secondBody.Body.ReadByte() == -1 && Bridge.BufferedResponseBytes == 0, "EOF releases the reservation");
        budget.ResponseStreamLifetime = TimeSpan.FromMilliseconds(100);
        using var abandoned = await budget.SendAsync("GET", id, "/small", [], null);
        using var expiry = new CancellationTokenSource(TimeSpan.FromSeconds(3));
        while (Bridge.BufferedResponseBytes != 0) await Task.Delay(10, expiry.Token);
        try { abandoned.Body.ReadByte(); throw new Exception("Expired buffer still accessible"); }
        catch (ObjectDisposedException) { Check(true, "timeout releases unused stream and drops the payload"); }
    }
    using var restarted = await Bridge.StartAsync(fixtureExe, "unused", "unused", pinDirectory: pins.FullName);
    try
    {
        await restarted.SendAsync("GET", "post", "/changed", [], null);
        throw new Exception("Changed key accepted after restart");
    }
    catch (PeerChangedException) { Check(true, "pin survives restart"); }

    using var recoveryTimeout = new CancellationTokenSource(TimeSpan.FromSeconds(25));
    var recovery = new BridgeSupervisor();
    var exited = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
    using var resumeMonitor = new ManualResetEventSlim();
    int starts = 0;
    var watch = Task.Run(() => recovery.RunAsync(ct =>
    {
        if (++starts == 1) throw new IOException("simulated startup failure");
        return Bridge.StartAsync(fixtureExe, "unused", "unused", ct, pins.FullName);
    }, (active, error) =>
    {
        if (active != null && starts == 2) resumeMonitor.Wait(recoveryTimeout.Token);
        if (active == null && error == "The bridge exited.") exited.TrySetResult();
    }, recoveryTimeout.Token));
    try
    {
        var original = await recovery.AcquireAsync(recoveryTimeout.Token);
        Check(starts == 2, "retry after initial startup failure");
        await original.SendAsync("GET", "post", "/exit", [], null, recoveryTimeout.Token);
        await original.WaitForExitAsync(recoveryTimeout.Token);
        var acquiring = recovery.AcquireAsync(recoveryTimeout.Token);
        Check(!acquiring.IsCompleted, "acquisition excludes exited child before monitor cleanup");
        resumeMonitor.Set();
        await exited.Task.WaitAsync(recoveryTimeout.Token);
        var replacement = await acquiring;
        using var recovered = await replacement.SendAsync("GET", "post", "/", [], null, recoveryTimeout.Token);
        Check(starts == 3 && replacement != original && recovered.VerifiedPeer == id, "child exit and verified request through replacement");
    }
    finally { resumeMonitor.Set(); recoveryTimeout.Cancel(); await watch; }
}
finally { pins.Delete(true); }

var payload = new byte[RequestPolicy.UploadLimit + 1];
Check((await RequestPolicy.ReadUploadAsync(new MemoryStream(payload, 0, RequestPolicy.UploadLimit), default)).Length == RequestPolicy.UploadLimit, "upload at limit");
try
{
    await RequestPolicy.ReadUploadAsync(new MemoryStream(payload), default);
    throw new Exception("Oversize upload accepted");
}
catch (UploadTooLargeException) { Check(true, "reject limit plus one"); }
var release = new TaskCompletionSource<int>(TaskCreationOptions.RunContinuationsAsynchronously);
Task<int> Occupy() => RequestPolicy.WithUploadAsync(Stream.Null, _ => release.Task, default);
var first = Occupy();
var second = Occupy();
using (var canceled = new CancellationTokenSource())
{
    var waiting = RequestPolicy.WithUploadAsync(Stream.Null, _ => Task.FromResult(3), canceled.Token);
    Check(!waiting.IsCompleted, "third buffer waits while two are retained");
    canceled.Cancel();
    try { await waiting; throw new Exception("Canceled upload continued"); }
    catch (OperationCanceledException) { Check(true, "cancel queued upload"); }
}
release.SetResult(1);
await Task.WhenAll(first, second);
Check(await RequestPolicy.WithUploadAsync(Stream.Null, _ => Task.FromResult(true), default), "buffer slots released");
Console.WriteLine($"unit: {count} checks passed");


if (!args.Contains("--live")) return;
var root = new DirectoryInfo(AppContext.BaseDirectory);
while (root != null && !File.Exists(Path.Combine(root.FullName, "cmd", "srn", "main.go"))) root = root.Parent;
if (root == null) throw new Exception("Cannot locate prototype/cmd/srn from the test build directory.");
var temp = Directory.CreateTempSubdirectory("srn-browser-test-");
try
{
    string? exe = Environment.GetEnvironmentVariable("SRN_BIN");
    if (string.IsNullOrWhiteSpace(exe))
    {
        exe = Path.Combine(temp.FullName, OperatingSystem.IsWindows() ? "srn.exe" : "srn");
        var info = new ProcessStartInfo("go") { WorkingDirectory = root.FullName, UseShellExecute = false };
        foreach (var arg in new[] { "build", "-p", "1", "-o", exe, "./cmd/srn" }) info.ArgumentList.Add(arg);
        using var build = Process.Start(info)!;
        await build.WaitForExitAsync();
        Check(build.ExitCode == 0, "go build");
    }
    else exe = Path.GetFullPath(exe);
    var seed = TestnetConfig.Load(Path.Combine(root.FullName,"friend-kit","testnet.conf"));
    using var bridge = await Bridge.StartAsync(exe, seed.Seed, seed.SeedId, pinDirectory: Path.Combine(temp.FullName, "pins"));
    Check(bridge.IsRunning, "ready");
    using (var tcp = new TcpClient())
    {
        using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(5));
        await tcp.ConnectAsync("127.0.0.1", bridge.Port, timeout.Token);
        var stream = tcp.GetStream();
        await stream.WriteAsync(Encoding.ASCII.GetBytes("GET /post/ HTTP/1.1\r\nHost: localhost\r\nSrn-Bridge-Token: wrong\r\nConnection: close\r\n\r\n"), timeout.Token);
        using var reader = new StreamReader(stream);
        var line = await reader.ReadLineAsync(timeout.Token);
        Check(line?.StartsWith("HTTP/1.1 403 ") == true, "wrong token");
        Console.WriteLine("live wrong token: " + line);
    }
    try
    {
        await bridge.SendAsync("GET", "keys.self", "/", [], null);
        throw new Exception("Bridge fetched a .self host");
    }
    catch (ArgumentException) { Console.WriteLine("live keys.self: refused"); }

    var failed = new List<string>();
    foreach (string host in new[] { "post", "notes", "app", "blog.post" })
    {
        using var response = await bridge.SendAsync("GET", host, "/", [], null);
        Console.WriteLine($"live {host}: {response.Status}, verified peer={response.VerifiedPeer ?? "(none)"}, {response.Body.Length} bytes");
        if (response.Status != 200 || response.VerifiedPeer == null || response.VerifiedName != host
            || response.Body.Length == 0 || response.Headers.Any(h => h.Key.StartsWith("Srn-", StringComparison.OrdinalIgnoreCase)))
            failed.Add(host);
    }
    Check(failed.Count == 0, "live sites: " + string.Join(", ", failed));
}
finally { temp.Delete(true); }
