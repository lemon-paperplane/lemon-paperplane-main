// 完成后取回（docs/remote.md 7.3 / 7.5）：本机内核执行的取回进度与记录。
// 事件 fetch.changed 来自本机内核：连本机时在自己的事件流里，连远程时网关把它混进转发的事件流，所以任何服务器的取回结束都能提示。
// 按 服务器 instanceId + 工程 + 运行配置 记进行中的和最近一次结束的；界面只显示当前服务器（SystemInfo.instanceId）的。
using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.IO;
using System.Linq;
using System.Threading.Tasks;
using System.Windows;
using PaperplaneKit;

namespace LemonPaperplane;

/// <summary>取回进度与最近一次结果（只在 UI 线程使用）。</summary>
public sealed class FetchStore : PPObservable
{
    public static readonly FetchStore Shared = new();

    private readonly Dictionary<string, FetchJob> _active = new();
    private readonly Dictionary<string, FetchJob> _last = new();
    private readonly Dictionary<string, FetchJob> _lastSucceeded = new();
    /// <summary>已经提示过（或从历史加载、不该再提示）的取回</summary>
    private readonly HashSet<string> _settled = new();
    private int _version;
    private string? _watchedFor;

    private FetchStore() { }

    /// <summary>任何取回变化都加一（小视图 Observe 它）。</summary>
    public int Version { get => _version; private set => Set(ref _version, value); }

    private static string Key(string server, string projectId, string configId) => server + "\n" + projectId + "\n" + configId;

    /// <summary>当前服务器的 instanceId（旧内核没有时为空）。</summary>
    public static string CurrentServer => AppModel.Shared.SystemInfo?.InstanceId ?? "";

    /// <summary>当前服务器、内核支持取回（新内核的 system.info 带 instanceId）。</summary>
    public static bool Supported => CurrentServer.Length > 0;

    public FetchJob? Active(string projectId, string configId) => _active.TryGetValue(Key(CurrentServer, projectId, configId), out var j) ? j : null;

    public FetchJob? Last(string projectId, string configId) => _last.TryGetValue(Key(CurrentServer, projectId, configId), out var j) ? j : null;

    /// <summary>最近一次成功的取回（文件夹还在本机时才有意义）。</summary>
    public FetchJob? LastSucceeded(string projectId, string configId) =>
        _lastSucceeded.TryGetValue(Key(CurrentServer, projectId, configId), out var j) && j.Dir is { Length: > 0 } d && Directory.Exists(d) ? j : null;

    /// <summary>收到一次取回的新状态（事件、fetch.start 的返回）。notify：结束时提示。</summary>
    public void Apply(FetchJob j, bool notify = true)
    {
        var key = Key(j.ServerId, j.ProjectId, j.ConfigId);
        if (j.IsRunning)
        {
            if (_settled.Contains(j.Id)) return; // 已经结束的取回又收到旧的进度（事件乱序）
            _active[key] = j;
        }
        else
        {
            if (_active.TryGetValue(key, out var a) && a.Id == j.Id) _active.Remove(key);
            if (!_last.TryGetValue(key, out var old) || old.Id == j.Id || (old.StartedAt ?? DateTimeOffset.MinValue) <= (j.StartedAt ?? DateTimeOffset.MinValue))
                _last[key] = j;
            if (j.State == FetchJobState.Succeeded && !string.IsNullOrEmpty(j.Dir)) _lastSucceeded[key] = j;
            if (_settled.Add(j.Id) && notify) Announce(j);
        }
        Version++;
    }

    /// <summary>连上（或重连）一台服务器后：取它取回到这台电脑的记录（进行中的和历史），历史不再提示。</summary>
    public async Task Load(ApiClient api)
    {
        List<FetchJob> jobs;
        try { jobs = await api.FetchJobsAsync(limit: 200); }
        catch { return; } // 旧内核没有取回
        // 新的在前：倒着放，最后留下的是最新的
        for (int i = jobs.Count - 1; i >= 0; i--) Apply(jobs[i], notify: false);
    }

