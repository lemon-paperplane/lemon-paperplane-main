import PaperplaneKit
import SwiftUI

// 自动升级的界面（docs/update.md 第 6 节）：右下角「新版本已准备好」卡片、设置里的「更新」分组、
// 远程服务器一键升级的提示行与升级中页面。

/// 主窗口右下角常驻卡片：App 的新版本下好了（不自动消失；「稍后」只在这次运行里不再提示这个版本）
struct UpdateReadyCard: View {
    @ObservedObject private var updates = AppModel.shared.updates
    @Environment(\.theme) private var theme

    var body: some View {
        if updates.showReadyCard, let s = updates.app {
            content(s)
                .transition(.move(edge: .trailing).combined(with: .opacity))
        }
    }

    private func content(_ s: UpdateStatus) -> some View {
        HStack(alignment: .top, spacing: M.md) {
            PPIcon("download", size: M.icon, color: theme.accent)
            VStack(alignment: .leading, spacing: M.xxs) {
                if updates.applying {
                    HStack(spacing: M.sm) {
                        PPSpinner(size: M.iconSmall)
                        Text(tr("update.state.applying")).font(.pp(.bodyStrong))
                    }
                } else {
                    Text(tr("update.ready.title", s.newVersion ?? "")).font(.pp(.bodyStrong)).fixedSize(horizontal: false, vertical: true)
                    if let notes = s.latest?.notes, !notes.isEmpty {
                        Text(tr("update.ready.notes", notes)).font(.pp(.small)).foregroundColor(theme.textSecondary)
                            .lineLimit(2).fixedSize(horizontal: false, vertical: true)
                    }
                    HStack(spacing: M.sm) {
                        PPButton(tr("update.restartNow"), icon: "refresh-cw", kind: .primary, size: .small) { UpdateActions.applyApp() }
                        PPButton(tr("update.later"), size: .small) { updates.dismiss() }
                    }
                    .padding(.top, M.xs)
                }
            }
            Spacer(minLength: 0)
        }
        .padding(M.md)
        .frame(width: 340, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: M.radiusLG).fill(theme.bgElevated)
            .shadow(color: .black.opacity(theme.isDark ? 0.45 : 0.16), radius: 12, y: 4))
        .overlay(RoundedRectangle(cornerRadius: M.radiusLG).strokeBorder(theme.border, lineWidth: 1))
    }
}

/// 设置 → 更新：App 的当前版本、状态、上次检查、检查更新、自动检查开关。
/// 都是这台电脑上的 App（appupdate.* 与本机内核的设置），连着远程服务器时也一样。
struct UpdateSettingsSection: View {
    @ObservedObject private var updates = AppModel.shared.updates
    @ObservedObject private var model = AppModel.shared
    /// 本机内核的 autoUpdate（连远程时 data.settings 是服务器的，所以单独读本机的）
    @State private var auto: Bool?
    @Environment(\.theme) private var theme

    var body: some View {
        PPSection(tr("update.section")) {
            PPCard {
                VStack(alignment: .leading, spacing: M.md) {
                    statusRow
                    PPDivider(subtle: true)
                    // 文案较长（英文），不放进固定宽度的标签列：开关在前、说明跟在后面
                    HStack(spacing: M.md) {
                        PPSwitch(isOn: Binding(get: { auto ?? updates.app?.auto ?? true }, set: setAuto(_:)))
                            .disabled(model.localAPI == nil)
                        HStack(spacing: M.xs) {
                            Text(tr("update.auto")).lineLimit(2).fixedSize(horizontal: false, vertical: true)
                            PPInfoButton(text: tr("update.auto.info"))
                        }
                        Spacer(minLength: 0)
                    }
                    .frame(minHeight: M.rowHeight)
                }
            }
        }
        .task(id: model.localInfo?.pid ?? 0) {
            guard let local = model.localAPI else { return }
            if let s = try? await local.settings() { auto = s.autoUpdate }
            if let st = try? await local.appUpdateStatus() { updates.applyApp(st) }
        }
    }

