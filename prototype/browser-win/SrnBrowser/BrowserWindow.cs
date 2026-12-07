using System.Drawing.Drawing2D;
using System.Runtime.InteropServices;
using Microsoft.Web.WebView2.Core;
using SrnBrowser.Core;

namespace SrnBrowser;

internal sealed partial class BrowserWindow : Form
{
    private readonly TabControl tabs = new() { Dock = DockStyle.Fill, DrawMode = TabDrawMode.OwnerDrawFixed,
        SizeMode = TabSizeMode.Fixed, AccessibleName = "Tabs", ShowToolTips = true };
    private readonly BrowserToolbar toolbar;
    private readonly ToolStripStatusLabel bridgeStatus = new("Connecting to SRN…");
    private readonly CancellationTokenSource closing = new();
    private Bridge? bridge;
    private ChromeColors colors = ChromeColors.Windows();
    private int hoveredTab = -1;

    private sealed class TabVisual
    {
        internal ulong? Loading;
        internal int IconVersion;
        internal Bitmap? Icon;
    }

    public BrowserWindow()
    {
        Text = "SRN Browser";
        AutoScaleDimensions = new SizeF(96, 96);
        AutoScaleMode = AutoScaleMode.Dpi;
        MinimumSize = new Size(640, 420);
        ClientSize = new Size(1100, 760);
        StartPosition = FormStartPosition.CenterScreen;
        Icon = Icon.ExtractAssociatedIcon(Application.ExecutablePath);
        toolbar = new BrowserToolbar(Back, Forward, Reload, () => Navigate(SrnAddress.StartUrl),
            () => OpenTab(SrnAddress.StartUrl), () => CloseTab(tabs.SelectedTab), () => Navigate(Wallet.Home));
        toolbar.AddressEntered += input => Navigate(SrnAddress.AddressBarUrl(input));
        var status = new StatusStrip { SizingGrip = false, RenderMode = ToolStripRenderMode.System };
        status.Items.Add(bridgeStatus);
        Controls.Add(tabs);
        Controls.Add(toolbar);
        Controls.Add(status);
        tabs.DrawItem += DrawTab;
        tabs.MouseMove += (_, e) =>
        {
            int over = -1;
            for (int i = 0; i < tabs.TabCount; i++)
                if (tabs.GetTabRect(i).Contains(e.Location)) { over = i; break; }
            SetHoveredTab(over);
        };
        tabs.MouseLeave += (_, _) => SetHoveredTab(-1);
        tabs.HandleCreated += (_, _) => StyleTabStrip();
        tabs.DpiChangedAfterParent += (_, _) => SizeTabStrip();
        tabs.SelectedIndexChanged += (_, _) => UpdateChrome(true);
        tabs.MouseDown += (_, e) =>
        {
            if (e.Button != MouseButtons.Middle) return;
            for (int i = 0; i < tabs.TabCount; i++)
            {
                if (!tabs.GetTabRect(i).Contains(e.Location)) continue;
                CloseTab(tabs.TabPages[i]);
                break;
            }
        };
    }

    private void SizeTabStrip() => tabs.ItemSize = tabs.LogicalToDeviceUnits(new Size(158, 33));

    private void StyleTabStrip()
    {
        SizeTabStrip();
        SetWindowTheme(tabs.Handle, colors.Dark ? "DarkMode_Explorer" : null, null);
        tabs.Invalidate();
    }

    protected override void OnHandleCreated(EventArgs e)
    {
        base.OnHandleCreated(e);
        ApplyWindowsTheme();
    }

    protected override void WndProc(ref Message m)
    {
        base.WndProc(ref m);
        // WM_SETTINGCHANGE and WM_SYSCOLORCHANGE cover app theme and contrast changes.
        if ((m.Msg == 0x001a || m.Msg == 0x0015) && IsHandleCreated && toolbar != null) ApplyWindowsTheme();
    }

