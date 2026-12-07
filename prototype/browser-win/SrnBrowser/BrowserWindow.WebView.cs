using System.Text.Json;
using Microsoft.Web.WebView2.Core;
using Microsoft.Web.WebView2.WinForms;
using SrnBrowser.Core;

namespace SrnBrowser;

internal sealed partial class BrowserWindow
{
    private sealed class BrowserTab : TabPage
    {
        internal readonly WebView2 View = new() { Dock = DockStyle.Fill };
        internal readonly DocumentIdentity Document = new();
        internal string? QueuedUrl, WalletDestination;
        internal WalletHistoryGrant? PendingHistory, DocumentHistory;
        internal bool ReadingHistory;
        internal string? TrustedUrl => DocumentHistory == null ||
            (DocumentHistory.Verified.IsCompletedSuccessfully && DocumentHistory.Verified.Result) ? Document.CommittedUrl : null;
        internal bool Ready, SrnContext, CrossingPrompt;
        internal CancellationTokenSource Requests = new();

        internal BrowserTab() : base("New tab") => Controls.Add(View);

        internal void CancelRequests()
        {
            Requests.Cancel();
            Requests.Dispose();
        }

        protected override void Dispose(bool disposing)
        {
            if (disposing && !IsDisposed)
            {
                PendingHistory?.Cancel();
                DocumentHistory?.Cancel();
                CancelRequests();
            }
            base.Dispose(disposing);
        }
    }

    private string firstUrl = SrnAddress.StartUrl;
    private CoreWebView2Environment? environment;
    private readonly BridgeSupervisor bridgeSupervisor = new();
    private BrowserTab? Selected => tabs.SelectedTab as BrowserTab;

