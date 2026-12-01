using System;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Threading;
using PaperplaneKit;
using static LemonPaperplane.UI;

namespace LemonPaperplane;

/// <summary>
/// 主窗口右下角的常驻卡片（docs/update.md 第 6 节，样式同提示条，不自动消失）：
/// App「新版本 x 已准备好」+ 说明一行 +「更新并重启」「稍后」；远程服务器升级中时显示「X 正在升级，完成后自动重连…」。
/// </summary>
public sealed class UpdateCard : PPView
{
    private readonly UpdateStore _store = UpdateStore.Shared;

    public UpdateCard()
    {
        Observe(_store, nameof(UpdateStore.App), nameof(UpdateStore.Server), nameof(UpdateStore.Upgrading), nameof(UpdateStore.Applying),
            nameof(UpdateStore.ShowReadyCard));
        Observe(AppModel.Shared, nameof(AppModel.Server));
        HorizontalAlignment = HorizontalAlignment.Right;
    }

    protected override UIElement Build()
    {
        if (_store.Upgrading is { } u && AppModel.Shared.Server?.Id == u.ServerId)
        {
            var detail = _store.Server is { State: UpdateState.Downloading } st ? UpdateStore.StateText(st) : null;
            return Card(new PPSpinner(M.Icon).Top().Margins(0, 1, 0, 0),
                Paragraph(L.T("server.update.inProgress", u.Name), Typo.BodyStrong),
                detail != null ? Text(detail, Typo.Small, ColorToken.TextSecondary) : null, null).Id("update.server.card");
        }
        if (!_store.ShowReadyCard || _store.App is not { } app) return Gap(0);
        var applying = _store.Applying;
        var buttons = HStack(M.Sm,
            new PPButton(applying ? L.T("update.state.applying") : L.T("update.restartNow"), _store.ApplyApp, icon: "rotate-cw",
                kind: PPButtonKind.Primary, size: PPButtonSize.Small, busy: applying).Id("update.restart"),
            applying ? null : new PPButton(L.T("update.later"), _store.Dismiss, size: PPButtonSize.Small).Id("update.later"));
        var notes = UpdateStore.Notes(app);
        UIElement? notesText = null;
        if (notes != null)
        {
            var t = Text(notes, Typo.Small, ColorToken.TextSecondary);
            t.TextTrimming = TextTrimming.CharacterEllipsis;
            t.ToolTip = notes;
            notesText = t;
        }
        return Card(new PPIcon("download", M.Icon, ColorToken.Accent).Top().Margins(0, 1, 0, 0),
            Paragraph(L.T("update.ready.title", app.LatestVersion), Typo.BodyStrong).Id("update.title"),
            notesText, buttons.Margins(0, M.Xs, 0, 0)).Id("update.card");
    }

    private static UIElement Card(UIElement icon, UIElement title, UIElement? detail, UIElement? actions)
    {
        var text = VStack(M.Xxs, title, detail, actions);
        text.Align = CrossAlign.Start;
        text.Shrink();
        var row = HStack(M.Md, icon, text.Flex());
        row.Align = CrossAlign.Start;
        var box = new Border { Padding = new Thickness(M.Md), CornerRadius = new CornerRadius(M.RadiusLG), BorderThickness = new Thickness(1), Child = row, SnapsToDevicePixels = true }
            .Bg(ColorToken.BgElevated).Outline(ColorToken.Border);
        var shadow = new Border { CornerRadius = new CornerRadius(M.RadiusLG) }.Bg(ColorToken.BgElevated).Shadow(ShadowToken.Toast);
        var g = new Grid { Width = 340 };
        g.Children.Add(shadow);
        g.Children.Add(box);
        return g;
    }
}

/// <summary>设置 → 通用下面的「更新」（docs/update.md 第 6 节）：当前版本、状态、上次检查、检查更新、更新并重启、自动检查开关。总是这台电脑上的 App。</summary>
public sealed class UpdateSection : PPView
{
    /// <summary>设置页里「更新」分组的锚点（自动化 ID）。</summary>
    public const string Anchor = "settings.update";

    private readonly UpdateStore _store = UpdateStore.Shared;
    private readonly AppModel _model = AppModel.Shared;

