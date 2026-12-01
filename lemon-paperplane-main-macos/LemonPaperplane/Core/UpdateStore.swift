import AppKit
import Foundation
import PaperplaneKit

/// 自动升级的界面状态（docs/update.md 第 5、6 节）。
/// - app：这台电脑上 App 的升级状态。连本机时来自 update.changed，连远程时来自网关混进来的 appupdate.changed；
///   主动查询一律用 appupdate.*（本机接口与网关端口上都由本机内核回答）。
/// - server：连着远程服务器时那台服务器自己的升级状态（update.* / update.changed），用于「升级服务器」。
@MainActor
final class UpdateStore: ObservableObject {
    @Published private(set) var app: UpdateStatus?
    @Published private(set) var server: UpdateStatus?
    /// 「稍后」：这次运行里不再提示这个版本
    @Published private(set) var dismissedVersion: String?
    /// App 正在更新并重启（界面马上退出，不再去拉起内核）
    @Published private(set) var applying = false
    /// 远程服务器一键升级进行中
    @Published private(set) var serverUpgrade: ServerUpgrade?

    struct ServerUpgrade: Equatable {
        let serverId: String
        let name: String
        let fromVersion: String
        let toVersion: String
    }

    /// 右下角「新版本已准备好」卡片
    var showReadyCard: Bool {
        guard let a = app, a.isReady, !applying else { return applying }
        return a.newVersion != dismissedVersion
    }

    /// 当前远程服务器能一键升级
    var serverCanUpgrade: Bool { server?.canUpgrade == true && serverUpgrade == nil }

    func applyApp(_ s: UpdateStatus) {
        app = s
        // 本机内核开始应用升级（本界面点的，或命令行 paperplane update）：等内核退出后界面也退出，让升级程序替换 App
        if s.state == UpdateState.applying { AppModel.shared.quitForUpdate() }
    }

    func applyServer(_ s: UpdateStatus?) { server = s }

    /// 换服务器：服务器的状态清掉（App 的保留）
    func resetServer() { server = nil }

    func dismiss() { dismissedVersion = app?.newVersion }

    func markApplying(_ on: Bool) { applying = on }

    func beginServerUpgrade(_ u: ServerUpgrade) { serverUpgrade = u }
    func endServerUpgrade() { serverUpgrade = nil }
}

/// 升级相关的操作（提示卡片、菜单、设置、服务器切换器共用）
@MainActor
enum UpdateActions {
    private static var model: AppModel { AppModel.shared }
    private static var checking = false

    /// 检查更新：announce 时把结果用提示告诉用户（已是最新 / 失败 / 有新版本但不能自动升级；下好了出卡片）
    static func checkApp(announce: Bool) {
        guard let local = model.localAPI, !checking else { return }
        checking = true
        Task {
            defer { checking = false }
            let before = model.updates.app?.checkedAt
            do {
                model.updates.applyApp(try await local.appUpdateCheck())
            } catch {
                if announce { model.toasts.error(error, title: tr("update.check")) }
                return
            }
            // 检查在内核后台进行：等这次检查有了结果（checkedAt 变了）且不在下载中
            //（事件也会更新状态，这里只为给出结果提示；下载很慢时最多等 10 分钟）
            for _ in 0..<600 {
                try? await Task.sleep(nanoseconds: 1_000_000_000)
                guard let s = try? await local.appUpdateStatus() else { continue }
                model.updates.applyApp(s)
                if s.isBusy || s.checkedAt == nil || s.checkedAt == before { continue }
                if announce { announceResult(s) }
                return
            }
        }
    }

    private static func announceResult(_ s: UpdateStatus) {
        switch s.state {
        case UpdateState.upToDate:
            model.toasts.show("success", tr("update.state.uptodate"), message: tr("update.version", s.current))
        case UpdateState.available:
            model.toasts.show("info", tr("update.state.available", s.newVersion ?? ""), message: s.reason.isEmpty ? nil : s.reason)
        case UpdateState.error:
            model.toasts.show("error", tr("update.check"), message: s.error)
        default:
            break // ready：右下角卡片自己出来
        }
    }

    /// 更新并重启：编辑窗口有未保存的先提示；本机有运行中的服务先确认
    static func applyApp() {
        guard let local = model.localAPI, model.updates.app?.isReady == true else { return }
        guard EditorWindows.shared.prepareForQuit() else {
            model.toasts.show("warning", tr("editorWindow.unsaved"))
            return
        }
        Task {
            let n = (try? await local.runs(active: true))?.count ?? 0
            if n > 0 {
                AppDelegate.shared?.showMainWindow()
                Dialogs.confirm(title: tr("update.runsWillStop.title"), message: tr("update.runsWillStop.message", n),
                                ok: tr("update.restartNow"), danger: true) {
                    try await doApply(local)
                }
            } else {
                do { try await doApply(local) } catch { model.toasts.error(error, title: tr("update.restartNow")) }
            }
        }
    }

    private static func doApply(_ local: APIClient) async throws {
        model.updates.markApplying(true)
        do {
            let s = try await local.appUpdateApply(relaunch: UpdateRelaunch.ui)
            model.updates.applyApp(s)
            // 内核已接受：等它退出后界面跟着退出（applyApp 收到 applying 时已开始等，这里兜底一次）
            model.quitForUpdate()
        } catch {
            model.updates.markApplying(false)
            throw error
        }
    }

    // MARK: 远程服务器一键升级

    /// 升级当前远程服务器：确认 → update.apply（background）→ 等它重启后重连
    static func upgradeServer() {
        guard let s = model.servers.current, let api = model.api, let st = model.updates.server, st.canUpgrade else { return }
        let target = st.newVersion ?? ""
        Task {
            let n = (try? await api.runs(active: true))?.count ?? 0
            var message = tr("server.update.confirm.message")
            if n > 0 { message += "\n" + tr("server.update.confirm.runs", n) }
            AppDelegate.shared?.showMainWindow()
            Dialogs.confirm(title: tr("server.update.confirm.title", s.name), message: message, ok: tr("server.update.upgrade")) {
                _ = try await api.updateApply(relaunch: UpdateRelaunch.background)
                model.updates.beginServerUpgrade(.init(serverId: s.id, name: s.name, fromVersion: st.current, toVersion: target))
                model.watchServerUpgrade()
            }
        }
    }
}
