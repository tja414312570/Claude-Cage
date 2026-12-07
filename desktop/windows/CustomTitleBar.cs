using System.ComponentModel;
using System.Drawing.Drawing2D;
using System.Runtime.InteropServices;

namespace Cage.Windows;

internal static class CustomWindowFrame
{
    private const int WmNcCalcSize = 0x0083;
    private const int WmNcHitTest = 0x0084;
    private const int HtClient = 1;
    private const int HtLeft = 10;
    private const int HtRight = 11;
    private const int HtTop = 12;
    private const int HtTopLeft = 13;
    private const int HtTopRight = 14;
    private const int HtBottom = 15;
    private const int HtBottomLeft = 16;
    private const int HtBottomRight = 17;

    private const int SmCxSizeFrame = 32;
    private const int SmCySizeFrame = 33;
    private const int SmCxPaddedBorder = 92;
    private const int DwmWindowCornerPreference = 33;
    private const int DwmCornerRound = 2;

    [StructLayout(LayoutKind.Sequential)]
    private struct RECT
    {
        public int Left;
        public int Top;
        public int Right;
        public int Bottom;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct NCCALCSIZE_PARAMS
    {
        public RECT Rgrc0;
        public RECT Rgrc1;
        public RECT Rgrc2;
        public IntPtr Lppos;
    }

    [StructLayout(LayoutKind.Sequential)]
    private struct MARGINS
    {
        public int Left;
        public int Right;
        public int Top;
        public int Bottom;
    }

    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool IsZoomed(IntPtr hWnd);

    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool SetWindowPos(IntPtr hWnd, IntPtr hWndInsertAfter, int x, int y, int cx, int cy, uint flags);

    internal delegate void BaseWndProc(ref Message m);

    private static readonly IntPtr HwndTopmost = new(-1);
    private static readonly IntPtr HwndNoTopmost = new(-2);
    private const uint SwpNosize = 0x0001;
    private const uint SwpNomove = 0x0002;
    private const uint SwpNoactivate = 0x0010;
    private const uint SwpShowwindow = 0x0040;

    internal static void SetTopMost(IntPtr hwnd, bool topmost)
    {
        if (hwnd == IntPtr.Zero) return;
        uint flags = SwpNomove | SwpNosize | SwpShowwindow | (topmost ? 0u : SwpNoactivate);
        _ = SetWindowPos(hwnd, topmost ? HwndTopmost : HwndNoTopmost, 0, 0, 0, 0, flags);
    }

    [DllImport("user32.dll")]
    private static extern int GetSystemMetricsForDpi(int nIndex, uint dpi);

    [DllImport("user32.dll")]
    private static extern uint GetDpiForWindow(IntPtr hWnd);

    [DllImport("dwmapi.dll")]
    private static extern int DwmExtendFrameIntoClientArea(IntPtr hWnd, ref MARGINS pMarInset);

    [DllImport("dwmapi.dll")]
    private static extern int DwmSetWindowAttribute(IntPtr hwnd, int attr, ref int attrValue, int attrSize);

    internal static void ApplyFrame(IntPtr hwnd, WindowChrome chrome)
    {
        chrome.Apply(hwnd, null);
        if (OperatingSystem.IsWindowsVersionAtLeast(10, 0, 22000))
        {
            int corner = DwmCornerRound;
            _ = DwmSetWindowAttribute(hwnd, DwmWindowCornerPreference, ref corner, sizeof(int));
        }
        var margins = new MARGINS { Bottom = 1 };
        _ = DwmExtendFrameIntoClientArea(hwnd, ref margins);
    }

