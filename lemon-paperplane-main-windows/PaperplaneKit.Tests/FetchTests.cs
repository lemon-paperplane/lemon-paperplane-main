using System.Collections.Generic;
using Newtonsoft.Json.Linq;

namespace PaperplaneKit.Tests;

/// <summary>完成后取回（docs/remote.md 第 7 节）：模型解码、进度、服务器匹配、null 结果。</summary>
public class FetchTests
{
    [Test]
    public void DecodeFetchModels()
    {
        var job = Json.Deserialize<FetchJob>(@"{""id"":""f1733-3"",""serverId"":""9f2c"",""serverName"":""WIN-BUILD"",""projectId"":""p"",""configId"":""c"",
            ""configName"":""build-release"",""runId"":""r1"",""trigger"":""auto"",""state"":""running"",""files"":3,""doneFiles"":1,""bytes"":52428800,
            ""doneBytes"":1048576,""current"":""lib/a.dll"",""unmatched"":[""dist/*.msi""],""startedAt"":""2026-12-01T15:30:12+08:00""}");
        Assert.True(job.IsRunning);
        Assert.Equal("lib/a.dll", job.Current);
        Assert.Equal(2, job.Percent);
        Assert.Equal(1, job.Unmatched.Count);
        Assert.Null(job.Dir);
        Assert.Null(job.EndedAt);

        var done = Json.Deserialize<FetchJob>(@"{""id"":""x"",""state"":""succeeded"",""files"":3,""doneFiles"":3,""bytes"":0,""doneBytes"":0,
            ""dir"":""C:\\Users\\me\\Downloads\\MyApp\\build-release_20261201-153012"",""endedAt"":""2026-12-01T15:31:00Z""}");
        Assert.False(done.IsRunning);
        Assert.Equal(100, done.Percent);
        Assert.NotNull(done.EndedAt);
        // 还在匹配文件（总数未知）
        Assert.Equal(-1, new FetchJob { State = FetchJobState.Running }.Percent);

        var match = Json.Deserialize<FetchMatch>(@"{""spec"":{""rules"":[{""path"":""dist/**""},{""path"":""!*.pdb""}],""when"":""always""},
            ""files"":[{""path"":""dist/app.exe"",""dest"":""app.exe"",""size"":5000000,""modTime"":""2026-12-01T15:30:00+08:00""}],""bytes"":5000000,""unmatched"":[""dist/*.msi""]}");
        Assert.Equal(FetchWhen.Always, match.Spec!.When);
        Assert.True(match.Spec.Rules[1].IsExclude);
        Assert.Null(match.Spec.Rules[0].Into);
        Assert.Equal("app.exe", match.Files[0].Dest);
        Assert.Equal(5000000L, match.Bytes);
        Assert.False(match.Truncated);

        var t = Json.Deserialize<FetchTarget>(@"{""serverId"":""9f2c"",""serverName"":""WIN"",""url"":""https://192.168.1.20:47290"",""fingerprint"":""sha256:ab"",
            ""trusted"":false,""projectId"":""p"",""configId"":""c"",""configName"":""build"",""dir"":""C:\\out"",""keep"":2,""updatedAt"":""2026-12-01T00:00:00Z""}");
        Assert.Equal(2, t.Keep);
        Assert.Equal("C:\\out", t.Dir);

        var summary = Json.Deserialize<ProjectSummary>(@"{""id"":""p"",""fetch"":{""c1"":""success""}}");
        Assert.True(summary.HasFetch("c1"));
        Assert.False(summary.HasFetch("c2"));
        // 旧内核没有 fetch：空字典
        Assert.Equal(0, Json.Deserialize<ProjectSummary>(@"{""id"":""p""}").Fetch.Count);

        var project = Json.Deserialize<Project>(@"{""id"":""p"",""fetch"":{""c1"":{""rules"":[{""path"":""dist/*.exe"",""into"":""bin""}],""when"":""manual""}}}");
        Assert.Equal("bin", project.Fetch["c1"].Rules[0].Into);
        Assert.Equal(FetchWhen.Manual, project.Fetch["c1"].When);

        Assert.Equal("9f2c", Json.Deserialize<SystemInfo>(@"{""os"":""windows"",""instanceId"":""9f2c""}").InstanceId);
        Assert.Equal("", Json.Deserialize<SystemInfo>(@"{""os"":""windows""}").InstanceId);
    }

    [Test]
    public void FetchWhenNormalize()
    {
        Assert.Equal(FetchWhen.Success, FetchWhen.Normalize(null));
        Assert.Equal(FetchWhen.Success, FetchWhen.Normalize("whatever"));
        Assert.Equal(FetchWhen.Always, FetchWhen.Normalize("always"));
        Assert.Equal(FetchWhen.Manual, FetchWhen.Normalize("manual"));
    }

    [Test]
    public void FetchServerMatchesSavedServer()
    {
        var s = new FetchServer { Url = "https://192.168.1.20:47290", Fingerprint = "sha256:AB12cd" };
        Assert.True(s.Matches("https://192.168.1.20:47290/", "ab12CD", false));
        Assert.True(s.Matches("HTTPS://192.168.1.20:47290", "sha256:ab12cd", false));
        Assert.False(s.Matches("https://192.168.1.20:47290", "sha256:ffff", false));
        Assert.False(s.Matches("https://192.168.1.21:47290", "sha256:ab12cd", false));
        // CA 证书：只看地址
        var ca = new FetchServer { Url = "https://build.example.com:47290", Trusted = true };
        Assert.True(ca.Matches("https://build.example.com:47290", "", true));
        Assert.False(ca.Matches("https://build.example.com:47290", "", false));
    }

    [Test]
    public void NullResultsDecodeAsNull()
    {
        // fetch.spec / fetch.target 没设置时 result 为 null（或缺省）：按 JToken 取，不报「empty result」
        var a = ApiClient.DecodeEnvelope<JToken>(@"{""result"":null}", 200);
        Assert.Equal(JTokenType.Null, a.Type);
        var b = ApiClient.DecodeEnvelope<JToken>("{}", 200);
        Assert.Equal(JTokenType.Null, b.Type);
        var jobs = ApiClient.DecodeEnvelope<List<FetchJob>>(@"{""result"":[]}", 200);
        Assert.Equal(0, jobs.Count);
    }

    [Test]
    public void SetSpecArgumentsOmitEmptyInto()
    {
        var rules = new[] { new FetchRule { Path = "dist/*.exe" }, new FetchRule { Path = "dist/**/*.dll", Into = "lib" } };
        var items = System.Linq.Enumerable.Select(rules, r => Json.Object(("path", r.Path), ("into", string.IsNullOrEmpty(r.Into) ? null : r.Into)));
        var arr = new JArray(items);
        Assert.Null(arr[0]["into"]);
        Assert.Equal("lib", (string?)arr[1]["into"]);
    }
}
