import Foundation

// docs/remote.md 第 7 节「完成后取回」。
// 服务器这一侧（fetch.spec / setSpec / match）经网关转发给服务器；
// 这台电脑这一侧（fetch.target / setTarget / start / jobs / cancel）经网关调用时由本机内核处理，服务器身份取这条网关的；
// fetch.servers / fetch.watch 只能在本机内核上调。

public extension APIClient {
    // MARK: 服务器这一侧

    /// 运行配置的取回规则（没设为 nil）
    func fetchSpec(projectId: String, configId: String) async throws -> FetchSpec? {
        try await call("fetch.spec", ["projectId": .string(projectId), "configId": .string(configId)])
    }

    /// 设置取回规则；rules 为空时删掉设置（返回 nil）
    @discardableResult
    func fetchSetSpec(projectId: String, configId: String, rules: [FetchRule], when: String) async throws -> FetchSpec? {
        try await call("fetch.setSpec", [
            "projectId": .string(projectId), "configId": .string(configId),
            "rules": .array(rules.map(Self.ruleJSON)), "when": .string(FetchWhen.normalized(when)),
        ])
    }

    /// 现在匹配到的文件；传 rules 时预览未保存的规则（configId 可为空）
    func fetchMatch(projectId: String, configId: String? = nil, rules: [FetchRule]? = nil) async throws -> FetchMatch {
        try await call("fetch.match", jsonObject([
            "projectId": .string(projectId),
            "configId": configId.flatMap { $0.isEmpty ? nil : JSONValue.string($0) },
            "rules": rules.map { .array($0.map(Self.ruleJSON)) },
        ]), timeout: 120)
    }

    // MARK: 这台电脑这一侧

    /// 这台电脑上的取回文件夹（没设为 nil）
    func fetchTarget(projectId: String, configId: String) async throws -> FetchTarget? {
        try await call("fetch.target", ["projectId": .string(projectId), "configId": .string(configId)])
    }

    /// 设置这台电脑上的取回文件夹（dir 为空 = 删除）；configName 用来给新文件夹起名
    @discardableResult
    func fetchSetTarget(projectId: String, configId: String, dir: String, keep: Int, configName: String? = nil) async throws -> FetchTarget? {
        try await call("fetch.setTarget", jsonObject([
            "projectId": .string(projectId), "configId": .string(configId), "dir": .string(dir),
            "keep": .number(Double(keep)), "configName": configName.flatMap { $0.isEmpty ? nil : JSONValue.string($0) },
        ]))
    }

    /// 立即取回（同一个运行配置正在取回时返回那一次）
    func fetchStart(projectId: String, configId: String, configName: String? = nil, runId: String? = nil) async throws -> FetchJob {
        try await call("fetch.start", jsonObject([
            "projectId": .string(projectId), "configId": .string(configId),
            "configName": configName.flatMap { $0.isEmpty ? nil : JSONValue.string($0) },
            "runId": runId.flatMap { $0.isEmpty ? nil : JSONValue.string($0) },
        ]))
    }

    /// 当前服务器的取回：进行中的在前，然后是历史（新的在前）
    func fetchJobs(projectId: String? = nil, configId: String? = nil, active: Bool = false, limit: Int = 0) async throws -> [FetchJob] {
        try await call("fetch.jobs", jsonObject([
            "projectId": projectId.map(JSONValue.string), "configId": configId.map(JSONValue.string),
            "active": active ? .bool(true) : nil, "limit": limit > 0 ? .number(Double(limit)) : nil,
        ]))
    }

    func fetchCancel(_ id: String) async throws {
        try await send("fetch.cancel", ["id": .string(id)])
    }

    // MARK: 只在本机内核上调

    /// 设了取回的远程服务器（地址 + 指纹，不含密钥）
    func fetchServers() async throws -> [FetchServer] { try await call("fetch.servers") }

    /// 把一台服务器交给本机内核盯着（访问密钥只在内存里），返回服务器编号
    @discardableResult
    func fetchWatch(url: String, fingerprint: String, trusted: Bool, token: String) async throws -> String {
        let r: JSONValue = try await call("fetch.watch", [
            "url": .string(url), "fingerprint": .string(fingerprint), "trusted": .bool(trusted), "token": .string(token),
        ], timeout: Self.gatewayTimeout)
        return r["serverId"]?.stringValue ?? ""
    }

    private static func ruleJSON(_ r: FetchRule) -> JSONValue {
        let into = r.into.trimmingCharacters(in: .whitespaces)
        return jsonObject(["path": .string(r.path.trimmingCharacters(in: .whitespaces)), "into": into.isEmpty ? nil : .string(into)])
    }
}