    internal static bool HandleWndProc(Form form, ref Message m, BaseWndProc callBase)
    {
        if (m.Msg == WmNcCalcSize && m.WParam != IntPtr.Zero)
        {
            if (IsZoomed(form.Handle))
            {
                var p = Marshal.PtrToStructure<NCCALCSIZE_PARAMS>(m.LParam);
                uint dpi = Math.Max(96u, GetDpiForWindow(form.Handle));
                int pad = GetSystemMetricsForDpi(SmCxPaddedBorder, dpi);
                int fx = GetSystemMetricsForDpi(SmCxSizeFrame, dpi) + pad;
                int fy = GetSystemMetricsForDpi(SmCySizeFrame, dpi) + pad;
                p.Rgrc0.Left += fx;
                p.Rgrc0.Right -= fx;
                p.Rgrc0.Top += fy;
                p.Rgrc0.Bottom -= fy;
                Marshal.StructureToPtr(p, m.LParam, false);
            }
            m.Result = IntPtr.Zero;
            return true;
        }

        if (m.Msg == WmNcHitTest)
        {
            callBase(ref m);
            if (m.Result == (IntPtr)HtClient && form.WindowState == FormWindowState.Normal)
            {
                int raw = unchecked((int)(long)m.LParam);
                int sx = (short)(raw & 0xFFFF);
                int sy = (short)((raw >> 16) & 0xFFFF);
                var pt = form.PointToClient(new Point(sx, sy));
                int border = Math.Max(6, form.LogicalToDeviceUnits(6));
                bool left = pt.X < border;
                bool right = pt.X >= form.ClientSize.Width - border;
                bool top = pt.Y < border;
                bool bottom = pt.Y >= form.ClientSize.Height - border;
                if (top && left) m.Result = (IntPtr)HtTopLeft;
                else if (top && right) m.Result = (IntPtr)HtTopRight;
                else if (bottom && left) m.Result = (IntPtr)HtBottomLeft;
                else if (bottom && right) m.Result = (IntPtr)HtBottomRight;
                else if (left) m.Result = (IntPtr)HtLeft;
                else if (right) m.Result = (IntPtr)HtRight;
                else if (top) m.Result = (IntPtr)HtTop;
                else if (bottom) m.Result = (IntPtr)HtBottom;
            }
            return true;
        }

        return false;
    }

    internal static (Bitmap? Bitmap, Icon? Icon) DecodePngIcon(string? dataUrl)
    {
        const string prefix = "data:image/png;base64,";
        if (string.IsNullOrWhiteSpace(dataUrl) || !dataUrl.StartsWith(prefix, StringComparison.Ordinal))
            return (null, null);
        var b64 = dataUrl[prefix.Length..];
        if (b64.Length > 700_000) return (null, null);
        try
        {
            var raw = Convert.FromBase64String(b64);
            using var ms = new MemoryStream(raw);
            using var decoded = new Bitmap(ms);
            var bmp = new Bitmap(decoded);
            var hIcon = bmp.GetHicon();
            try
            {
                using var temp = Icon.FromHandle(hIcon);
                var cloned = (Icon)temp.Clone();
                return (bmp, cloned);
            }
            finally
            {
                _ = DestroyIcon(hIcon);
            }
        }
        catch
        {
            return (null, null);
        }
    }

    [DllImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool DestroyIcon(IntPtr hIcon);
}

internal enum CaptionGlyph
{
    Pin,
    Minimize,
    Maximize,
    Close,
}

internal sealed class CaptionButton : Button
{
    private readonly CaptionGlyph glyph;
    private bool hovered;
    private bool pressed;
    private bool activeState;
    private bool maximizedState;
    private MenuPalette palette;

    internal CaptionButton(CaptionGlyph glyph, MenuPalette palette)
    {
        this.glyph = glyph;
        this.palette = palette;
        FlatStyle = FlatStyle.Flat;
        FlatAppearance.BorderSize = 0;
        TabStop = false;
        SetStyle(ControlStyles.UserPaint | ControlStyles.AllPaintingInWmPaint | ControlStyles.OptimizedDoubleBuffer | ControlStyles.Selectable, true);
        SetStyle(ControlStyles.Selectable, false);
        AccessibleRole = AccessibleRole.PushButton;
    }

    [DesignerSerializationVisibility(DesignerSerializationVisibility.Hidden)]
    internal bool ActiveState
    {
        get => activeState;
        set { if (activeState != value) { activeState = value; Invalidate(); } }
    }

    [DesignerSerializationVisibility(DesignerSerializationVisibility.Hidden)]
    internal bool MaximizedState
    {
        get => maximizedState;
        set { if (maximizedState != value) { maximizedState = value; Invalidate(); } }
    }

    internal void UpdatePalette(MenuPalette next)
    {
        palette = next;
        Invalidate();
    }

    protected override void OnMouseEnter(EventArgs e) { hovered = true; Invalidate(); base.OnMouseEnter(e); }
    protected override void OnMouseLeave(EventArgs e) { hovered = false; pressed = false; Invalidate(); base.OnMouseLeave(e); }
    protected override void OnMouseDown(MouseEventArgs e) { if (e.Button == MouseButtons.Left) { pressed = true; Invalidate(); } base.OnMouseDown(e); }
    protected override void OnMouseUp(MouseEventArgs e) { pressed = false; Invalidate(); base.OnMouseUp(e); }

