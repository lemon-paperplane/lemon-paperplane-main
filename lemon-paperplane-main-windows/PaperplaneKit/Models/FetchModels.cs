using System;
using System.Collections.Generic;
using System.Linq;

namespace PaperplaneKit;

// 完成后取回（docs/remote.md 第 7 节）：服务器这一侧的规则 fetch.spec / setSpec / match，这台电脑这一侧的 fetch.target / setTarget / start / jobs / cancel /
// servers / watch，事件 fetch.changed。字段名以 Go json tag 为准（internal/model/model.go、internal/engine/fetch.go、internal/fetch/fetch.go）。

/// <summary>什么时候自动取回（FetchSpec.when）。</summary>
public static class FetchWhen
{
    /// <summary>成功结束（退出码 0、不是用户停止）后自动取回（默认）</summary>
    public const string Success = "success";
    /// <summary>每次结束后（失败也取）</summary>
    public const string Always = "always";
    /// <summary>只手动</summary>
    public const string Manual = "manual";

    public static readonly string[] All = { Success, Always, Manual };

    /// <summary>不认识的值按默认（success）。</summary>
    public static string Normalize(string? w) => w is Always or Manual ? w : Success;
}

/// <summary>一条取回规则：path 相对工程根（或绝对路径），可含 * ? [..] **；! 开头是排除。into 是取回文件夹里的子目录。</summary>
public sealed record FetchRule
{
    public string Path { get; set; } = "";
    public string? Into { get; set; }

    public bool IsExclude => Path.TrimStart().StartsWith("!", StringComparison.Ordinal);
}

/// <summary>运行配置「完成后取回」里服务器这一侧的部分（存在服务器的工程上）。</summary>
public sealed record FetchSpec
{
    public List<FetchRule> Rules { get; set; } = new();
    public string When { get; set; } = FetchWhen.Success;
}

/// <summary>fetch.match 匹配到的一个文件。</summary>
public sealed record FetchFile
{
    /// <summary>下载用：工程内是相对工程根的路径（/ 分隔），工程外是绝对路径</summary>
    public string Path { get; set; } = "";
    /// <summary>放进取回文件夹里的相对位置（/ 分隔）</summary>
    public string Dest { get; set; } = "";
    public long Size { get; set; }
    public DateTimeOffset? ModTime { get; set; }
}

/// <summary>fetch.match 的结果。</summary>
public sealed record FetchMatch
{
    public FetchSpec? Spec { get; set; }
    public List<FetchFile> Files { get; set; } = new();
    public long Bytes { get; set; }
    /// <summary>一个文件都没匹配到的规则</summary>
    public List<string> Unmatched { get; set; } = new();
    /// <summary>超过上限，只返回了前面的</summary>
    public bool Truncated { get; set; }
}

/// <summary>这台电脑上的取回设置（fetch.target）：放到哪个文件夹、保留几次。</summary>
public sealed record FetchTarget
{
    public string ServerId { get; set; } = "";
    public string ServerName { get; set; } = "";
    public string Url { get; set; } = "";
    public string Fingerprint { get; set; } = "";
    public bool Trusted { get; set; }
    public string ProjectId { get; set; } = "";
    public string ConfigId { get; set; } = "";
    public string ConfigName { get; set; } = "";
    /// <summary>本机文件夹（绝对路径）；每次取回在里面新建一个文件夹</summary>
    public string Dir { get; set; } = "";
    /// <summary>只保留最近几次（0 = 全部保留）</summary>
    public int Keep { get; set; }
    public DateTimeOffset? UpdatedAt { get; set; }
}

/// <summary>取回的状态（FetchJob.state）。</summary>
public static class FetchJobState
{
    public const string Running = "running";
    public const string Succeeded = "succeeded";
    public const string Failed = "failed";
    public const string Cancelled = "cancelled";
    /// <summary>一个文件都没匹配到</summary>
    public const string Empty = "empty";
}

/// <summary>一次取回（客户端的本机内核执行；进度经 fetch.changed 推送）。</summary>
public sealed record FetchJob
{
    public string Id { get; set; } = "";
    /// <summary>服务器的 instanceId（本机就是本机内核的）</summary>
    public string ServerId { get; set; } = "";
    public string ServerName { get; set; } = "";
    public string ProjectId { get; set; } = "";
    public string ConfigId { get; set; } = "";
    public string ConfigName { get; set; } = "";
    public string? RunId { get; set; }
    /// <summary>auto（运行结束后自动）| manual</summary>
    public string Trigger { get; set; } = "";
    public string State { get; set; } = "";
    public int Files { get; set; }
    public int DoneFiles { get; set; }
    public long Bytes { get; set; }
    public long DoneBytes { get; set; }
    /// <summary>正在下载的文件（取回文件夹里的相对位置）</summary>
    public string? Current { get; set; }
    /// <summary>这次的本机文件夹（完成后才有）</summary>
    public string? Dir { get; set; }
    public List<string> Unmatched { get; set; } = new();
    public string? Error { get; set; }
    public DateTimeOffset? StartedAt { get; set; }
    public DateTimeOffset? EndedAt { get; set; }

    public bool IsRunning => State == FetchJobState.Running;

    /// <summary>进度百分比（0–100）；还在匹配文件（总数未知）时为 -1。</summary>
    public int Percent
    {
        get
        {
            if (Files == 0) return -1;
            if (Bytes > 0) return (int)Math.Max(0, Math.Min(100, Math.Floor(DoneBytes * 100.0 / Bytes)));
            return (int)Math.Floor(DoneFiles * 100.0 / Math.Max(1, Files));
        }
    }
}

/// <summary>fetch.servers 的一项：设了取回的远程服务器（不含密钥）。</summary>
public sealed record FetchServer
{
    public string Id { get; set; } = "";
    public string Name { get; set; } = "";
    public string Url { get; set; } = "";
    public string Fingerprint { get; set; } = "";
    public bool Trusted { get; set; }
    public bool Watching { get; set; }

    /// <summary>是不是这条已保存的服务器：地址相同（忽略大小写和末尾 /），自签证书还要指纹相同（忽略 sha256: 前缀与大小写）。</summary>
    public bool Matches(string url, string fingerprint, bool trusted)
    {
        static string U(string s) => (s ?? "").Trim().TrimEnd('/').ToLowerInvariant();
        static string F(string s)
        {
            var x = (s ?? "").Trim().ToLowerInvariant();
            if (x.StartsWith("sha256:", StringComparison.Ordinal)) x = x.Substring(7);
            return new string(x.Where(char.IsLetterOrDigit).ToArray());
        }
        if (U(url) != U(Url)) return false;
        if (trusted || Trusted) return trusted == Trusted;
        return F(fingerprint) == F(Fingerprint);
    }
}