    protected override async void OnShown(EventArgs e)
    {
        base.OnShown(e);
        _ = StartBridgeAsync();
        try
        {
            var scheme = new CoreWebView2CustomSchemeRegistration("srn")
            {
                TreatAsSecure = true, HasAuthorityComponent = true, AllowedOrigins = ["srn://*"]
            };
            var options = new CoreWebView2EnvironmentOptions(customSchemeRegistrations: [scheme]);
            var profile = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "SRN Browser");
            environment = await CoreWebView2Environment.CreateAsync(null, profile, options);
            if (!IsDisposed) OpenTab(firstUrl);
        }
        catch (Exception ex)
        {
            if (IsDisposed) return;
            string message = ex is WebView2RuntimeNotFoundException
                ? "SRN Browser needs Microsoft Edge WebView2. Download the Evergreen Bootstrapper from https://go.microsoft.com/fwlink/p/?LinkId=2124703, install it, and reopen SRN Browser."
                : $"Could not start WebView2.\n\n{ex.Message}";
            MessageBox.Show(this, message, "SRN Browser", MessageBoxButtons.OK, MessageBoxIcon.Error);
            Close();
        }
    }

    private static bool Supported(string url) =>
        SrnAddress.IsSrn(url) ? SrnAddress.ParseSrn(url) != null || SrnAddress.IsLocalPage(url)
            : Uri.TryCreate(url, UriKind.Absolute, out var uri) && uri.Scheme is "https" or "http";

    private void OpenTab(string url)
    {
        if (Supported(url)) _ = CreateTabAsync(url);
    }

    private async Task CreateTabAsync(string? url, CoreWebView2NewWindowRequestedEventArgs? popup = null, bool openerSrn = false)
    {
        if (environment == null || IsDisposed) return;
        var tab = new BrowserTab { QueuedUrl = url };
        tabs.TabPages.Add(tab);
        tabs.SelectedTab = tab;
        try
        {
            await tab.View.EnsureCoreWebView2Async(environment);
            if (tab.IsDisposed) return;
            var core = tab.View.CoreWebView2;
            core.Profile.PreferredColorScheme = CoreWebView2PreferredColorScheme.Auto;
            core.Settings.AreHostObjectsAllowed = false;
            core.Settings.IsWebMessageEnabled = false;
            tab.SrnContext = popup != null ? openerSrn : SrnAddress.IsSrn(tab.QueuedUrl ?? "");
            if (popup != null) popup.NewWindow = core;
            core.AddWebResourceRequestedFilter("srn://*", CoreWebView2WebResourceContext.All, CoreWebView2WebResourceRequestSourceKinds.All);
            if (tab.SrnContext)
            {
                // NavigationStarting cancellation alone can race a speculative HTTP GET.
                core.AddWebResourceRequestedFilter("http://*", CoreWebView2WebResourceContext.All, CoreWebView2WebResourceRequestSourceKinds.All);
                core.AddWebResourceRequestedFilter("https://*", CoreWebView2WebResourceContext.All, CoreWebView2WebResourceRequestSourceKinds.All);
            }
            core.WebMessageReceived += (_, args) => WalletMessage(tab, core, args);
            core.WebResourceRequested += (_, args) => Serve(tab, args);
            core.FrameNavigationStarting += (_, args) =>
            {
                if (SrnAddress.IsSrn(args.Uri)) args.Cancel = true;
            };
            core.NewWindowRequested += (_, args) => OpenPopup(tab, args);
            core.NavigationStarting += (_, args) =>
            {
                var grant = tab.PendingHistory;
                bool history = grant?.Start(args.Uri, args.NavigationId,
                    args.NavigationKind == CoreWebView2NavigationKind.BackOrForward, args.IsRedirected) == true;
                if (grant != null && !history) { args.Cancel = true; return; }
                bool allowed = Wallet.CanOpen(args.Uri, tab.TrustedUrl, tab.WalletDestination, history,
                    args.IsUserInitiated, args.IsRedirected);
                if (args.Uri == tab.WalletDestination) tab.WalletDestination = null;
                if (!allowed) { args.Cancel = true; return; }
                if (!Supported(args.Uri) && args.Uri != "about:blank") { args.Cancel = true; return; }
                if (RequestPolicy.CrossesNetwork(tab.SrnContext, args.Uri))
                {
                    args.Cancel = true;
                    if (RequestPolicy.CanOfferCrossing(args.IsUserInitiated, args.IsRedirected)) OfferCrossing(tab, args.Uri);
                    return;
                }
                if (!ReferenceEquals(tab.DocumentHistory, grant)) tab.DocumentHistory?.Cancel();
                tab.DocumentHistory = history ? grant : null;
                tab.WalletDestination = null;
                core.Settings.IsWebMessageEnabled = Wallet.IsPage(args.Uri);
                tab.CancelRequests();
                tab.Requests = CancellationTokenSource.CreateLinkedTokenSource(closing.Token);
                tab.Document.Start(args.NavigationId, args.Uri);
                UpdateChrome();
            };
            core.NavigationCompleted += async (_, args) =>
            {
                tab.Document.Complete(args.NavigationId, core.Source, args.IsSuccess);
                if (tab.DocumentHistory is { } grant && grant.IsNavigation(args.NavigationId))
                {
                    try
                    {
                        var entry = args.IsSuccess ? await HistoryEntry(core, 0) : null;
                        if (entry.HasValue && !tab.IsDisposed && tab.Document.Navigation == args.NavigationId)
                            grant.Complete(args.NavigationId, entry.Value.Id, entry.Value.Url);
                    }
                    catch (Exception) { grant.Cancel(); }
                }
                UpdateChrome();
            };
            core.SourceChanged += (_, args) =>
            {
                tab.Document.SourceChanged(core.Source, args.IsNewDocument);
                UpdateChrome();
            };
            core.HistoryChanged += (_, _) => UpdateChrome();
            core.DocumentTitleChanged += (_, _) =>
            {
                tab.Text = string.IsNullOrWhiteSpace(core.DocumentTitle) ? "New tab" : core.DocumentTitle.Replace("&", "&&");
                UpdateChrome();
            };
            tab.View.KeyDown += (_, key) =>
            {
                if (IsBrowserShortcut(key.KeyData))
                {
                    key.Handled = true;
                    key.SuppressKeyPress = true;
                    var shortcut = key.KeyData;
                    BeginInvoke(() => HandleShortcut(shortcut));
                }
            };
            AttachTabChrome(tab, core);
            tab.Ready = true;
            if (tab.QueuedUrl is { } queued) { tab.WalletDestination = queued; core.Navigate(queued); }
            tab.QueuedUrl = null;
        }
        catch (Exception ex)
        {
            if (!tab.IsDisposed)
                MessageBox.Show(this, ex.Message, "Could not open tab", MessageBoxButtons.OK, MessageBoxIcon.Error);
        }
    }

    private async void OpenPopup(BrowserTab tab, CoreWebView2NewWindowRequestedEventArgs args)
    {
        using var deferral = args.GetDeferral();
        args.Handled = true;
        if (!args.IsUserInitiated) return;
        if (Wallet.IsPage(args.Uri))
        {
            if (Wallet.CanOpen(args.Uri, tab.TrustedUrl, null, false, true, false)) OpenTab(args.Uri);
            return;
        }
        if (RequestPolicy.CrossesNetwork(tab.SrnContext, args.Uri))
        {
            if (Supported(args.Uri)) OfferCrossing(tab, args.Uri);
            return;
        }
        if (Supported(args.Uri) || args.Uri is "" or "about:blank")
            await CreateTabAsync(null, args, tab.SrnContext);
    }

    // WebView2 also calls an onclick script's window.open a user gesture. Require
    // selection of the actual destination in browser chrome before crossing networks.
    private void OfferCrossing(BrowserTab tab, string url)
    {
        if (tab.CrossingPrompt || tab.IsDisposed || tab != Selected) return;
        tab.CrossingPrompt = true;
        var navigation = tab.Document.Navigation;
        BeginInvoke(() =>
        {
            try
            {
                if (tab.IsDisposed || tab != Selected || navigation != tab.Document.Navigation) return;
                if (MessageBox.Show(this, "Open this address in a new tab?\n\n" + url, "Open link",
                    MessageBoxButtons.YesNo, MessageBoxIcon.Question, MessageBoxDefaultButton.Button2) == DialogResult.Yes)
                    OpenTab(SrnAddress.ToUrl(url));
            }
            finally { tab.CrossingPrompt = false; }
        });
    }

    private void Navigate(string url)
    {
        if (!Supported(url))
        {
            MessageBox.Show(this, "Enter a valid SRN address or web URL.", "Invalid address", MessageBoxButtons.OK, MessageBoxIcon.Information);
            toolbar.FocusAddress();
            return;
        }
        if (Selected is not { } tab) { firstUrl = url; return; }
        if (!tab.Ready) { tab.QueuedUrl = url; return; }
        if (RequestPolicy.CrossesNetwork(tab.SrnContext, url))
        {
            OpenTab(url);
            if (tab.View.CoreWebView2.Source == SrnAddress.StartUrl) CloseTab(tab);
            return;
        }
        tab.View.Focus();
        tab.WalletDestination = url;
        tab.View.CoreWebView2.Navigate(url);
    }

    private static async Task<(int Id, string Url)?> HistoryEntry(CoreWebView2 core, int offset)
    {
        using var history = JsonDocument.Parse(await core.CallDevToolsProtocolMethodAsync("Page.getNavigationHistory", "{}"));
        var entries = history.RootElement.GetProperty("entries");
        int index = history.RootElement.GetProperty("currentIndex").GetInt32() + offset;
        if (index < 0 || index >= entries.GetArrayLength()) return null;
        var entry = entries[index];
        return (entry.GetProperty("id").GetInt32(), entry.GetProperty("url").GetString()!);
    }

    private async void TraverseHistory(int offset)
    {
        if (Selected is not { } tab || tab.View.CoreWebView2 is not { } core || tab.ReadingHistory) return;
        tab.ReadingHistory = true;
        var ct = tab.Requests.Token;
        WalletHistoryGrant? grant = null;
        try
        {
            var entry = await HistoryEntry(core, offset);
            if (!entry.HasValue || ct.IsCancellationRequested || tab != Selected) return;
            var (id, url) = entry.Value;
            tab.PendingHistory?.Cancel();
            grant = Wallet.IsPage(url) && !Wallet.IsPage(tab.TrustedUrl ?? "") ? new WalletHistoryGrant(id, url) : null;
            tab.PendingHistory = grant;
            await core.CallDevToolsProtocolMethodAsync("Page.navigateToHistoryEntry", JsonSerializer.Serialize(new { entryId = id }));
            if (grant != null) await grant.Verified.WaitAsync(TimeSpan.FromSeconds(10));
        }
        catch (Exception) { grant?.Cancel(); }
        finally
        {
            if (ReferenceEquals(tab.PendingHistory, grant)) tab.PendingHistory = null;
            tab.ReadingHistory = false;
        }
    }

    private void Back() => TraverseHistory(-1);
    private void Forward() => TraverseHistory(1);
    private void Reload() => Selected?.View.CoreWebView2?.Reload();

    private void UpdateChrome(bool force = false)
    {
        var tab = Selected;
        var core = tab?.View.CoreWebView2;
        string url = core?.Source ?? "";
        string title = core?.DocumentTitle ?? "";
        Text = title.Length > 0 ? title + " - SRN Browser" : "SRN Browser";
        var document = tab?.Document;
        bool verified = document?.Loaded == true && document.CommittedUrl == url && document.VerifiedPeer != null;
        toolbar.ShowPage(url, verified ? document!.CommittedUrl : null, verified ? document!.VerifiedPeer : null,
            core?.CanGoBack == true, core?.CanGoForward == true, document?.Loaded == true, force);
    }
}
