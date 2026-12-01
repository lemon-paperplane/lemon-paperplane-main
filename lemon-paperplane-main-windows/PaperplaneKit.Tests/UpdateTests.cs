using Newtonsoft.Json.Linq;

namespace PaperplaneKit.Tests;

/// <summary>自动升级（docs/update.md 第 5 节）：UpdateStatus 解码与判断、事件类型、设置字段。</summary>
public class UpdateTests
{
    [Test]
    public void DecodeUpdateStatus()
    {
        // 和内核 internal/update/update.go 的 Status 一样的 JSON
        var st = Json.Deserialize<UpdateStatus>(@"{""current"":""0.1.15"",""kind"":""windows-setup"",""supported"":true,""state"":""ready"",
            ""latest"":{""version"":""0.1.18"",""commit"":""abc"",""publishedAt"":""2026-12-01T02:00:00Z"",""notes"":""改名 LemonPaperplane"",""size"":8703115},
            ""percent"":100,""source"":""gh-proxy.com"",""checkedAt"":""2026-12-01T11:41:21.806722+08:00"",""auto"":true}");
        Assert.Equal("0.1.15", st.Current);
        Assert.Equal("windows-setup", st.Kind);
        Assert.True(st.IsReady);
        Assert.True(st.HasNewer);
        Assert.True(st.CanUpgrade);
        Assert.False(st.IsBusy);
        Assert.Equal("0.1.18", st.LatestVersion);
        Assert.Equal(8703115L, st.Latest!.Size);
        Assert.Equal("gh-proxy.com", st.Source);
        Assert.NotNull(st.CheckedAt);
        Assert.True(st.Auto);
    }

    [Test]
    public void UpdateStatusStates()
    {
        var upToDate = Json.Deserialize<UpdateStatus>(@"{""current"":""0.1.18"",""supported"":true,""state"":""uptodate"",""latest"":{""version"":""0.1.18""},""percent"":0,""auto"":true}");
        Assert.False(upToDate.HasNewer);
        Assert.False(upToDate.IsReady);
        Assert.False(upToDate.CanUpgrade);

        // 开发构建：知道有新版本，但不能自动升级
        var dev = Json.Deserialize<UpdateStatus>(@"{""current"":""0.1.14"",""supported"":false,""reason"":""不是安装版"",""state"":""available"",""latest"":{""version"":""0.1.18""},""percent"":0,""auto"":true}");
        Assert.True(dev.HasNewer);
        Assert.False(dev.IsReady);
        Assert.False(dev.CanUpgrade);
        Assert.Equal("不是安装版", dev.Reason);

        var downloading = Json.Deserialize<UpdateStatus>(@"{""current"":""0.1.14"",""supported"":true,""state"":""downloading"",""latest"":{""version"":""0.1.18""},""percent"":42.5,""auto"":false}");
        Assert.True(downloading.IsBusy);
        Assert.True(downloading.CanUpgrade);
        Assert.False(downloading.IsReady);
        Assert.Equal(42.5, downloading.Percent);

        var err = Json.Deserialize<UpdateStatus>(@"{""current"":""0.1.14"",""supported"":true,""state"":""error"",""error"":""检查更新失败"",""percent"":0,""auto"":true}");
        Assert.False(err.HasNewer);
        Assert.Equal("检查更新失败", err.Error);
        Assert.Equal("", err.LatestVersion);

        // 空对象：默认 idle
        Assert.Equal(UpdateState.Idle, Json.Deserialize<UpdateStatus>("{}").State);
    }

    [Test]
    public void UpdateEventsAndSettings()
    {
        Assert.Equal("update.changed", EventType.Update);
        Assert.Equal("appupdate.changed", EventType.AppUpdate);
        var ev = Json.Deserialize<DaemonEvent>(@"{""type"":""appupdate.changed"",""data"":{""current"":""0.1.15"",""state"":""downloading"",""percent"":10,""supported"":true,""auto"":true}}");
        Assert.Equal(EventType.AppUpdate, ev.Type);
        Assert.Equal(UpdateState.Downloading, ev.Decode<UpdateStatus>().State);

        var s = Json.Deserialize<AppSettings>(@"{""locale"":""zh-Hans"",""autoUpdate"":false,""updateMirrors"":[""https://gh-proxy.com/""]}");
        Assert.False(s.AutoUpdate);
        Assert.Equal("https://gh-proxy.com/", s.UpdateMirrors![0]);
        // 旧内核没有 autoUpdate：按开着
        Assert.True(Json.Deserialize<AppSettings>(@"{""locale"":""en""}").AutoUpdate);
    }

    [Test]
    public void ApplyArguments()
    {
        var o = Json.Object(("relaunch", UpdateRelaunch.Background));
        Assert.Equal("background", (string?)JObject.FromObject(o)["relaunch"]);
        Assert.Equal("ui", UpdateRelaunch.Ui);
    }
}