    protected override void OnPaint(PaintEventArgs e)
    {
        var g = e.Graphics;
        g.SmoothingMode = SmoothingMode.AntiAlias;
        g.PixelOffsetMode = PixelOffsetMode.HighQuality;

        Color bg = palette.MenuBackground;
        Color fg = palette.MenuForeground;
        if (glyph == CaptionGlyph.Close)
        {
            if (pressed)
            {
                bg = palette.Dark ? ColorTranslator.FromHtml("#b2232c") : ColorTranslator.FromHtml("#c42b1c");
                fg = Color.White;
            }
            else if (hovered)
            {
                bg = ColorTranslator.FromHtml("#e81123");
                fg = Color.White;
            }
            else
            {
                fg = palette.IconMuted;
            }
        }
        else if (glyph == CaptionGlyph.Pin && activeState)
        {
            var accent = palette.Dark ? ColorTranslator.FromHtml("#9d86ff") : ColorTranslator.FromHtml("#6d4aff");
            bg = pressed ? WindowChrome.Mix(palette.MenuBackground, accent, 0.28)
               : hovered ? WindowChrome.Mix(palette.MenuBackground, accent, 0.22)
               : WindowChrome.Mix(palette.MenuBackground, accent, 0.14);
            fg = accent;
        }
        else
        {
            if (pressed) bg = palette.Pressed;
            else if (hovered) bg = palette.Hover;
            fg = hovered || pressed ? palette.MenuForeground : palette.IconMuted;
        }

        using (var fill = new SolidBrush(bg))
            g.FillRectangle(fill, ClientRectangle);

        float scale = Math.Max(1f, DeviceDpi / 96f);
        float cx = Width / 2f;
        float cy = Height / 2f;

        if (glyph == CaptionGlyph.Pin)
        {
            DrawPin(g, cx, cy, scale, fg, activeState);
            return;
        }

        using var pen = new Pen(fg, Math.Max(1f, 1.15f * scale)) { StartCap = LineCap.Round, EndCap = LineCap.Round };
        float arm = 4.5f * scale;
        switch (glyph)
        {
            case CaptionGlyph.Minimize:
                g.DrawLine(pen, cx - arm, cy, cx + arm, cy);
                break;
            case CaptionGlyph.Maximize:
                if (maximizedState)
                {
                    float offset = 2.0f * scale;
                    float box = 7.5f * scale;
                    g.DrawRectangle(pen, cx - box / 2f + offset, cy - box / 2f - offset, box, box);
                    using var cover = new SolidBrush(bg);
                    g.FillRectangle(cover, cx - box / 2f - offset / 2f, cy - box / 2f + offset / 2f, box, box);
                    g.DrawRectangle(pen, cx - box / 2f - offset / 2f, cy - box / 2f + offset / 2f, box, box);
                }
                else
                {
                    float box = 9f * scale;
                    g.DrawRectangle(pen, cx - box / 2f, cy - box / 2f, box, box);
                }
                break;
            case CaptionGlyph.Close:
                g.DrawLine(pen, cx - arm, cy - arm, cx + arm, cy + arm);
                g.DrawLine(pen, cx + arm, cy - arm, cx - arm, cy + arm);
                break;
        }
    }

    private static void DrawPin(Graphics g, float cx, float cy, float scale, Color fg, bool pinned)
    {
        var state = g.Save();
        g.TranslateTransform(cx, cy);
        if (!pinned) g.RotateTransform(40f);

        using var pen = new Pen(fg, Math.Max(1.1f, 1.25f * scale)) { LineJoin = LineJoin.Round, StartCap = LineCap.Round, EndCap = LineCap.Round };
        using var fill = new SolidBrush(fg);

        // Classic Windows-style thumbtack: head bar, flared body, base brim, needle.
        var body = new PointF[]
        {
            new(-2.8f * scale, -4.8f * scale),
            new(2.8f * scale, -4.8f * scale),
            new(2.0f * scale, -1.0f * scale),
            new(3.8f * scale, 1.3f * scale),
            new(-3.8f * scale, 1.3f * scale),
            new(-2.0f * scale, -1.0f * scale),
        };
        if (pinned)
            g.FillPolygon(fill, body);
        g.DrawPolygon(pen, body);
        g.DrawLine(pen, 0f, 1.3f * scale, 0f, 5.6f * scale);
        g.Restore(state);
    }
}

internal sealed class CustomTitleBar : Panel
{
    private const int WmNcLButtonDown = 0x00A1;
    private const int HtCaption = 2;

