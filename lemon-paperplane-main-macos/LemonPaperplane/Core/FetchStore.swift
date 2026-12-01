import AppKit
import Foundation
import PaperplaneKit

/// 「完成后取回」的进度与记录（docs/remote.md 第 7 节）。取回由本机内核执行，进度是 fetch.changed 事件；
/// 经网关连远程时网关把本机的这类事件混进事件流，所以这里收到的是所有服务器的取回。
/// 启动页只显示当前服务器的（job.serverId == currentServerId），通知则每台服务器的都弹。
@MainActor
final class FetchStore: ObservableObject {
    /// 当前服务器的取回（进行中 + 最近的历史），按 id
    @Published private(set) var jobs: [String: FetchJob] = [:]
    /// 当前服务器的编号（instanceId；老版本服务器为 fp:… / url:…）
    private(set) var currentServerId = ""
    /// 已经弹过结束通知的取回
    private var notified: Set<String> = []

    /// 切换服务器：清掉上一台的
    func reset(serverId: String) {
        currentServerId = serverId
        jobs = [:]
    }

    /// 连上（或重连）后用 fetch.jobs 拉一遍当前服务器的（历史里已结束的不再弹通知）
    func load(_ list: [FetchJob]) {
        var m: [String: FetchJob] = [:]
        for j in list {
            m[j.id] = j
            if !j.isRunning { notified.insert(j.id) }
        }
        jobs = m
    }

    /// fetch.changed
    func apply(_ j: FetchJob) {
        if j.serverId == currentServerId || currentServerId.isEmpty {
            jobs[j.id] = j
            prune()
        }
        guard !j.isRunning, !notified.contains(j.id) else { return }
        notified.insert(j.id)
        notify(j)
    }

    /// 本界面发起的取回：先放进来（事件可能比返回晚到）
    func track(_ j: FetchJob) {
        if j.serverId == currentServerId || currentServerId.isEmpty { jobs[j.id] = j }
    }

    func active(projectId: String, configId: String) -> FetchJob? {
        jobs.values.first { $0.isRunning && $0.projectId == projectId && $0.configId == configId }
    }

    /// 最近一次结束的取回
    func lastEnded(projectId: String, configId: String) -> FetchJob? {
        jobs.values.filter { !$0.isRunning && $0.projectId == projectId && $0.configId == configId }
            .max { ($0.endedAt ?? .distantPast) < ($1.endedAt ?? .distantPast) }
    }

    /// 最近一次成功、文件夹还在的取回文件夹
    func lastFolder(projectId: String, configId: String) -> String? {
        jobs.values.filter { $0.state == FetchJob.succeeded && $0.projectId == projectId && $0.configId == configId }
            .sorted { ($0.endedAt ?? .distantPast) > ($1.endedAt ?? .distantPast) }
            .compactMap(\.dir)
            .first { FileManager.default.fileExists(atPath: $0) }
    }

    /// 每个运行配置只留最近 20 次结束的
    private func prune() {
        var byConfig: [String: [FetchJob]] = [:]
        for j in jobs.values where !j.isRunning { byConfig[j.projectId + "/" + j.configId, default: []].append(j) }
        for (_, list) in byConfig where list.count > 20 {
            for j in list.sorted(by: { ($0.endedAt ?? .distantPast) > ($1.endedAt ?? .distantPast) }).dropFirst(20) {
                jobs.removeValue(forKey: j.id)
            }
        }
    }

    // MARK: 通知

    private func notify(_ j: FetchJob) {
        let model = AppModel.shared
        let name = j.configName.isEmpty ? j.configId : j.configName
        // 不是当前这台服务器的取回：注明来自哪台
        let from = (j.serverId != currentServerId && !j.serverName.isEmpty) ? tr("fetch.notify.from", j.serverName) : nil
        switch j.state {
        case FetchJob.succeeded:
            let dir = j.dir ?? ""
            model.toasts.show("success", tr("fetch.notify.succeeded", name, j.files, Format.bytes(j.bytes)), message: from,
                              actionTitle: dir.isEmpty ? nil : tr("fetch.notify.open")) {
                FetchActions.revealLocal(dir)
            }
        case FetchJob.failed:
            model.toasts.show("error", tr("fetch.notify.failed", name, j.error ?? ""), message: from)
        case FetchJob.empty:
            let unmatched = j.unmatched.isEmpty ? nil : tr("runconfig.fetch.preview.unmatched", j.unmatched.joined(separator: "、"))
            model.toasts.show("warning", tr("fetch.notify.empty", name), message: [from, unmatched].compactMap { $0 }.joined(separator: "\n"))
        default:
            break // 取消是自己点的，不提示
        }
    }
}

/// 取回相关的操作（启动页、运行配置对话框、通知共用）
@MainActor
enum FetchActions {
    private static var model: AppModel { AppModel.shared }

    /// 在访达中显示本机的取回文件夹（连着远程也是本机路径，不能走 Actions.revealInFinder）
    static func revealLocal(_ path: String) {
        guard !path.isEmpty else { return }
        // 文件夹已经被删（或按保留次数移到了废纸篓）：退而显示它所在的文件夹
        let url = URL(fileURLWithPath: path)
        let target = FileManager.default.fileExists(atPath: path) ? url : url.deletingLastPathComponent()
        guard FileManager.default.fileExists(atPath: target.path) else { return }
        NSWorkspace.shared.activateFileViewerSelecting([target])
    }

    /// 立即取回：没设本机文件夹时提示并给「去设置」
    static func fetchNow(projectId: String, configId: String, configName: String) {
        Task {
            do {
                let api = try model.client()
                guard try await api.fetchTarget(projectId: projectId, configId: configId) != nil else {
                    model.toasts.show("warning", tr("launch.fetch.noTarget"), actionTitle: tr("launch.fetch.setUp")) {
                        openSettings(projectId: projectId, configId: configId)
                    }
                    return
                }
                let job = try await api.fetchStart(projectId: projectId, configId: configId, configName: configName)
                model.fetches.track(job)
            } catch {
                model.toasts.error(error, title: tr("launch.fetch.now"))
            }
        }
    }

    static func cancel(_ jobId: String) {
        model.perform(tr("launch.fetch.cancel")) { api in try await api.fetchCancel(jobId) }
    }

    /// 取回设置：打开运行配置对话框（要完整的工程，先取 project.get）
    static func openSettings(projectId: String, configId: String) {
        model.perform { api in
            let p = try await api.project(projectId)
            guard let c = p.runConfig(configId) else { return }
            RunConfigDialog.presentEdit(project: p, config: c)
        }
    }

    /// 本机内核连上后：把设了取回、已保存密钥的远程服务器交给本机内核盯着（界面切到别的服务器时也会自动取回）。失败静默忽略
    static func watchSavedServers(local: APIClient) async {
        guard let list = try? await local.fetchServers() else { return }
        for s in list where !s.watching {
            guard let saved = model.servers.existing(url: s.url, fingerprint: s.fingerprint),
                  let token = model.servers.token(saved.id), !token.isEmpty else { continue }
            _ = try? await local.fetchWatch(url: saved.url, fingerprint: saved.fingerprint, trusted: saved.trusted, token: token)
        }
    }
}
