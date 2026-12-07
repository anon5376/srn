using System.Drawing.Drawing2D;
using Microsoft.Win32;
using SrnBrowser.Core;

namespace SrnBrowser;

internal sealed record ChromeColors(Color Strip, Color Surface, Color Field, Color Text, Color Hover,
    Color Border, Color Accent, Color OnAccent, bool Dark)
{
    internal static ChromeColors Windows()
    {
        if (SystemInformation.HighContrast)
            return new(SystemColors.Control, SystemColors.Control, SystemColors.Window, SystemColors.WindowText,
                SystemColors.ControlLight, SystemColors.WindowText, SystemColors.Highlight, SystemColors.HighlightText, false);
        const string key = @"HKEY_CURRENT_USER\Software\Microsoft\Windows\CurrentVersion\Themes\Personalize";
        bool dark = Registry.GetValue(key, "AppsUseLightTheme", 1) is 0;
        return dark
            ? new(C(0x181b20), C(0x24282e), C(0x30353b), C(0xf2f4f6), C(0x373d45), C(0x50565c), C(0xa4dbc4), C(0x12352a), true)
            : new(C(0xe9edf0), C(0xf8f9fa), Color.White, C(0x20272c), C(0xdce3e6), C(0xc2cacf), C(0x205640), Color.White, false);
    }

    private static Color C(int rgb) => Color.FromArgb(unchecked((int)0xff000000) | rgb);

    internal static GraphicsPath Rounded(Rectangle box, int radius)
    {
        var path = new GraphicsPath();
        int d = Math.Max(1, Math.Min(radius * 2, Math.Min(box.Width, box.Height)));
        path.AddArc(box.Left, box.Top, d, d, 180, 90);
        path.AddArc(box.Right - d, box.Top, d, d, 270, 90);
        path.AddArc(box.Right - d, box.Bottom - d, d, d, 0, 90);
        path.AddArc(box.Left, box.Bottom - d, d, d, 90, 90);
        path.CloseFigure();
        return path;
    }
}

internal sealed class BrowserToolbar : UserControl
{
    private readonly TableLayoutPanel row = new() { AutoSize = true, Dock = DockStyle.Top, ColumnCount = 8, RowCount = 1, Padding = new Padding(8, 6, 8, 6) };
    private readonly TableLayoutPanel field = new() { Dock = DockStyle.Fill, AutoSize = true, ColumnCount = 2, RowCount = 1, Padding = new Padding(10, 4, 10, 4), Margin = new Padding(6, 0, 6, 0) };
    private readonly TextBox address = new() { AccessibleName = "Address", Anchor = AnchorStyles.Left | AnchorStyles.Right,
        BorderStyle = BorderStyle.None, Margin = new Padding(0), PlaceholderText = "Enter an SRN address or website" };
    private readonly Label identity = new() { AutoSize = true, Anchor = AnchorStyles.Left, Margin = new Padding(0, 0, 8, 0), Padding = new Padding(5, 2, 5, 2), UseMnemonic = false, Visible = false };
    private readonly ToolTip tips = new();
    private readonly Button back;
    private readonly Button forward;
    private string pageAddress = "";
    private string badge = "";
    private ChromeColors colors = ChromeColors.Windows();

    public event Action<string>? AddressEntered;

