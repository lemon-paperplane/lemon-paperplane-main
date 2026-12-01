using System.Threading.Tasks;

namespace PaperplaneKit;

// 自动升级（docs/update.md 第 5 节）。
// update.*：当前连接的那台（本机，或经网关时那台远程服务器）自己的升级；远程服务器一键升级用 update.apply {relaunch: background}。
// appupdate.*：永远是这台电脑上的 App——经网关调用时由本机内核处理，不转发；界面里 App 自己的更新一律用它。

public sealed partial class ApiClient
{
    public Task<UpdateStatus> UpdateStatusAsync() => CallAsync<UpdateStatus>("update.status");

    /// <summary>马上检查（后台进行，结果看状态 / update.changed 事件）。</summary>
    public Task<UpdateStatus> UpdateCheckAsync() => CallAsync<UpdateStatus>("update.check");

    /// <summary>更新并重启；还没下载好时先下载，下好后自动应用。</summary>
    public Task<UpdateStatus> UpdateApplyAsync(string relaunch) =>
        CallAsync<UpdateStatus>("update.apply", Json.Object(("relaunch", relaunch)), S(60));

    public Task<UpdateStatus> AppUpdateStatusAsync() => CallAsync<UpdateStatus>("appupdate.status");

    public Task<UpdateStatus> AppUpdateCheckAsync() => CallAsync<UpdateStatus>("appupdate.check");

    public Task<UpdateStatus> AppUpdateApplyAsync(string relaunch) =>
        CallAsync<UpdateStatus>("appupdate.apply", Json.Object(("relaunch", relaunch)), S(60));
}
