import Foundation

// 自动升级（docs/update.md）：每个内核自己查新版本、在后台下载并校验，ready 后「更新并重启」。
// update.* 是当前连接的那台（本机或经网关的服务器）自己的；appupdate.* 永远是这台电脑上的 App（经网关时由本机内核处理）。

/// 新版本信息
public struct UpdateRelease: Codable, Hashable {
    @DefString public var version: String
    @DefString public var commit: String
    @DefString public var publishedAt: String
    /// 提交说明第一行
    @DefString public var notes: String
    @DefInt public var size: Int

    public init(version: String, notes: String = "", size: Int = 0) {
        self.version = version
        self.notes = notes
        self.size = size
    }
}

/// update.status / appupdate.status 的状态
public enum UpdateState {
    public static let idle = "idle"
    public static let checking = "checking"
    public static let upToDate = "uptodate"
    /// 有新版本，但这份程序不能自动升级（开发构建等），或还没开始下载
    public static let available = "available"
    public static let downloading = "downloading"
    /// 已下载并校验，点「更新并重启」即可
    public static let ready = "ready"
    public static let applying = "applying"
    public static let error = "error"
}

/// 升级后怎么重新打开：ui = 打开窗口（用户在这台电脑上点的），background = 只在菜单栏（远程服务器）
public enum UpdateRelaunch {
    public static let ui = "ui"
    public static let background = "background"
}

/// update.status 的结果，也是 update.changed / appupdate.changed 事件的数据
public struct UpdateStatus: Codable, Hashable {
    @DefString public var current: String
    /// mac-app | windows-setup | windows-zip | linux-binary；不能升级时为空
    @DefString public var kind: String
    @DefBool public var supported: Bool
    /// 不能自动升级的原因
    @DefString public var reason: String
    @DefString public var state: String
    public var latest: UpdateRelease?
    /// 下载进度 0～100
    @DefDouble public var percent: Double
    @DefString public var error: String
    /// github、镜像主机名或 cache
    @DefString public var source: String
    public var checkedAt: Date?
    /// 自动检查（设置 autoUpdate）
    @DefBool public var auto: Bool

    public init(current: String = "", supported: Bool = false, state: String = UpdateState.idle, latest: UpdateRelease? = nil) {
        self.current = current
        self.supported = supported
        self.state = state
        self.latest = latest
    }

    /// 新版本号（有新版本时）
    public var newVersion: String? {
        guard let v = latest?.version, !v.isEmpty, v != current else { return nil }
        switch state {
        case UpdateState.available, UpdateState.downloading, UpdateState.ready, UpdateState.applying: return v
        case UpdateState.error: return Self.isNewer(v, than: current) ? v : nil
        default: return nil
        }
    }

    /// 已下载好，可以「更新并重启」
    public var isReady: Bool { state == UpdateState.ready && supported && newVersion != nil }

    /// 正在检查或下载
    public var isBusy: Bool { state == UpdateState.checking || state == UpdateState.downloading }

    /// 能让它升级（一键升级服务器的按钮）：有新版本且这份程序能自动升级
    public var canUpgrade: Bool { supported && newVersion != nil && state != UpdateState.applying }

    /// 按数字逐段比较版本号（0.1.15 > 0.1.9）
    public static func isNewer(_ a: String, than b: String) -> Bool {
        func parts(_ s: String) -> [Int]? {
            let t = s.hasPrefix("v") ? String(s.dropFirst()) : s
            let p = t.split(separator: ".").map { Int($0) }
            return p.contains(nil) || p.isEmpty ? nil : p.compactMap { $0 }
        }
        guard let x = parts(a), let y = parts(b) else { return false }
        for i in 0..<max(x.count, y.count) {
            let p = i < x.count ? x[i] : 0, q = i < y.count ? y[i] : 0
            if p != q { return p > q }
        }
        return false
    }
}
