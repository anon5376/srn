using System.Net.Http;
using System.Text.Json;
using Microsoft.Web.WebView2.Core;
using SrnBrowser.Core;

namespace SrnBrowser;

internal sealed partial class BrowserWindow
{
    bool walletPromptOpen;

    // CoreWebView2's event is for its top-level document. Frame message events are separate.
    private async void WalletMessage(BrowserTab tab, CoreWebView2 core, CoreWebView2WebMessageReceivedEventArgs args)
    {
        string source = args.Source;
        if (!Wallet.CanReceive(source, core.Source)) return;
        CancellationToken ct = tab.Requests.Token;
        if (tab.DocumentHistory is { } history &&
            (!await history.Verified || ct.IsCancellationRequested || tab.IsDisposed || !Wallet.CanReceive(source, core.Source))) return;
        int id = 0;
        string? reply = null, error = null, documentId = null;
        try
        {
            string message = args.WebMessageAsJson;
            if (message.Length > 2048) return;
            using var json = JsonDocument.Parse(message);
            var body = json.RootElement;
            documentId = body.GetProperty("documentId").GetString();
            if (documentId?.Length != 32 || !documentId.All(char.IsAsciiHexDigit)) return;
            id = body.GetProperty("id").GetInt32();
            string op = body.GetProperty("op").GetString() ?? "";
            string value = body.GetProperty("value").GetString() ?? "";
            if (id < 1 || value.Length > 200) throw new ArgumentException("Invalid wallet request.");
            if (op is "list" or "add" or "remove")
            {
                var dir = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "SRN Browser");
                reply = await Task.Run(() => JsonSerializer.Serialize(Wallet.Addresses(dir, op, value)), ct);
            }
            else if (op == "settings" && value == "" && tab == Selected)
            {
                await Task.Yield(); // leave the WebView2 event before showing a modal form
                if (ct.IsCancellationRequested || tab != Selected || walletPromptOpen) return;
                walletPromptOpen = true;
                try { ShowWalletSettings(); } finally { walletPromptOpen = false; }
                reply = "{}";
            }
            else
            {
                if (op is not ("wallets" or "send" or "status") && Wallet.Query(op, value) == null) throw new ArgumentException("Invalid address or SRN name.");
                using var startup = CancellationTokenSource.CreateLinkedTokenSource(ct);
                startup.CancelAfter(TimeSpan.FromSeconds(30));
                var bridge = await bridgeSupervisor.AcquireAsync(startup.Token);
                switch (op)
                {
                    case "wallets" when value == "":
                        reply = await bridge.LocalWalletsAsync(ct); break;
                    case "status":
                        reply = await bridge.WalletStatusAsync(value, ct); break;
                    case "send":
                    {
                        var transfer = WalletTransfer.Parse(value);
                        var quoted = await bridge.QuoteAsync(transfer, ct);
                        using var result = JsonDocument.Parse(quoted);
                        if (result.RootElement.TryGetProperty("status", out _) &&
                            result.RootElement.TryGetProperty("txid", out var txid) && txid.GetString() is { Length: 64 } hash && hash.All(char.IsAsciiHexDigit))
                        {
                            reply = quoted;
                            break;
                        }
                        var quote = transfer.CheckQuote(quoted);
                        if (ct.IsCancellationRequested || tab != Selected || !ContainsFocus ||
                            !Wallet.CanReceive(source, core.Source) || walletPromptOpen)
                            throw new InvalidOperationException("Reopen the wallet and review the transfer.");
                        walletPromptOpen = true;
                        try
                        {
                            var send = new TaskDialogButton("Send");
                            var page = new TaskDialogPage { Heading = $"Send LTX on {quote.network}?", Caption = "SRN Browser",
                                Text = $"From {quote.from}\nTo {quote.to}\n\nAmount {quote.amount} LTX\nMaximum fee {quote.fee} LTX\nMaximum total {quote.total} LTX",
                                Buttons = { TaskDialogButton.Cancel, send }, DefaultButton = TaskDialogButton.Cancel,
                                AllowCancel = true };
                            if (TaskDialog.ShowDialog(this, page) != send || ct.IsCancellationRequested ||
                                tab != Selected || !Wallet.CanReceive(source, core.Source))
                                throw new InvalidOperationException("Transfer cancelled.");
                            try { reply = await bridge.ConfirmWalletSendAsync(quote, ct); }
                            catch (Exception ex) when (ex is IOException or HttpRequestException or OperationCanceledException)
                            { reply = JsonSerializer.Serialize(new { quote.txid, status = "submission unconfirmed" }); }
                        }
                        finally { walletPromptOpen = false; }
                        break;
                    }
                    default:
                        reply = await bridge.WalletQueryAsync(op, value, ct); break;
                }
            }
        }
        catch (Exception ex) { error = ex is ArgumentException or InvalidOperationException ? ex.Message : "Could not complete the wallet request."; }
        if (!ct.IsCancellationRequested && !tab.IsDisposed && Wallet.CanReceive(source, core.Source))
            core.PostWebMessageAsJson(JsonSerializer.Serialize(new { id, documentId, reply, error }));
    }

    private void ShowWalletSettings()
    {
        var settings = WalletSettings.Load();
        using var dialog = new Form { Text = "Wallet settings", StartPosition = FormStartPosition.CenterParent,
            FormBorderStyle = FormBorderStyle.FixedDialog, MinimizeBox = false, MaximizeBox = false, AutoSize = true,
            AutoSizeMode = AutoSizeMode.GrowAndShrink };
        var grid = new TableLayoutPanel { AutoSize = true, Padding = new Padding(12), ColumnCount = 3 };
        var directory = new TextBox { Text = settings.Directory, Width = 300 };
        var limit = new TextBox { Text = settings.Limit };
        var browse = new Button { Text = "Browse…" };
        browse.Click += (_, _) => {
            using var picker = new FolderBrowserDialog { SelectedPath = directory.Text };
            if (picker.ShowDialog(dialog) == DialogResult.OK) directory.Text = picker.SelectedPath;
        };
        grid.Controls.Add(new Label { Text = "Wallet keys folder", AutoSize = true }, 0, 0);
        grid.Controls.Add(directory, 1, 0);
        grid.Controls.Add(browse, 2, 0);
        grid.Controls.Add(new Label { Text = "Send limit incl. fee (LTX)", AutoSize = true }, 0, 1);
        grid.Controls.Add(limit, 1, 1);
        var save = new Button { Text = "Save" };
        save.Click += (_, _) => {
            try { new WalletSettings(directory.Text, limit.Text).Save(); dialog.DialogResult = DialogResult.OK; }
            catch (Exception ex) when (ex is ArgumentException or IOException or UnauthorizedAccessException)
            { MessageBox.Show(dialog, "Enter a writable setting, a local keys folder and a positive LTX limit.", "Wallet settings"); }
        };
        grid.Controls.Add(save, 2, 2);
        dialog.Controls.Add(grid);
        if (dialog.ShowDialog(this) == DialogResult.OK) bridge?.RequestRestart();
    }
}