    public BrowserToolbar(Action goBack, Action goForward, Action reload, Action home, Action newTab, Action closeTab, Action wallet)
    {
        AutoScaleDimensions = new SizeF(96, 96);
        AutoScaleMode = AutoScaleMode.Dpi;
        Dock = DockStyle.Top;
        AutoSize = true;
        AutoSizeMode = AutoSizeMode.GrowAndShrink;
        Controls.Add(row);
        back = AddButton(0, "←", "Back (Alt+Left)", goBack);
        forward = AddButton(1, "→", "Forward (Alt+Right)", goForward);
        AddButton(2, "↻", "Reload (Ctrl+R)", reload);
        AddButton(3, "⌂", "Home", home);
        row.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
        row.Controls.Add(field, 4, 0);
        field.ColumnStyles.Add(new ColumnStyle(SizeType.AutoSize));
        field.ColumnStyles.Add(new ColumnStyle(SizeType.Percent, 100));
        field.Controls.Add(identity, 0, 0);
        field.Controls.Add(address, 1, 0);
        AddButton(5, "+", "New tab (Ctrl+T)", newTab);
        AddButton(6, "×", "Close tab (Ctrl+W)", closeTab);
        AddButton(7, "Wallet", "Open Lattice wallet", wallet);
        field.Paint += (_, e) =>
        {
            Rectangle bounds = field.ClientRectangle;
            bounds.Inflate(-1, -1);
            if (bounds.Width < 2 || bounds.Height < 2) return;
            e.Graphics.SmoothingMode = SmoothingMode.AntiAlias;
            using var shape = ChromeColors.Rounded(bounds, LogicalToDeviceUnits(8));
            using var fill = new SolidBrush(colors.Field);
            using var edge = new Pen(address.Focused ? colors.Accent : colors.Border, LogicalToDeviceUnits(1));
            e.Graphics.FillPath(fill, shape);
            e.Graphics.DrawPath(edge, shape);
        };
        address.GotFocus += (_, _) => RefreshBadge();
        address.LostFocus += (_, _) =>
        {
            address.Text = pageAddress;
            RefreshBadge();
        };
        address.TextChanged += (_, _) => RefreshBadge();
        address.KeyDown += (_, e) =>
        {
            if (e.KeyCode != Keys.Enter) return;
            e.SuppressKeyPress = true;
            AddressEntered?.Invoke(address.Text);
        };
        ApplyTheme(colors);
    }

    private Button AddButton(int column, string text, string description, Action action)
    {
        var button = new Button { Text = text, AccessibleName = description, MinimumSize = new Size(34, 32),
            AutoSize = true, AutoSizeMode = AutoSizeMode.GrowAndShrink, FlatStyle = FlatStyle.Flat, Margin = new Padding(1, 0, 1, 0) };
        button.FlatAppearance.BorderSize = 0;
        tips.SetToolTip(button, description);
        button.Click += (_, _) => action();
        row.ColumnStyles.Add(new ColumnStyle(SizeType.AutoSize));
        row.Controls.Add(button, column, 0);
        return button;
    }

    public void ShowPage(string currentUrl, string? verifiedDocumentUrl, string? verifiedPeer,
        bool canGoBack, bool canGoForward, bool loaded, bool force)
    {
        back.Enabled = canGoBack;
        forward.Enabled = canGoForward;
        pageAddress = SrnAddress.Display(currentUrl);
        bool verified = loaded && SrnAddress.IsSrn(currentUrl) && currentUrl == verifiedDocumentUrl && !string.IsNullOrEmpty(verifiedPeer);
        badge = verified ? "SRN verified" : loaded && currentUrl.StartsWith("https://", StringComparison.OrdinalIgnoreCase) ? "HTTPS"
            : currentUrl.StartsWith("http://", StringComparison.OrdinalIgnoreCase) ? "HTTP" : "";
        identity.Text = badge;
        identity.BackColor = verified ? colors.Accent : colors.Field;
        identity.ForeColor = verified ? colors.OnAccent : colors.Text;
        tips.SetToolTip(identity, verified ? "Verified server ID: " + verifiedPeer : badge);
        if (force || !address.Focused) address.Text = pageAddress;
        RefreshBadge();
    }

    private void RefreshBadge()
    {
        identity.Visible = !address.Focused && pageAddress == address.Text && badge.Length > 0;
        field.Invalidate();
    }

    public void FocusAddress()
    {
        address.Focus();
        address.SelectAll();
    }

    internal void ApplyTheme(ChromeColors theme)
    {
        colors = theme;
        BackColor = row.BackColor = field.BackColor = theme.Surface;
        ForeColor = address.ForeColor = theme.Text;
        address.BackColor = theme.Field;
        foreach (var button in row.Controls.OfType<Button>())
        {
            button.BackColor = theme.Surface;
            button.ForeColor = theme.Text;
            button.FlatAppearance.MouseOverBackColor = theme.Hover;
            button.FlatAppearance.MouseDownBackColor = theme.Border;
        }
        field.Invalidate();
    }

    protected override void Dispose(bool disposing)
    {
        if (disposing) tips.Dispose();
        base.Dispose(disposing);
    }
}
