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
        internal string? QueuedUrl;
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
            if (disposing && !IsDisposed) CancelRequests();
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
            core.WebResourceRequested += (_, args) => Serve(tab, args);
            core.FrameNavigationStarting += (_, args) =>
            {
                if (SrnAddress.IsSrn(args.Uri)) args.Cancel = true;
            };
            core.NewWindowRequested += (_, args) => OpenPopup(tab, args);
            core.NavigationStarting += (_, args) =>
            {
                if (!Supported(args.Uri) && args.Uri != "about:blank") { args.Cancel = true; return; }
                if (RequestPolicy.CrossesNetwork(tab.SrnContext, args.Uri))
                {
                    args.Cancel = true;
                    if (RequestPolicy.CanOfferCrossing(args.IsUserInitiated, args.IsRedirected)) OfferCrossing(tab, args.Uri);
                    return;
                }
                tab.CancelRequests();
                tab.Requests = CancellationTokenSource.CreateLinkedTokenSource(closing.Token);
                tab.Document.Start(args.NavigationId, args.Uri);
                UpdateChrome();
            };
            core.NavigationCompleted += (_, args) =>
            {
                tab.Document.Complete(args.NavigationId, core.Source, args.IsSuccess);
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
            if (tab.QueuedUrl is { } queued) core.Navigate(queued);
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
        tab.View.CoreWebView2.Navigate(url);
    }

    private void Back() { if (Selected?.View.CoreWebView2 is { CanGoBack: true } core) core.GoBack(); }
    private void Forward() { if (Selected?.View.CoreWebView2 is { CanGoForward: true } core) core.GoForward(); }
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
