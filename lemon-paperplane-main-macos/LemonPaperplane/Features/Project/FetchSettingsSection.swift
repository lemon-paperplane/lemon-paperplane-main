import AppKit
import PaperplaneKit
import SwiftUI

/// 运行配置对话框里「完成后取回」的编辑内容（docs/remote.md 第 7 节）。
/// 规则与时机存在服务器的工程上（fetch.setSpec），本机文件夹与保留次数存在本机内核（fetch.setTarget）。
struct FetchDraft: Equatable {
    struct Rule: Identifiable, Equatable {
        let id = UUID()
        var path: String
        var into: String

        static func == (a: Rule, b: Rule) -> Bool { a.path == b.path && a.into == b.into }
    }

    var rules: [Rule]
    var when: String
    var dir: String
    var keep: Int

    /// 没有规则时也留一行空的，打开就能直接写
    init(spec: FetchSpec? = nil, target: FetchTarget? = nil) {
        let r = (spec?.rules ?? []).map { Rule(path: $0.path, into: $0.into) }
        rules = r.isEmpty ? [Rule(path: "", into: "")] : r
        when = spec?.effectiveWhen ?? FetchWhen.success
        dir = target?.dir ?? ""
        keep = target?.keep ?? 0
    }

    /// 要保存的规则（去掉空行与首尾空格）
    var cleanRules: [FetchRule] {
        rules.compactMap { r in
            let p = r.path.trimmingCharacters(in: .whitespaces)
            return p.isEmpty ? nil : FetchRule(path: p, into: r.into.trimmingCharacters(in: .whitespaces))
        }
    }

    var cleanDir: String { dir.trimmingCharacters(in: .whitespaces) }

    /// 规则或时机和 other 不同（没有规则时时机不算）
    func specDiffers(from other: FetchDraft) -> Bool {
        let a = cleanRules, b = other.cleanRules
        return a != b || (!a.isEmpty && when != other.when)
    }

    func targetDiffers(from other: FetchDraft) -> Bool {
        cleanDir != other.cleanDir || (!cleanDir.isEmpty && keep != other.keep)
    }
}

struct FetchSettingsSection: View {
    let projectId: String
    let configName: String
    @Binding var draft: FetchDraft
    let showErrors: Bool

    @State private var preview: FetchMatch?
    @State private var previewError: String?
    @State private var previewing = false
    @State private var showFiles = false
    @Environment(\.theme) private var theme

    private static let keepChoices = [0, 1, 3, 5, 10, 20, 50]

    var body: some View {
        VStack(alignment: .leading, spacing: M.md) {
            HStack(spacing: M.xs) {
                Text(tr("runconfig.fetch")).font(.pp(.bodyStrong))
                PPInfoButton(text: tr("runconfig.fetch.info"))
            }
            row(tr("runconfig.fetch.when")) {
                PPDropdown(options: FetchWhen.all.map { .init(value: $0, title: tr("runconfig.fetch.when." + $0)) },
                           selection: $draft.when, minWidth: 180, maxWidth: 220)
                Spacer(minLength: 0)
            }
            HStack(alignment: .top, spacing: M.md) {
                HStack(spacing: M.xs) {
                    Text(tr("runconfig.fetch.files"))
                    PPInfoButton(text: tr("runconfig.fetch.files.info"))
                }
                .frame(width: M.formLabelWidth, alignment: .leading)
                .padding(.top, 6)
                VStack(alignment: .leading, spacing: M.sm) {
                    ForEach($draft.rules) { $rule in ruleRow($rule) }
                    PPButton(tr("runconfig.fetch.addRule"), icon: "plus", kind: .ghost, size: .small) {
                        draft.rules.append(.init(path: "", into: ""))
                    }
                    previewView
                }
            }
            row(tr("runconfig.fetch.dir")) {
                PPTextField(tr("runconfig.fetch.dir.placeholder"), text: $draft.dir, mono: true,
                            invalid: showErrors && !draft.cleanDir.isEmpty && draft.cleanRules.isEmpty)
                if !draft.cleanDir.isEmpty {
                    PPIconButton("x", help: tr("runconfig.fetch.dir.clear"), size: M.iconButtonSmall, iconSize: M.iconSmall) { draft.dir = "" }
                }
                PPButton(tr("runconfig.fetch.dir.choose"), action: chooseFolder)
            }
            if let hint = dirHint {
                Text(hint).font(.pp(.small)).foregroundColor(theme.textTertiary)
                    .lineLimit(2).truncationMode(.middle)
                    .padding(.leading, M.formLabelWidth + M.md)
            }
            row(tr("runconfig.fetch.keep")) {
                PPDropdown(options: keepOptions, selection: $draft.keep, minWidth: 180, maxWidth: 220)
                    .disabled(draft.cleanDir.isEmpty)
                PPInfoButton(text: tr("runconfig.fetch.keep.info"))
                Spacer(minLength: 0)
            }
        }
        .task(id: previewKey) { await refreshPreview() }
    }

    private func row<C: View>(_ title: String, @ViewBuilder _ c: () -> C) -> some View {
        HStack(spacing: M.md) {
            Text(title).frame(width: M.formLabelWidth, alignment: .leading)
            c()
        }
    }

    private func ruleRow(_ rule: Binding<FetchDraft.Rule>) -> some View {
        HStack(spacing: M.sm) {
            PPTextField(tr("runconfig.fetch.path.placeholder"), text: rule.path, mono: true)
            Text(tr("runconfig.fetch.into")).font(.pp(.small)).foregroundColor(theme.textSecondary)
                .opacity(rule.wrappedValue.path.hasPrefix("!") ? 0.4 : 1)
            PPTextField(tr("runconfig.fetch.into.placeholder"), text: rule.into, mono: true)
                .frame(width: 120)
                .disabled(rule.wrappedValue.path.trimmingCharacters(in: .whitespaces).hasPrefix("!"))
            PPIconButton("x", help: tr("runconfig.fetch.removeRule"), size: M.iconButtonSmall, iconSize: M.iconSmall) {
                let id = rule.wrappedValue.id
                draft.rules.removeAll { $0.id == id }
                if draft.rules.isEmpty { draft.rules = [.init(path: "", into: "")] }
            }
        }
    }

