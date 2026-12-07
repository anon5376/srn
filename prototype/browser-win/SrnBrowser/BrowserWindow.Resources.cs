using System.Net;
using System.Text;
using Microsoft.Web.WebView2.Core;
using SrnBrowser.Core;

namespace SrnBrowser;

internal sealed partial class BrowserWindow
{
    private const string DocumentPolicy =
        "default-src srn: data: blob: 'unsafe-inline' 'unsafe-eval'; form-action srn:; worker-src 'none'; frame-src 'none'; object-src 'none'";

    private CoreWebView2WebResourceResponse ErrorResponse(string message, int status = 502,
        string reason = "Bad Gateway", string title = "SRN request failed", string? link = null)
    {
        string html = "<!doctype html><meta charset=utf-8><title>" + title + "</title><h1>" + title +
            "</h1><p>" + WebUtility.HtmlEncode(message) + "</p>";
        if (link != null)
            html += "<p><a rel=\"noreferrer\" href=\"" + WebUtility.HtmlEncode(link) + "\">Open " + WebUtility.HtmlEncode(link) + "</a></p>";
        return environment!.CreateWebResourceResponse(new MemoryStream(Encoding.UTF8.GetBytes(html)), status,
            reason, "Content-Type: text/html; charset=utf-8\r\nCache-Control: no-store\r\nContent-Security-Policy: default-src 'none'; base-uri 'none'; form-action 'none'");
    }

    private async void Serve(BrowserTab tab, CoreWebView2WebResourceRequestedEventArgs args)
    {
        using var deferral = args.GetDeferral();
        CancellationToken ct = tab.Requests.Token;
        bool mainDocument = false;
        Bridge? activeBridge = null;
        BridgeResponse? pending = null;
        try
        {
            var request = args.Request;
            string url = request.Uri;
            if (RequestPolicy.CrossesNetwork(tab.SrnContext, url))
            {
                args.Response = environment!.CreateWebResourceResponse(Stream.Null, 403, "Forbidden", "Cache-Control: no-store");
                return;
            }
            if (SrnAddress.IsLocalPage(url))
            {
                if (Wallet.IsPage(url))
                {
                    if (request.Method != "GET" || args.ResourceContext != CoreWebView2WebResourceContext.Document ||
                        DocumentIdentity.WithoutFragment(url) != tab.Document.Target ||
                        request.Headers.Contains("Sec-Fetch-Dest") && request.Headers.GetHeader("Sec-Fetch-Dest") != "document")
                    {
                        args.Response = ErrorResponse("Open the wallet in a tab.", 403, "Forbidden"); return;
                    }
                    var page = typeof(BrowserWindow).Assembly.GetManifestResourceStream("SrnBrowser.Resources.wallet.html")
                        ?? throw new IOException("The embedded wallet page is missing.");
                    args.Response = environment!.CreateWebResourceResponse(page, 200, "OK",
                        "Content-Type: text/html; charset=utf-8\r\nCache-Control: no-store\r\nContent-Security-Policy: default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'");
                    return;
                }
                var start = typeof(BrowserWindow).Assembly.GetManifestResourceStream("SrnBrowser.Resources.start.html")
                    ?? throw new IOException("The embedded start page is missing.");
                args.Response = environment!.CreateWebResourceResponse(start, 200, "OK",
                    "Content-Type: text/html; charset=utf-8\r\nContent-Security-Policy: " + DocumentPolicy);
                return;
            }
            if (SrnAddress.ParseSrn(url) is not { } address)
                throw new InvalidDataException("Invalid SRN address.");

            ulong navigation = tab.Document.Navigation;
            mainDocument = args.ResourceContext == CoreWebView2WebResourceContext.Document &&
                DocumentIdentity.WithoutFragment(url) == tab.Document.Target &&
                (!request.Headers.Contains("Sec-Fetch-Dest") || request.Headers.GetHeader("Sec-Fetch-Dest") == "document");
            string method = request.Method;
            var headers = request.Headers.ToArray();
            using (var startup = CancellationTokenSource.CreateLinkedTokenSource(ct))
            {
                startup.CancelAfter(Bridge.PageReadyTimeout);
                try { activeBridge = await bridgeSupervisor.AcquireAsync(startup.Token); }
                catch (OperationCanceledException) when (!ct.IsCancellationRequested)
                {
                    args.Response = ErrorResponse("The bridge did not become ready in time. Try again.", title: "The SRN bridge is unavailable");
                    return;
                }
            }
            var reply = pending = await RequestPolicy.WithUploadAsync(request.Content,
                body => activeBridge.SendAsync(method, address.Host, address.PathQuery, headers, body, ct), ct);
            ct.ThrowIfCancellationRequested();
            if (reply.VerifiedPeer == null)
            {
                var (title, message) = reply.ErrorPage;
                args.Response = ErrorResponse(message, title: title);
                return;
            }
            var fields = reply.Headers.Where(h => !h.Key.Equals("Cache-Control", StringComparison.OrdinalIgnoreCase)
                && !h.Key.Equals("Location", StringComparison.OrdinalIgnoreCase)
                && !h.Value.Any(c => c is '\r' or '\n' or '\0'))
                .Select(h => h.Key + ": " + h.Value)
                .Append("Cache-Control: no-store")
                .Append("Content-Security-Policy: " + DocumentPolicy);
            if (reply.Status is >= 300 and < 400)
            {
                var locations = reply.Headers.Where(h => h.Key.Equals("Location", StringComparison.OrdinalIgnoreCase)).ToArray();
                if (locations.Length != 0)
                {
                    var destination = locations.Length == 1 ? RequestPolicy.Redirect(url, locations[0].Value) : default;
                    if (destination.Internal == null)
                    {
                        args.Response = ErrorResponse("This site tried to send you outside SRN or to an invalid address.",
                            title: "SRN redirect blocked", link: mainDocument ? destination.External : null);
                        return;
                    }
                    fields = fields.Append("Location: " + destination.Internal);
                }
            }
            args.Response = environment!.CreateWebResourceResponse(reply.Body,
                reply.Status, reply.Reason, string.Join("\r\n", fields));
            pending = null; // WebView2 now owns the stream.
            if (mainDocument && reply.Status is not (>= 300 and < 400))
                tab.Document.Accept(navigation, url, reply.VerifiedPeer);
        }
        catch (UploadTooLargeException ex) when (!tab.IsDisposed)
        {
            args.Response = ErrorResponse(ex.Message, 413, "Content Too Large");
        }
        catch (PeerChangedException ex) when (!tab.IsDisposed)
        {
            args.Response = mainDocument ? ErrorResponse(ex.Message, 409, "Conflict", "SRN server key changed")
                : environment!.CreateWebResourceResponse(Stream.Null, 403, "Forbidden", "Cache-Control: no-store");
        }
        catch (Exception ex)
        {
            if (!tab.IsDisposed && !closing.IsCancellationRequested)
                args.Response = activeBridge is { IsRunning: false }
                    ? ErrorResponse("The SRN bridge is not running. Try again.", title: "The SRN bridge is unavailable")
                    : ErrorResponse(ex.Message);
        }
        finally { pending?.Dispose(); }
    }
}
