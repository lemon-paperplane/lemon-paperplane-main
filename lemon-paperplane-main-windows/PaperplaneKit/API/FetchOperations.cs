using System.Collections.Generic;
using System.Linq;
using System.Threading.Tasks;
using Newtonsoft.Json.Linq;

namespace PaperplaneKit;

// 完成后取回（docs/remote.md 7.4）。
// 服务器这一侧（fetch.spec / setSpec / match）经网关转发给服务器；
// 这台电脑这一侧（fetch.target / setTarget / start / jobs / cancel）经网关调用时由本机内核处理，服务器身份取这条网关的；
// fetch.servers / fetch.watch 只能在本机内核上调。

public sealed partial class ApiClient
{
    // MARK: 服务器这一侧

    /// <summary>运行配置的取回规则；没设置时为 null。</summary>
    public async Task<FetchSpec?> FetchSpecAsync(string projectId, string configId)
    {
        var r = await CallAsync<JToken>("fetch.spec", Json.Object(("projectId", projectId), ("configId", configId))).ConfigureAwait(false);
        return r.Type == JTokenType.Null ? null : Json.Decode<FetchSpec>(r);
    }

    /// <summary>设置运行配置的取回规则；rules 为空时删除设置（返回 null）。</summary>
    public async Task<FetchSpec?> FetchSetSpecAsync(string projectId, string configId, IEnumerable<FetchRule> rules, string when)
    {
        var list = rules.Select(r => Json.Object(("path", r.Path), ("into", string.IsNullOrEmpty(r.Into) ? null : r.Into))).ToList();
        var r = await CallAsync<JToken>("fetch.setSpec", Json.Object(("projectId", projectId), ("configId", configId),
            ("rules", new JArray(list)), ("when", FetchWhen.Normalize(when)))).ConfigureAwait(false);
        return r.Type == JTokenType.Null ? null : Json.Decode<FetchSpec>(r);
    }

    /// <summary>预览规则现在匹配到的文件；rules 不为 null 时预览未保存的规则（configId 可以为空）。</summary>
    public Task<FetchMatch> FetchMatchAsync(string projectId, string? configId, IEnumerable<FetchRule>? rules = null) =>
        CallAsync<FetchMatch>("fetch.match", Json.Object(("projectId", projectId), ("configId", string.IsNullOrEmpty(configId) ? null : configId),
            ("rules", rules == null ? null : new JArray(rules.Select(r => Json.Object(("path", r.Path), ("into", string.IsNullOrEmpty(r.Into) ? null : r.Into)))))),
            S(60));

    // MARK: 这台电脑这一侧

    /// <summary>这台电脑上的取回文件夹与保留次数；没设置时为 null。</summary>
    public async Task<FetchTarget?> FetchTargetAsync(string projectId, string configId)
    {
        var r = await CallAsync<JToken>("fetch.target", Json.Object(("projectId", projectId), ("configId", configId))).ConfigureAwait(false);
        return r.Type == JTokenType.Null ? null : Json.Decode<FetchTarget>(r);
    }

    /// <summary>设置这台电脑上的取回文件夹（绝对路径；空 = 删除）与保留次数（0 = 全部保留）。configName 用来给新文件夹起名。</summary>
    public async Task<FetchTarget?> FetchSetTargetAsync(string projectId, string configId, string dir, int keep, string? configName = null)
    {
        var r = await CallAsync<JToken>("fetch.setTarget", Json.Object(("projectId", projectId), ("configId", configId), ("dir", dir), ("keep", keep),
            ("configName", string.IsNullOrEmpty(configName) ? null : configName))).ConfigureAwait(false);
        return r.Type == JTokenType.Null ? null : Json.Decode<FetchTarget>(r);
    }

    /// <summary>立即取回（同一个运行配置正在取回时返回那一次）。</summary>
    public Task<FetchJob> FetchStartAsync(string projectId, string configId, string? configName = null, string? runId = null) =>
        CallAsync<FetchJob>("fetch.start", Json.Object(("projectId", projectId), ("configId", configId),
            ("configName", string.IsNullOrEmpty(configName) ? null : configName), ("runId", string.IsNullOrEmpty(runId) ? null : runId)));

    /// <summary>当前服务器取回到这台电脑的记录：进行中的在前，然后是历史（新的在前）。</summary>
    public Task<List<FetchJob>> FetchJobsAsync(string? projectId = null, string? configId = null, bool active = false, int limit = 0) =>
        CallAsync<List<FetchJob>>("fetch.jobs", Json.Object(("projectId", projectId), ("configId", configId), ("active", active ? true : null),
            ("limit", limit > 0 ? limit : null)));

    public Task FetchCancelAsync(string id) => SendAsync("fetch.cancel", Json.Object(("id", id)));

    /// <summary>设了取回的远程服务器（地址 + 指纹，不含密钥）；只能在本机内核上调。</summary>
    public Task<List<FetchServer>> FetchServersAsync() => CallAsync<List<FetchServer>>("fetch.servers");

    /// <summary>把一台远程服务器交给本机内核盯着（密钥只在内存里），返回它的 serverId；只能在本机内核上调。</summary>
    public async Task<string> FetchWatchAsync(string url, string fingerprint, bool trusted, string token)
    {
        var r = await CallAsync<JToken>("fetch.watch", Json.Object(("url", url), ("fingerprint", fingerprint), ("trusted", trusted), ("token", token)), S(40))
            .ConfigureAwait(false);
        return r.Get("serverId").StringValue() ?? "";
    }
}