    // MARK: 本机文件夹

    private var keepOptions: [PPDropdown<Int>.Option] {
        var values = Self.keepChoices
        if !values.contains(draft.keep) { values.append(draft.keep); values.sort() }
        return values.map { .init(value: $0, title: $0 == 0 ? tr("runconfig.fetch.keep.all") : tr("runconfig.fetch.keep.recent", $0)) }
    }

    /// 文件夹下面一行：没设时说明这台电脑不会取回；设了就给出新文件夹名的样子
    private var dirHint: String? {
        if draft.cleanDir.isEmpty {
            return draft.cleanRules.isEmpty ? nil : tr("runconfig.fetch.dir.none")
        }
        let name = configName.trimmingCharacters(in: .whitespaces)
        return tr("runconfig.fetch.dir.hint", FetchNaming.folderName(configName: name.isEmpty ? "run" : name))
    }

    /// 永远是这台电脑上的文件夹：连着远程服务器也用系统的选择框，不用「选择服务器上的文件夹」
    private func chooseFolder() {
        let p = NSOpenPanel()
        p.canChooseDirectories = true
        p.canChooseFiles = false
        p.canCreateDirectories = true
        p.allowsMultipleSelection = false
        p.message = tr("runconfig.fetch.dir.placeholder")
        let cur = (draft.cleanDir as NSString).expandingTildeInPath
        var isDir: ObjCBool = false
        if !cur.isEmpty, FileManager.default.fileExists(atPath: cur, isDirectory: &isDir), isDir.boolValue {
            p.directoryURL = URL(fileURLWithPath: cur)
        } else {
            p.directoryURL = FileManager.default.urls(for: .downloadsDirectory, in: .userDomainMask).first
        }
        if p.runModal() == .OK, let url = p.url { draft.dir = url.path }
    }

    // MARK: 预览

    /// 规则改动后停 0.6 秒再匹配（task(id:) 换 id 时取消上一次）
    private var previewKey: String {
        draft.cleanRules.map { $0.path + "\u{1}" + $0.into }.joined(separator: "\u{2}")
    }

    private func refreshPreview() async {
        let rules = draft.cleanRules
        guard !rules.isEmpty else {
            preview = nil
            previewError = nil
            previewing = false
            return
        }
        try? await Task.sleep(nanoseconds: 600_000_000)
        guard !Task.isCancelled, let api = AppModel.shared.api else { return }
        previewing = true
        do {
            let m = try await api.fetchMatch(projectId: projectId, rules: rules)
            guard !Task.isCancelled else { return }
            preview = m
            previewError = nil
        } catch {
            guard !Task.isCancelled, !(error is CancellationError) else { return }
            preview = nil
            previewError = error.localizedDescription
        }
        previewing = false
    }

    @ViewBuilder private var previewView: some View {
        if draft.cleanRules.isEmpty {
            EmptyView()
        } else if previewing && preview == nil {
            HStack(spacing: M.xs) {
                PPSpinner(size: M.iconSmall)
                Text(tr("runconfig.fetch.preview.loading")).font(.pp(.small)).foregroundColor(theme.textTertiary)
            }
        } else if let previewError {
            Text(previewError).font(.pp(.small)).foregroundColor(theme.danger).fixedSize(horizontal: false, vertical: true)
        } else if let m = preview {
            VStack(alignment: .leading, spacing: M.xs) {
                HStack(spacing: M.sm) {
                    if m.files.isEmpty {
                        Text(tr("runconfig.fetch.preview.none")).font(.pp(.small)).foregroundColor(theme.warning)
                    } else {
                        Text(tr("runconfig.fetch.preview", m.files.count, Format.bytes(m.bytes)))
                            .font(.pp(.small)).foregroundColor(theme.textSecondary)
                        PPLink(title: showFiles ? tr("runconfig.fetch.preview.hide") : tr("runconfig.fetch.preview.show")) { showFiles.toggle() }
                    }
                    if previewing { PPSpinner(size: M.iconSmall) }
                }
                ForEach(m.unmatched, id: \.self) { r in
                    Text(tr("runconfig.fetch.preview.unmatched", r)).font(.pp(.small)).foregroundColor(theme.warning)
                        .lineLimit(1).truncationMode(.middle)
                }
                if m.truncated {
                    Text(tr("runconfig.fetch.preview.truncated")).font(.pp(.small)).foregroundColor(theme.textTertiary)
                }
                if showFiles && !m.files.isEmpty { fileList(m.files) }
            }
        }
    }

    private func fileList(_ files: [FetchFile]) -> some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 2) {
                ForEach(files) { f in
                    HStack(spacing: M.md) {
                        Text(f.dest).font(.pp(.monoSmall)).lineLimit(1).truncationMode(.middle)
                            .help(f.path)
                        Spacer(minLength: M.md)
                        Text(Format.bytes(f.size)).font(.pp(.monoSmall)).foregroundColor(theme.textTertiary)
                    }
                }
            }
            .padding(M.sm)
        }
        .frame(maxHeight: 140)
        .background(RoundedRectangle(cornerRadius: M.radiusMD).fill(theme.bgSubtle))
        .overlay(RoundedRectangle(cornerRadius: M.radiusMD).strokeBorder(theme.borderSubtle, lineWidth: 1))
    }
}
