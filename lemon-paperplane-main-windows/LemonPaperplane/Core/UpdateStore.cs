// 自动升级（docs/update.md 第 5、6 节）：App 自己的升级状态（appupdate.*）与当前远程服务器的升级状态（update.*）。
// 事件：连本机时 App 的状态在 update.changed；连远程时网关把本机的改名为 appupdate.changed 混进来，那条流里的 update.changed 是服务器的。
using System;
using System.Threading.Tasks;
using System.Windows;
using PaperplaneKit;

namespace LemonPaperplane;

/// <summary>升级状态与操作（只在 UI 线程使用）。</summary>
public sealed class UpdateStore : PPObservable
{
    public static readonly UpdateStore Shared = new();

    /// <summary>正在升级的远程服务器（升级期间连不上不当成错误，界面显示「正在升级」）。</summary>
    public sealed record ServerUpgrade(string ServerId, string Name, string FromVersion, string ToVersion);

    private UpdateStatus? _app;
    private UpdateStatus? _server;
    private ServerUpgrade? _upgrading;
    private string? _dismissed;
    private string? _notified;
    private bool _applying;
    private bool _checking;
    private bool _exiting;

    private UpdateStore() { }

    /// <summary>这台电脑上 App 自己的升级状态（旧内核没有升级功能时为 null）。</summary>
    public UpdateStatus? App { get => _app; private set => Set(ref _app, value); }

    /// <summary>当前远程服务器的升级状态（连本机、或服务器太旧时为 null）。</summary>
    public UpdateStatus? Server { get => _server; private set => Set(ref _server, value); }

    public ServerUpgrade? Upgrading { get => _upgrading; private set => Set(ref _upgrading, value); }

    /// <summary>本界面点了「更新并重启」：内核马上要退出，不要再去拉起 / 重连它。</summary>
    public bool Applying { get => _applying; private set => Set(ref _applying, value); }

    /// <summary>手动「检查更新」进行中（按钮转圈）。</summary>
    public bool Checking { get => _checking; private set => Set(ref _checking, value); }

    /// <summary>右下角「新版本已准备好」卡片：下好了、这一版没点过「稍后」。</summary>
    public bool ShowReadyCard => _app is { IsReady: true } a && (a.LatestVersion != _dismissed || _applying);

    /// <summary>当前远程服务器可以一键升级（没在升级中）。</summary>
    public bool ServerCanUpgrade => AppModel.Shared.IsRemote && _upgrading == null && _server is { CanUpgrade: true };

    // MARK: 状态

    /// <summary>连上（或重连）后取一次：App 的用本机内核取（连远程时经网关也会由本机处理），服务器的用当前客户端。</summary>
    public async Task Load(ApiClient api, bool remote, ApiClient? local)
    {
        try { SetApp(await (local ?? api).AppUpdateStatusAsync()); }
        catch { } // 旧内核没有升级功能
        if (!remote)
        {
            Server = null;
            return;
        }
        try { Server = await api.UpdateStatusAsync(); }
        catch { Server = null; }
    }

    /// <summary>收到 update.changed / appupdate.changed。</summary>
    public void OnEvent(string type, UpdateStatus s, bool remote)
    {
        if (type == EventType.AppUpdate || (type == EventType.Update && !remote)) SetApp(s);
        else if (type == EventType.Update && remote) Server = s;
    }

    /// <summary>换服务器：服务器的状态与升级中的标记清掉。</summary>
    public void ResetServer()
    {
        Server = null;
        Upgrading = null;
    }

    private void SetApp(UpdateStatus s)
    {
        App = s;
        Notify(nameof(ShowReadyCard));
        if (s.State == UpdateState.Applying)
        {
            // 内核开始应用新版本（本界面点的，或命令行 paperplane update）：升级程序会结束它并重新打开界面，这里先自己退出
            Exit();
            return;
        }
        if (_applying && s.State is UpdateState.Ready or UpdateState.Error && !string.IsNullOrEmpty(s.Error))
        {
            // 下载完后自动应用失败
            Applying = false;
            AppModel.Shared.Toasts.Show("error", L.T("update.restartNow"), s.Error);
        }
        if (s.IsReady && s.LatestVersion != _notified)
        {
            _notified = s.LatestVersion;
            if (MainWindow.Current is not { IsVisible: true } w || w.WindowState == WindowState.Minimized)
                Tray.Shared.Notify("info", L.T("update.ready.title", s.LatestVersion), Notes(s), () => MainWindow.Current?.ShowMainWindow());
        }
    }

    /// <summary>新版本说明（提交说明第一行）；没有时为 null。</summary>
    public static string? Notes(UpdateStatus s) =>
        s.Latest?.Notes is { Length: > 0 } n ? L.T("update.ready.notes", n.Split('\n')[0].Trim()) : null;