    private readonly Form owner;
    private readonly PictureBox iconBox;
    private readonly Label titleLabel;
    private readonly CaptionButton pinButton;
    private readonly CaptionButton minButton;
    private readonly CaptionButton maxButton;
    private readonly CaptionButton closeButton;
    private readonly ToolTip tips = new();
    private WindowChrome chrome;
    private Bitmap? customIconBitmap;
    private bool canPin;
    private bool hasIcon;

    internal CustomTitleBar(Form owner, WindowChrome chrome, bool canPin, Bitmap? customIconBitmap = null)
    {
        this.owner = owner;
        this.chrome = chrome;
        this.canPin = canPin;
        this.customIconBitmap = customIconBitmap;

        DoubleBuffered = true;

        iconBox = new PictureBox
        {
            SizeMode = PictureBoxSizeMode.Zoom,
            Size = owner.LogicalToDeviceUnits(new Size(16, 16)),
            Margin = Padding.Empty,
            BackColor = Color.Transparent,
        };
        titleLabel = new Label
        {
            AutoEllipsis = true,
            TextAlign = ContentAlignment.MiddleLeft,
            Text = owner.Text,
            BackColor = Color.Transparent,
            Font = new Font(SystemFonts.CaptionFont?.FontFamily ?? SystemFonts.MessageBoxFont!.FontFamily, 9.5f, FontStyle.Regular),
        };

        var palette = chrome.Palette;
        pinButton = new CaptionButton(CaptionGlyph.Pin, palette);
        minButton = new CaptionButton(CaptionGlyph.Minimize, palette) { AccessibleName = InterfaceLanguage.Text("最小化") };
        maxButton = new CaptionButton(CaptionGlyph.Maximize, palette) { AccessibleName = InterfaceLanguage.Text("最大化") };
        closeButton = new CaptionButton(CaptionGlyph.Close, palette) { AccessibleName = InterfaceLanguage.Text("关闭") };

        tips.SetToolTip(minButton, InterfaceLanguage.Text("最小化"));
        tips.SetToolTip(closeButton, InterfaceLanguage.Text("关闭"));

        pinButton.Click += (_, _) =>
        {
            if (!this.canPin) return;
            bool next = !owner.TopMost;
            owner.TopMost = next;
            if (next)
            {
                owner.BringToFront();
                owner.Activate();
            }
            if (owner.IsHandleCreated) CustomWindowFrame.SetTopMost(owner.Handle, next);
            SyncTopMost(next);
        };
        minButton.Click += (_, _) => owner.WindowState = FormWindowState.Minimized;
        maxButton.Click += (_, _) => ToggleMaximize();
        closeButton.Click += (_, _) => owner.Close();

        MouseDown += StartDragOrMaximize;
        iconBox.MouseDown += StartDragOrMaximize;
        titleLabel.MouseDown += StartDragOrMaximize;

        owner.TextChanged += (_, _) => titleLabel.Text = owner.Text;
        owner.SizeChanged += (_, _) => SyncWindowStateGlyph();
        owner.Shown += (_, _) => LayoutChildren();

        Controls.Add(iconBox);
        Controls.Add(titleLabel);
        Controls.Add(pinButton);
        Controls.Add(minButton);
        Controls.Add(maxButton);
        Controls.Add(closeButton);

        Dock = DockStyle.Top;
        Height = owner.LogicalToDeviceUnits(34);
        Padding = new Padding(owner.LogicalToDeviceUnits(10), 0, 0, 0);

        SyncIconImage();
        SetCanPin(canPin);
        SyncTopMost(owner.TopMost);
        SyncWindowStateGlyph();
        ApplyChrome(chrome);
        LayoutChildren();
    }

    internal void ApplyChrome(WindowChrome nextChrome)
    {
        chrome = nextChrome;
        var p = nextChrome.Palette;
        BackColor = p.MenuBackground;
        titleLabel.ForeColor = p.MenuForeground;
        pinButton.UpdatePalette(p);
        minButton.UpdatePalette(p);
        maxButton.UpdatePalette(p);
        closeButton.UpdatePalette(p);
        Invalidate();
    }

    internal void SetCanPin(bool enabled)
    {
        canPin = enabled;
        pinButton.Visible = enabled;
        if (!enabled && owner.TopMost)
        {
            owner.TopMost = false;
            if (owner.IsHandleCreated) CustomWindowFrame.SetTopMost(owner.Handle, false);
        }
        SyncTopMost(owner.TopMost);
        LayoutChildren();
    }