    private var statusRow: some View {
        let s = updates.app
        return HStack(alignment: .center, spacing: M.md) {
            VStack(alignment: .leading, spacing: 2) {
                Text(tr("update.version", s?.current ?? model.localInfo?.version ?? "-")).font(.pp(.bodyStrong))
                HStack(spacing: M.sm) {
                    if s?.isBusy == true { PPSpinner(size: M.iconSmall) }
                    Text(UpdateText.status(s)).font(.pp(.small)).foregroundColor(statusColor(s))
                        .lineLimit(3).fixedSize(horizontal: false, vertical: true).textSelection(.enabled)
                }
                if let d = s?.checkedAt {
                    Text(tr("update.lastChecked", VCSDate.short(d))).font(.pp(.small)).foregroundColor(theme.textTertiary)
                }
            }
            Spacer(minLength: M.md)
            if s?.isReady == true {
                PPButton(tr("update.restartNow"), icon: "refresh-cw", kind: .primary, size: .small) { UpdateActions.applyApp() }
            }
            PPButton(tr("update.check"), icon: "rotate-cw", size: .small, busy: s?.isBusy == true) { UpdateActions.checkApp(announce: true) }
                .disabled(model.localAPI == nil)
        }
    }

    private func statusColor(_ s: UpdateStatus?) -> Color {
        switch s?.state {
        case UpdateState.error: return theme.danger
        case UpdateState.ready: return theme.accent
        default: return theme.textSecondary
        }
    }

    private func setAuto(_ v: Bool) {
        auto = v
        guard let local = model.localAPI else { return }
        Task {
            do {
                let s = try await local.updateSettings(["autoUpdate": .bool(v)])
                auto = s.autoUpdate
                if !model.isRemote { model.applySettings(s) }
            } catch {
                auto = !v
                model.toasts.error(error, title: tr("settings.saveFailed"))
            }
        }
    }
}

/// 状态文字（设置、菜单共用）
enum UpdateText {
    static func status(_ s: UpdateStatus?) -> String {
        guard let s else { return "" }
        let v = s.newVersion ?? s.latest?.version ?? ""
        switch s.state {
        case UpdateState.checking: return tr("update.state.checking")
        case UpdateState.upToDate: return tr("update.state.uptodate")
        case UpdateState.downloading: return tr("update.state.downloading", v, Int(s.percent.rounded()))
        case UpdateState.ready: return tr("update.state.ready", v)
        case UpdateState.applying: return tr("update.state.applying")
        case UpdateState.available:
            return s.reason.isEmpty ? tr("update.state.available", v) : tr("update.state.available", v) + "\n" + s.reason
        case UpdateState.error: return s.error
        default:
            // 还没检查过：不能自动升级时说原因
            return s.supported ? "" : s.reason
        }
    }
}

/// 远程服务器有新版本：「服务器有新版本 x」+「升级服务器」（设置 → 服务器里当前那台的行下面用）
struct ServerUpdateLine: View {
    @ObservedObject private var updates = AppModel.shared.updates
    @Environment(\.theme) private var theme

    var body: some View {
        if let st = updates.server {
            HStack(spacing: M.sm) {
                if updates.serverCanUpgrade, let v = st.newVersion {
                    PPIcon("download", size: M.iconSmall, color: theme.accent)
                    Text(tr("server.update.available", v)).font(.pp(.small)).foregroundColor(theme.accent)
                    PPButton(tr("server.update.upgrade"), size: .small) { UpdateActions.upgradeServer() }
                } else if let u = updates.serverUpgrade {
                    PPSpinner(size: M.iconSmall)
                    Text(tr("server.update.inProgress", u.name)).font(.pp(.small)).foregroundColor(theme.textSecondary)
                } else if !st.current.isEmpty {
                    Text(tr("server.update.version", st.current)).font(.pp(.small)).foregroundColor(theme.textTertiary)
                }
            }
        }
    }
}

/// 远程服务器正在升级：内容区显示这个，代替「连不上」
struct ServerUpgradingView: View {
    let upgrade: UpdateStore.ServerUpgrade
    @Environment(\.theme) private var theme

    var body: some View {
        VStack(spacing: M.lg) {
            PPSpinner(size: M.iconLarge)
            Text(tr("server.update.inProgress", upgrade.name)).font(.pp(.title))
            if !upgrade.toVersion.isEmpty {
                Text("\(upgrade.fromVersion)  →  \(upgrade.toVersion)").font(.pp(.mono)).foregroundColor(theme.textSecondary)
            }
            PPButton(tr("server.backToLocal"), icon: "monitor") { AppModel.shared.switchServer(to: nil) }
                .padding(.top, M.sm)
        }
        .padding(M.huge)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
    }
}