    public UpdateSection()
    {
        Observe(_store, nameof(UpdateStore.App), nameof(UpdateStore.Checking), nameof(UpdateStore.Applying));
        Observe(_model, nameof(AppModel.LocalInfo), nameof(AppModel.Server));
        Observe(_model.Data, nameof(DataStore.Settings));
    }

    /// <summary>托盘「检查更新…」：打开设置、滚到「更新」，并马上检查。</summary>
    public static void OpenAndCheck()
    {
        AppModel.Shared.Nav.Page = NavPage.SettingsPage;
        MainWindow.Current?.ShowMainWindow();
        Application.Current.Dispatcher.BeginInvoke(new Action(() =>
        {
            if (MainWindow.Current is { } w && UIFind.ById(w, Anchor) is { } el) el.BringIntoView(new Rect(0, 0, 1, 1));
        }), DispatcherPriority.ContextIdle);
        UpdateStore.Shared.CheckApp();
    }

    protected override UIElement Build()
    {
        var st = _store.App;
        var current = st?.Current is { Length: > 0 } c ? c : _model.LocalInfo?.Version ?? "-";
        var state = st == null ? "" : UpdateStore.StateText(st);
        // 不能自动升级（开发构建等）：有新版本时状态后面再说明原因
        var reason = st is { Supported: false, Reason.Length: > 0 } && st.State != UpdateState.Idle && st.State != UpdateState.UpToDate && st.State != UpdateState.Error ? st.Reason : null;
        var info = VStack(2,
            Text(L.T("update.version", current), Typo.BodyStrong).Id("update.version"),
            state.Length > 0 ? Paragraph(state, Typo.Small, st!.State == UpdateState.Error ? ColorToken.Danger : ColorToken.TextSecondary).Id("update.state") : null,
            reason != null ? Paragraph(reason, Typo.Small, ColorToken.TextTertiary) : null,
            st?.CheckedAt is { } at ? Text(L.T("update.lastChecked", VCSDate.Short(at)), Typo.Small, ColorToken.TextTertiary) : null);
        info.Align = CrossAlign.Start;
        var checking = _store.Checking || st?.State == UpdateState.Checking;
        var top = HStack(M.Md, info.Flex(),
            st is { IsReady: true } ? new PPButton(_store.Applying ? L.T("update.state.applying") : L.T("update.restartNow"), _store.ApplyApp, icon: "rotate-cw",
                kind: PPButtonKind.Primary, size: PPButtonSize.Small, busy: _store.Applying).Id("settings.update.restart") : null,
            new PPButton(L.T("update.check"), _store.CheckApp, icon: "refresh-cw", size: PPButtonSize.Small, busy: checking)
                .Disabled(st == null || _store.Applying).Id("settings.update.check"));
        top.Align = CrossAlign.Start;
        var auto = new PPSwitch(Bind.Of(() => _model.UiSettings?.AutoUpdate ?? st?.Auto ?? true, SetAuto)).Id("settings.update.auto");
        return SettingsPage.Section(L.T("update.section"), null,
            top,
            new PPDivider(subtle: true),
            SettingsPage.SettingRow(L.T("update.auto"), auto, L.T("update.auto.info"))).Id(Anchor);
    }

    /// <summary>自动检查是这台电脑的设置：写本机内核（连着远程服务器时也不改服务器的）。</summary>
    private async void SetAuto(bool v)
    {
        try
        {
            if (_model.IsRemote) await _model.UpdateUiSettings(Json.Object(("autoUpdate", v)));
            else _model.ApplySettings(await _model.Client().UpdateSettingsAsync(Json.Object(("autoUpdate", v))));
        }
        catch (Exception e)
        {
            _model.Toasts.Error(e, L.T("settings.saveFailed"));
        }
        Invalidate();
    }
}

/// <summary>按自动化 ID 在可视树里找元素（滚动到设置分组用）。</summary>
internal static class UIFind
{
    public static FrameworkElement? ById(DependencyObject root, string id)
    {
        if (root is FrameworkElement fe && System.Windows.Automation.AutomationProperties.GetAutomationId(fe) == id) return fe;
        var n = System.Windows.Media.VisualTreeHelper.GetChildrenCount(root);
        for (var i = 0; i < n; i++)
            if (ById(System.Windows.Media.VisualTreeHelper.GetChild(root, i), id) is { } hit) return hit;
        return null;
    }
}