    internal void SetIconBitmap(Bitmap? next)
    {
        if (ReferenceEquals(customIconBitmap, next)) return;
        customIconBitmap?.Dispose();
        customIconBitmap = next;
        SyncIconImage();
    }

    internal void SyncTopMost(bool pinned)
    {
        pinButton.ActiveState = pinned;
        var label = pinned ? InterfaceLanguage.Text("取消置顶") : InterfaceLanguage.Text("置顶窗口");
        pinButton.AccessibleName = label;
        tips.SetToolTip(pinButton, label);
    }

    private void SyncIconImage()
    {
        if (customIconBitmap != null)
        {
            iconBox.Image = customIconBitmap;
            hasIcon = true;
            iconBox.Visible = true;
            LayoutChildren();
            return;
        }
        try
        {
            iconBox.Image?.Dispose();
            iconBox.Image = owner.Icon?.ToBitmap();
            hasIcon = iconBox.Image != null;
            iconBox.Visible = hasIcon;
        }
        catch
        {
            hasIcon = false;
            iconBox.Visible = false;
        }
        LayoutChildren();
    }

    private void SyncWindowStateGlyph()
    {
        bool max = owner.WindowState == FormWindowState.Maximized;
        maxButton.MaximizedState = max;
        var label = max ? InterfaceLanguage.Text("还原") : InterfaceLanguage.Text("最大化");
        maxButton.AccessibleName = label;
        tips.SetToolTip(maxButton, label);
    }

    protected override void OnResize(EventArgs eventargs)
    {
        base.OnResize(eventargs);
        LayoutChildren();
    }

    protected override void OnPaint(PaintEventArgs e)
    {
        base.OnPaint(e);
        using var linePen = new Pen(chrome.Palette.Separator, 1f);
        e.Graphics.DrawLine(linePen, 0, Height - 1, Width, Height - 1);
    }

    protected override void OnVisibleChanged(EventArgs e)
    {
        base.OnVisibleChanged(e);
        LayoutChildren();
    }

    private void LayoutChildren()
    {
        if (closeButton == null || maxButton == null || minButton == null || pinButton == null || iconBox == null || titleLabel == null)
            return;
        int h = Math.Max(28, Height);
        int btnW = owner.LogicalToDeviceUnits(42);
        int btnH = h - 1;
        int x = Width;
        foreach (var btn in new[] { closeButton, maxButton, minButton, pinButton })
        {
            if (btn == pinButton && !canPin) continue;
            x -= btnW;
            btn.SetBounds(x, 0, btnW, btnH);
        }
        int padLeft = owner.LogicalToDeviceUnits(10);
        int iconSz = owner.LogicalToDeviceUnits(16);
        int gap = owner.LogicalToDeviceUnits(8);
        int titleX = padLeft;
        if (hasIcon)
        {
            iconBox.SetBounds(padLeft, (h - iconSz) / 2, iconSz, iconSz);
            titleX = padLeft + iconSz + gap;
        }
        int titleW = Math.Max(24, x - titleX - gap);
        titleLabel.SetBounds(titleX, 0, titleW, btnH);
    }

    private void StartDragOrMaximize(object? sender, MouseEventArgs e)
    {
        if (e.Button != MouseButtons.Left) return;
        if (e.Clicks >= 2)
        {
            ToggleMaximize();
            return;
        }
        ReleaseCapture();
        _ = SendMessage(owner.Handle, WmNcLButtonDown, (IntPtr)HtCaption, IntPtr.Zero);
    }

    private void ToggleMaximize()
    {
        owner.WindowState = owner.WindowState == FormWindowState.Maximized
            ? FormWindowState.Normal
            : FormWindowState.Maximized;
    }

    protected override void Dispose(bool disposing)
    {
        if (disposing)
        {
            tips.Dispose();
            titleLabel.Font.Dispose();
            customIconBitmap?.Dispose();
            if (iconBox.Image != null && !ReferenceEquals(iconBox.Image, customIconBitmap))
                iconBox.Image.Dispose();
        }
        base.Dispose(disposing);
    }

    [DllImport("user32.dll")]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool ReleaseCapture();

    [DllImport("user32.dll")]
    private static extern IntPtr SendMessage(IntPtr hWnd, int msg, IntPtr wParam, IntPtr lParam);
}
