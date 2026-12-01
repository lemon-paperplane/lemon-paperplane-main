using System;

namespace PaperplaneKit;

// 自动升级（docs/update.md 第 5 节）：update.status / check / apply 是当前连接的那台（本机或远程服务器）自己的升级，
// appupdate.* 永远是这台电脑上的 App（经网关调用时由本机内核处理）。字段名以 Go json tag 为准（internal/update/update.go 的 Status）。

/// <summary>UpdateStatus.state</summary>
public static class UpdateState
{
    public const string Idle = "idle";
    public const string Checking = "checking";
    public const string UpToDate = "uptodate";
    /// <summary>有新版本，但这份程序不能自动升级（开发构建等），或关了自动下载还没开始下</summary>
    public const string Available = "available";
    public const string Downloading = "downloading";
    /// <summary>已下载并校验，点「更新并重启」即可</summary>
    public const string Ready = "ready";
    public const string Applying = "applying";
    public const string Error = "error";
}

/// <summary>新版本信息（update.json 里的版本、提交、说明、这个系统的安装包大小）。</summary>
public sealed record UpdateRelease
{
    public string Version { get; set; } = "";
    public string? Commit { get; set; }
    public string? PublishedAt { get; set; }
    /// <summary>提交说明第一行</summary>
    public string? Notes { get; set; }
    public long Size { get; set; }
}

/// <summary>update.status / appupdate.status 的结果，也是 update.changed / appupdate.changed 事件的数据。</summary>
public sealed record UpdateStatus
{
    public string Current { get; set; } = "";
    /// <summary>mac-app | windows-setup | windows-zip | linux-binary；不能升级时为空</summary>
    public string? Kind { get; set; }
    public bool Supported { get; set; }
    /// <summary>不能自动升级的原因（已本地化）</summary>
    public string? Reason { get; set; }
    public string State { get; set; } = UpdateState.Idle;
    public UpdateRelease? Latest { get; set; }
    /// <summary>下载进度 0～100</summary>
    public double Percent { get; set; }
    public string? Error { get; set; }
    /// <summary>github、镜像主机名或 cache</summary>
    public string? Source { get; set; }
    public DateTimeOffset? CheckedAt { get; set; }
    /// <summary>自动检查并下载（设置 autoUpdate）</summary>
    public bool Auto { get; set; }

    /// <summary>有比自己新的版本（可用 / 下载中 / 已下载好 / 正在应用）。</summary>
    public bool HasNewer => Latest is { Version.Length: > 0 } &&
        State is UpdateState.Available or UpdateState.Downloading or UpdateState.Ready or UpdateState.Applying;

    /// <summary>已下载好、可以「更新并重启」。</summary>
    public bool IsReady => Supported && State == UpdateState.Ready && Latest is { Version.Length: > 0 };

    /// <summary>可以一键升级（远程服务器的「升级服务器」）：能自动升级，并且有新版本（没下载好时 apply 会先下载）。</summary>
    public bool CanUpgrade => Supported && Latest is { Version.Length: > 0 } &&
        State is UpdateState.Available or UpdateState.Downloading or UpdateState.Ready;

    public bool IsBusy => State is UpdateState.Checking or UpdateState.Downloading or UpdateState.Applying;

    /// <summary>新版本号（没有时为空串）。</summary>
    public string LatestVersion => Latest?.Version ?? "";
}

/// <summary>update.apply 的 relaunch：ui = 升级后打开窗口；background = 只在托盘（远程服务器）。</summary>
public static class UpdateRelaunch
{
    public const string Ui = "ui";
    public const string Background = "background";
}
