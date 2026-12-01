import Foundation

// docs/update.md 第 5 节。
// update.*：当前连接的那台自己的升级（连本机时是本机，连远程时是那台服务器——远程服务器一键升级用它）；
// appupdate.*：永远是这台电脑上的 App（经网关调用时由本机内核处理，不转发）。

public extension APIClient {
    // MARK: 当前服务器自己

    func updateStatus() async throws -> UpdateStatus { try await call("update.status", timeout: 10) }

    /// 马上检查（后台进行，结果看状态 / update.changed）
    @discardableResult
    func updateCheck() async throws -> UpdateStatus { try await call("update.check") }

    /// 更新并重启；没下载好就先下载、下好自动应用
    @discardableResult
    func updateApply(relaunch: String) async throws -> UpdateStatus {
        try await call("update.apply", ["relaunch": .string(relaunch)])
    }

    // MARK: 这台电脑上的 App

    func appUpdateStatus() async throws -> UpdateStatus { try await call("appupdate.status", timeout: 10) }

    @discardableResult
    func appUpdateCheck() async throws -> UpdateStatus { try await call("appupdate.check") }

    @discardableResult
    func appUpdateApply(relaunch: String = UpdateRelaunch.ui) async throws -> UpdateStatus {
        try await call("appupdate.apply", ["relaunch": .string(relaunch)])
    }
}