    /// <summary>
    /// 本机内核连上后：把设了取回、已保存过的其他服务器交给本机内核盯着（docs/remote.md 7.3），
    /// 这样界面没切过去的服务器跑完也会取回。按地址 + 指纹对上已保存的服务器，从凭据管理器取密钥；失败不提示。
    /// </summary>
    public async void WatchSaved(ApiClient local)
    {
        var key = local.BaseUrl + "|" + local.Token;
        if (_watchedFor == key) return;
        _watchedFor = key;
        List<FetchServer> list;
        try { list = await local.FetchServersAsync(); }
        catch { return; }
        foreach (var s in list)
        {
            if (s.Watching) continue;
            var rec = ServerStore.Shared.Servers.FirstOrDefault(r => s.Matches(r.Url, r.Fingerprint, r.Trusted));
            if (rec == null || ServerStore.Shared.Secret(rec.Id) is not { Length: > 0 } token) continue;
            try { await local.FetchWatchAsync(rec.Url, rec.Fingerprint, rec.Trusted, token); }
            catch { }
        }
    }

    // MARK: 提示

    /// <summary>取回结束的提示：成功带「打开文件夹」；不是当前服务器的加「来自 X」；主窗口没显示时同时发系统通知。用户取消的不提示。</summary>
    private static void Announce(FetchJob j)
    {
        string level, title;
        switch (j.State)
        {
            case FetchJobState.Succeeded:
                level = "success";
                title = L.T("fetch.notify.succeeded", j.ConfigName, j.Files, Format.Bytes(j.Bytes));
                break;
            case FetchJobState.Failed:
                level = "error";
                title = L.T("fetch.notify.failed", j.ConfigName, j.Error ?? "");
                break;
            case FetchJobState.Empty:
                level = "warning";
                title = L.T("fetch.notify.empty", j.ConfigName);
                break;
            default:
                return;
        }
        var from = j.ServerId.Length > 0 && j.ServerId != CurrentServer && j.ServerName.Length > 0 ? L.T("fetch.notify.from", j.ServerName) : null;
        Action? open = j.State == FetchJobState.Succeeded && j.Dir is { Length: > 0 } dir ? () => Actions.RevealLocalFolder(dir) : null;
        AppModel.Shared.Toasts.Show(level, title, from, open != null ? L.T("fetch.notify.open") : null, open);
        if (MainWindow.Current is not { IsVisible: true } w || w.WindowState == WindowState.Minimized)
            Tray.Shared.Notify(level, title, from, open);
    }
}

public static partial class Actions
{
    /// <summary>在资源管理器里打开本机文件夹（取回的文件夹在这台电脑上，连着远程服务器也能打开）。</summary>
    public static void RevealLocalFolder(string dir)
    {
        try
        {
            if (!Directory.Exists(dir)) throw new DirectoryNotFoundException(dir);
            Process.Start("explorer.exe", "\"" + Path.GetFullPath(dir) + "\"");
        }
        catch (Exception e)
        {
            AppModel.Shared.Toasts.Error(e);
        }
    }

    /// <summary>立即取回；这台电脑没设文件夹时提示并给「去设置」。</summary>
    public static void FetchNow(string projectId, string configId, string configName) =>
        AppModel.Shared.Perform(L.T("launch.fetch"), async api =>
        {
            if (await api.FetchTargetAsync(projectId, configId) == null)
            {
                AppModel.Shared.Toasts.Show("warning", L.T("launch.fetch.noTarget"), null, L.T("launch.fetch.setUp"), () => FetchSettings(projectId, configId));
                return;
            }
            FetchStore.Shared.Apply(await api.FetchStartAsync(projectId, configId, configName), notify: false);
        });

    public static void FetchCancel(string jobId) => AppModel.Shared.Perform(L.T("launch.fetch.cancel"), api => api.FetchCancelAsync(jobId));

    /// <summary>打开最近一次成功取回的文件夹。</summary>
    public static void FetchOpenLast(string projectId, string configId)
    {
        if (FetchStore.Shared.LastSucceeded(projectId, configId)?.Dir is { } dir) RevealLocalFolder(dir);
    }

    /// <summary>取回设置：打开运行配置对话框（「完成后取回」在里面）。</summary>
    public static void FetchSettings(string projectId, string configId) =>
        AppModel.Shared.Perform(async api =>
        {
            var p = await api.ProjectAsync(projectId);
            if (p.RunConfig(configId) is { } c) RunConfigDialog.PresentEdit(p, c);
        });
}