    private void ApplyWindowsTheme()
    {
        colors = ChromeColors.Windows();
        BackColor = colors.Surface;
        toolbar.ApplyTheme(colors);
        if (bridgeStatus.Owner is { } status)
        {
            status.BackColor = colors.Surface;
            status.ForeColor = colors.Text;
        }
        int dark = colors.Dark ? 1 : 0;
        DwmSetWindowAttribute(Handle, 20, ref dark, sizeof(int));
        if (tabs.IsHandleCreated) StyleTabStrip();
        UpdateChrome();
    }

    [DllImport("dwmapi.dll")]
    private static extern int DwmSetWindowAttribute(IntPtr hwnd, int attribute, ref int value, int size);

    [DllImport("uxtheme.dll", CharSet = CharSet.Unicode, ExactSpelling = true)]
    private static extern int SetWindowTheme(IntPtr hwnd, string? subApp, string? subIdList);

    private void SetHoveredTab(int index)
    {
        if (hoveredTab == index) return;
        int old = hoveredTab;
        hoveredTab = index;
        if (old >= 0 && old < tabs.TabCount) tabs.Invalidate(tabs.GetTabRect(old));
        if (index >= 0) tabs.Invalidate(tabs.GetTabRect(index));
    }

    private void DrawTab(object? sender, DrawItemEventArgs e)
    {
        if (e.Index < 0 || e.Index >= tabs.TabCount) return;
        var page = tabs.TabPages[e.Index];
        var visual = page.Tag as TabVisual;
        bool selected = e.Index == tabs.SelectedIndex;
        var rect = e.Bounds;
        using var strip = new SolidBrush(colors.Strip);
        e.Graphics.FillRectangle(strip, rect);
        rect.Inflate(-LogicalToDeviceUnits(2), -LogicalToDeviceUnits(2));
        e.Graphics.SmoothingMode = SmoothingMode.AntiAlias;
        using var shape = ChromeColors.Rounded(rect, LogicalToDeviceUnits(8));
        using var fill = new SolidBrush(selected ? colors.Field : hoveredTab == e.Index ? colors.Hover : colors.Strip);
        e.Graphics.FillPath(fill, shape);
        if (selected)
        {
            using var outline = new Pen(tabs.Focused ? colors.Accent : colors.Border);
            e.Graphics.DrawPath(outline, shape);
        }
        rect.Inflate(-LogicalToDeviceUnits(9), 0);
        if (visual?.Icon is { } icon)
        {
            int side = LogicalToDeviceUnits(16);
            e.Graphics.DrawImage(icon, rect.Left, rect.Top + (rect.Height - side) / 2, side, side);
            int inset = side + LogicalToDeviceUnits(6);
            rect.X += inset;
            rect.Width -= inset;
        }
        string title = visual?.Loading != null ? "Loading…" : page.Text.Replace("&&", "&");
        TextRenderer.DrawText(e.Graphics, title, tabs.Font, rect, colors.Text, TextFormatFlags.SingleLine |
            TextFormatFlags.EndEllipsis | TextFormatFlags.VerticalCenter | TextFormatFlags.NoPrefix);
    }

    private void AttachTabChrome(BrowserTab tab, CoreWebView2 core)
    {
        var visual = new TabVisual();
        tab.Tag = visual;
        void Redraw()
        {
            int index = tabs.TabPages.IndexOf(tab);
            if (index >= 0) tabs.Invalidate(tabs.GetTabRect(index));
        }
        core.NavigationStarting += (_, args) =>
        {
            if (args.Cancel) return;
            visual.Loading = args.NavigationId;
            visual.IconVersion++;
            visual.Icon?.Dispose();
            visual.Icon = null;
            Redraw();
        };
        core.NavigationCompleted += (_, args) =>
        {
            if (visual.Loading == args.NavigationId) visual.Loading = null;
            Redraw();
        };
        core.FaviconChanged += async (_, _) =>
        {
            int version = ++visual.IconVersion;
            try
            {
                using var stream = await core.GetFaviconAsync(CoreWebView2FaviconImageFormat.Png);
                if (version != visual.IconVersion || tab.IsDisposed) return;
                Bitmap? next = null;
                if (stream != null && (!stream.CanSeek || stream.Length != 0))
                {
                    using var decoded = Image.FromStream(stream);
                    next = new Bitmap(decoded, new Size(32, 32));
                }
                visual.Icon?.Dispose();
                visual.Icon = next;
                Redraw();
            }
            catch (Exception ex) when (ex is ArgumentException or IOException or ExternalException or InvalidOperationException)
            {
                // WebView2 can discard an icon stream when the document or tab closes.
            }
        };
        tab.TextChanged += (_, _) => { tab.ToolTipText = tab.Text.Replace("&&", "&"); Redraw(); };
        tab.Disposed += (_, _) => { visual.IconVersion++; visual.Icon?.Dispose(); };
    }

