import Foundation

// 完成后取回（docs/remote.md 第 7 节）：运行配置跑完后把服务器上的文件下载到这台电脑，每次一个新文件夹。
// 取哪些文件、什么时候取（FetchSpec）存在服务器的工程上；放到哪个文件夹（FetchTarget）存在本机内核。

/// 一条取回规则：path 相对工程根（或绝对路径），可含 * ? [..] **；以 ! 开头是排除。into = 取回文件夹里的子目录
public struct FetchRule: Codable, Hashable {
    @DefString public var path: String
    @DefString public var into: String

    public init(path: String, into: String = "") {
        self.path = path
        self.into = into
    }

    private enum CodingKeys: String, CodingKey { case path, into }

    public func encode(to encoder: Encoder) throws {
        var c = encoder.container(keyedBy: CodingKeys.self)
        try c.encode(path, forKey: .path)
        if !into.isEmpty { try c.encode(into, forKey: .into) }
    }

    /// 排除规则（! 开头）
    public var isExclude: Bool { path.trimmingCharacters(in: .whitespaces).hasPrefix("!") }
}

/// 运行结束后什么时候取回
public enum FetchWhen {
    /// 成功结束（退出码 0、不是用户停止）后自动取回（默认）
    public static let success = "success"
    /// 每次结束后（失败也取）
    public static let always = "always"
    /// 只手动
    public static let manual = "manual"

    public static let all = [success, always, manual]

    public static func normalized(_ s: String) -> String { all.contains(s) ? s : success }
}

/// 运行配置「完成后取回」里服务器这一侧的部分（fetch.spec / fetch.setSpec）
public struct FetchSpec: Codable, Hashable {
    @DefArray public var rules: [FetchRule]
    @DefString public var when: String

    public init(rules: [FetchRule] = [], when: String = FetchWhen.success) {
        self.rules = rules
        self.when = when
    }

    /// 规范化后的 when（空、未知值都按 success）
    public var effectiveWhen: String { FetchWhen.normalized(when) }
}

/// 这台电脑上的取回设置（fetch.target / fetch.setTarget）
public struct FetchTarget: Codable, Hashable {
    @DefString public var serverId: String
    @DefString public var serverName: String
    @DefString public var url: String
    @DefString public var fingerprint: String
    @DefBool public var trusted: Bool
    @DefString public var projectId: String
    @DefString public var configId: String
    @DefString public var configName: String
    /// 本机文件夹（绝对路径）：每次取回在里面新建一个文件夹
    @DefString public var dir: String
    /// 只保留最近几次（0 = 全部保留）
    @DefInt public var keep: Int
    public var updatedAt: Date?
}

/// 一次取回（本机内核执行；事件 fetch.changed 的 data）
public struct FetchJob: Codable, Hashable, Identifiable {
    public var id: String
    @DefString public var serverId: String
    @DefString public var serverName: String
    @DefString public var projectId: String
    @DefString public var configId: String
    @DefString public var configName: String
    public var runId: String?
    /// auto（运行结束后自动）| manual
    @DefString public var trigger: String
    /// running | succeeded | failed | cancelled | empty（一个文件都没匹配到）
    @DefString public var state: String
    @DefInt public var files: Int
    @DefInt public var doneFiles: Int
    @DefInt64 public var bytes: Int64
    @DefInt64 public var doneBytes: Int64
    /// 正在下载的文件（取回文件夹里的相对位置）
    public var current: String?
    /// 这次的本机文件夹（完成后才有）
    public var dir: String?
    @DefArray public var unmatched: [String]
    public var error: String?
    public var startedAt: Date?
    public var endedAt: Date?

    public init(id: String, serverId: String = "", projectId: String = "", configId: String = "", configName: String = "",
                state: String = FetchJob.running) {
        self.id = id
        self.serverId = serverId
        self.projectId = projectId
        self.configId = configId
        self.configName = configName
        self.state = state
    }

    public static let running = "running"
    public static let succeeded = "succeeded"
    public static let failed = "failed"
    public static let cancelled = "cancelled"
    public static let empty = "empty"

    public var isRunning: Bool { state == Self.running }

    /// 进度百分比 0～100；还没拿到文件清单时为 nil
    public var percent: Int? {
        guard isRunning, files > 0 else { return nil }
        if bytes > 0 { return Int(min(100, max(0, Double(doneBytes) / Double(bytes) * 100)).rounded(.down)) }
        return Int(Double(doneFiles) / Double(files) * 100)
    }
}

/// fetch.match 的一个文件
public struct FetchFile: Codable, Hashable, Identifiable {
    /// 下载用：工程内是相对工程根的路径（/ 分隔），工程外是绝对路径
    @DefString public var path: String
    /// 放进取回文件夹里的相对位置（/ 分隔）
    @DefString public var dest: String
    @DefInt64 public var size: Int64
    public var modTime: Date?
    public var id: String { dest + "\u{0}" + path }
}

/// fetch.match 的结果
public struct FetchMatch: Codable, Hashable {
    public var spec: FetchSpec?
    @DefArray public var files: [FetchFile]
    @DefInt64 public var bytes: Int64
    /// 一个文件都没匹配到的规则
    @DefArray public var unmatched: [String]
    /// 超过上限，只返回了前面的
    @DefBool public var truncated: Bool
}

/// fetch.servers：设了取回的远程服务器（不含密钥）
public struct FetchServer: Codable, Hashable, Identifiable {
    public var id: String
    @DefString public var name: String
    @DefString public var url: String
    @DefString public var fingerprint: String
    @DefBool public var trusted: Bool
    @DefBool public var watching: Bool
}

public extension ProjectSummary {
    /// 这个运行配置设了取回（返回 when），没设为 nil
    func fetchWhen(for configId: String) -> String? { fetch[configId] }
}

public extension Project {
    /// 运行配置的取回规则（没设为 nil）
    func fetchSpec(for configId: String) -> FetchSpec? {
        guard let s = fetch[configId], !s.rules.isEmpty else { return nil }
        return s
    }
}

public enum FetchNaming {
    /// 服务器编号：和内核 fetch.ServerIDOf 一致——新版本服务器用 system.info 的 instanceId，老版本用指纹或地址
    public static func serverId(instanceId: String, url: String, fingerprint: String) -> String {
        if !instanceId.isEmpty { return instanceId }
        if !fingerprint.isEmpty {
            var fp = fingerprint
            if fp.hasPrefix("sha256:") { fp = String(fp.dropFirst(7)) }
            return "fp:" + fp.lowercased()
        }
        return "url:" + url
    }

    private static let stamp: DateFormatter = {
        let f = DateFormatter()
        f.locale = Locale(identifier: "en_US_POSIX")
        f.dateFormat = "yyyyMMdd-HHmmss"
        return f
    }()

    /// 取回文件夹名：「运行配置名_日期时间」（和内核 safeName 一样替换两边系统都不能用的字符）
    public static func folderName(configName: String, at date: Date = Date()) -> String {
        safeName(configName) + "_" + stamp.string(from: date)
    }

    public static func safeName(_ s: String) -> String {
        let bad = Set("<>:\"/\\|?*")
        var out = String(s.trimmingCharacters(in: .whitespaces).map { c -> Character in
            if bad.contains(c) || (c.unicodeScalars.first.map { $0.value < 32 } ?? false) { return "_" }
            return c
        })
        while let f = out.first, f == "." || f == " " { out.removeFirst() }
        while let l = out.last, l == "." || l == " " { out.removeLast() }
        if out.count > 60 { out = String(out.prefix(60)) }
        return out.isEmpty ? "fetch" : out
    }
}