    /// <summary>状态文字（设置页、服务器行用）。</summary>
    public static string StateText(UpdateStatus s)
    {
        var v = s.LatestVersion;
        switch (s.State)
        {
            case UpdateState.Checking: return L.T("update.state.checking");
            case UpdateState.UpToDate: return L.T("update.state.uptodate");
            case UpdateState.Downloading: return L.T("update.state.downloading", v, Format.Fixed(s.Percent, 0));
            case UpdateState.Ready: return L.T("update.state.ready", v);
            case UpdateState.Applying: return L.T("update.state.applying");
            case UpdateState.Available: return L.T("update.state.available", v);
            case UpdateState.Error: return s.Error ?? "";
        }
        return !s.Supported && !string.IsNullOrEmpty(s.Reason) ? s.Reason! : "";
    }

    // MARK: App 自己

    /// <summary>App 用的客户端：本机内核（连远程时 appupdate.* 也能经网关由本机处理，但网关可能正断着）。</summary>
    private static ApiClient? LocalClient => AppModel.Shared.LocalApi ?? (AppModel.Shared.IsRemote ? null : AppModel.Shared.Api);

    /// <summary>「检查更新」：马上检查，等到有结果（不再是 checking）或 60 秒。</summary>
    public async void CheckApp()
    {
        if (LocalClient is not { } local || Checking) return;
        Checking = true;
        try
        {
            SetApp(await local.AppUpdateCheckAsync());
            for (var i = 0; i < 60; i++)
            {
                await Task.Delay(1000);
                var s = await local.AppUpdateStatusAsync();
                SetApp(s);
                if (s.State != UpdateState.Checking && s.State != UpdateState.Idle) break;
            }
        }
        catch (Exception e)
        {
            AppModel.Shared.Toasts.Error(e, L.T("update.check"));
        }
        finally { Checking = false; }
    }

    /// <summary>「稍后」：这一版本次运行里不再弹卡片（托盘菜单里的「更新并重启」还在）。</summary>
    public void Dismiss()
    {
        _dismissed = _app?.LatestVersion;
        Notify(nameof(ShowReadyCard));
    }

    /// <summary>「更新并重启」：编辑窗口有未保存的先提示；本机有运行中的服务先确认；然后 appupdate.apply {relaunch: ui}。</summary>
    public async void ApplyApp()
    {
        if (Applying) return;
        if (LocalClient is not { } local)
        {
            AppModel.Shared.Toasts.Show("error", L.T("update.restartNow"), L.T("connection.notConnected"));
            return;
        }
        if (!EditorWindows.Shared.PrepareForQuit())
        {
            AppModel.Shared.Toasts.Show("warning", L.T("editorWindow.unsaved"));
            return;
        }
        var running = 0;
        try { running = (await local.RunsAsync(active: true)).Count; } catch { }
        if (running > 0)
        {
            MainWindow.Current?.ShowMainWindow();
            Dialogs.Confirm(L.T("update.runsWillStop.title"), L.T("update.runsWillStop.message", running), () => DoApply(local),
                ok: L.T("update.restartNow"), danger: true);
            return;
        }
        await DoApply(local);
    }

    private async Task DoApply(ApiClient local)
    {
        Applying = true;
        Notify(nameof(ShowReadyCard));
        try
        {
            // 已下载好时返回 applying（内核随即退出）；还没下好时先下载，下好后自动应用（事件里会变成 applying）
            SetApp(await local.AppUpdateApplyAsync(UpdateRelaunch.Ui));
        }
        catch (Exception e)
        {
            if (_exiting) return;
            Applying = false;
            Notify(nameof(ShowReadyCard));
            AppModel.Shared.Toasts.Error(e, L.T("update.restartNow"));
        }
    }

    private void Exit()
    {
        if (_exiting) return;
        _exiting = true;
        Applying = true;
        AppModel.Shared.ExitForUpdate();
    }

    // MARK: 远程服务器

    /// <summary>「升级服务器」：确认（服务器上运行中的服务会被停止）→ update.apply {relaunch: background} → 等它重启后自动重连。</summary>
    public void UpgradeServer()
    {
        var model = AppModel.Shared;
        if (!model.IsRemote || model.Server is not { } s || _server is not { CanUpgrade: true } st || _upgrading != null) return;
        var runs = model.Runs.ActiveRuns.Count;
        var message = L.T("server.update.confirm.message") + (runs > 0 ? "\n" + L.T("server.update.confirm.runs", runs) : "");
        Dialogs.Confirm(L.T("server.update.confirm.title", s.Name), message, async () =>
        {
            var before = model.SystemInfo?.Version is { Length: > 0 } v ? v : st.Current;
            try
            {
                Server = await model.Client().UpdateApplyAsync(UpdateRelaunch.Background);
            }
            catch (Exception e)
            {
                model.Toasts.Show("error", L.T("server.update.failed", s.Name, e.Message));
                return;
            }
            Upgrading = new ServerUpgrade(s.Id, s.Name, before, st.LatestVersion);
            model.WatchServerUpgrade(s, before);
        }, ok: L.T("server.update.upgrade"));
    }

    /// <summary>服务器升级结束（成功、超时或切走了）。</summary>
    public void UpgradeFinished(bool ok, string? version)
    {
        if (_upgrading is not { } u) return;
        Upgrading = null;
        if (ok) AppModel.Shared.Toasts.Show("success", L.T("server.update.done", u.Name, version ?? u.ToVersion));
        else AppModel.Shared.Toasts.Show("warning", L.T("server.update.timeout", u.Name));
    }
}