    private Task StartBridgeAsync() => bridgeSupervisor.RunAsync(ct =>
    {
        var root = AppContext.BaseDirectory;
        var (seed, id) = TestnetConfig.Load(Path.Combine(root, "testnet.conf"));
        return Bridge.StartAsync(Path.Combine(root, "srn.exe"), seed, id, ct, walletSettings: WalletSettings.Load());
    }, (active, error) =>
    {
        bridge = active;
        bridgeStatus.Text = active == null ? "Connecting to SRN… (retrying)" : "SRN bridge ready";
        bridgeStatus.ToolTipText = error ?? "";
    }, closing.Token);

    private void CloseTab(TabPage? page)
    {
        if (page == null) return;
        if (tabs.TabCount == 1) { Close(); return; }
        tabs.TabPages.Remove(page);
        page.Dispose();
    }

    protected override bool ProcessCmdKey(ref Message msg, Keys keyData)
    {
        if (HandleShortcut(keyData)) return true;
        return base.ProcessCmdKey(ref msg, keyData);
    }

    private bool HandleShortcut(Keys keyData)
    {
        if (!IsBrowserShortcut(keyData)) return false;
        if (keyData is >= (Keys.Control | Keys.D1) and <= (Keys.Control | Keys.D9))
        {
            int index = keyData == (Keys.Control | Keys.D9) ? tabs.TabCount - 1 : keyData - (Keys.Control | Keys.D1);
            if (index >= 0 && index < tabs.TabCount) tabs.SelectedIndex = index;
            return true;
        }
        switch (keyData)
        {
            case Keys.Control | Keys.Tab:
            case Keys.Control | Keys.Shift | Keys.Tab:
                if (tabs.TabCount > 0)
                {
                    int direction = (keyData & Keys.Shift) == 0 ? 1 : -1;
                    tabs.SelectedIndex = (tabs.SelectedIndex + direction + tabs.TabCount) % tabs.TabCount;
                }
                break;
            case Keys.Control | Keys.T: OpenTab(SrnAddress.StartUrl); break;
            case Keys.Control | Keys.W: CloseTab(tabs.SelectedTab); break;
            case Keys.Control | Keys.L: toolbar.FocusAddress(); break;
            case Keys.Control | Keys.R: Reload(); break;
            case Keys.Alt | Keys.Left: Back(); break;
            case Keys.Alt | Keys.Right: Forward(); break;
            default: return false;
        }
        return true;
    }

    private static bool IsBrowserShortcut(Keys key) => key is
        (Keys.Control | Keys.W) or (Keys.Control | Keys.T) or (Keys.Control | Keys.L) or (Keys.Control | Keys.R)
        or (Keys.Alt | Keys.Left) or (Keys.Alt | Keys.Right) or (Keys.Control | Keys.Tab)
        or (Keys.Control | Keys.Shift | Keys.Tab) or >= (Keys.Control | Keys.D1) and <= (Keys.Control | Keys.D9);

    protected override void OnFormClosed(FormClosedEventArgs e)
    {
        closing.Cancel();
        bridge?.Dispose();
        base.OnFormClosed(e);
    }
}
