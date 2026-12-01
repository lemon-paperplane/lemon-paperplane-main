import PaperplaneKit
import SwiftUI

/// 新建 / 编辑 / 复制运行配置：选模块 → 选类型（runconfig.types）→ 按类型的 Options 渲染表单。
struct RunConfigDialog: View {
    enum Mode { case create, edit(RunConfig), duplicate(RunConfig) }

    let id: String
    let project: Project
    let mode: Mode

    @State private var moduleId: String
    @State private var choices: [RunConfigTypeChoice] = []
    @State private var typeId = ""
    @State private var name: String
    @State private var values: [String: JSONValue]
    @State private var env: [(String, String)]
    @State private var loading = false
    @State private var busy = false
    @State private var error: String?
    @State private var showErrors = false
    /// 实时下拉选项（如已连接设备），覆盖分析时取的快照
    @State private var liveOptions: [String: [Option]] = [:]
    /// 连着远程服务器时运行地址的打开方式（runconfig.setRemoteLinks；至少选一个）
    @State private var remoteLinks: RemoteLinks
    private let initialRemoteLinks: RemoteLinks
    /// 完成后取回：编辑中的内容与打开时的内容（保存时只写有变化的部分；新建、复制时打开时的内容为空）
    @State private var fetch: FetchDraft
    @State private var fetchInitial = FetchDraft()
    @ObservedObject private var data = AppModel.shared.data
    @Environment(\.theme) private var theme

    init(id: String, project: Project, mode: Mode) {
        self.id = id
        self.project = project
        self.mode = mode
        switch mode {
        case .create:
            _moduleId = State(initialValue: project.modules.first?.id ?? "")
            _name = State(initialValue: "")
            _values = State(initialValue: [:])
            _env = State(initialValue: [])
            initialRemoteLinks = .both
            _fetch = State(initialValue: FetchDraft())
        case .edit(let c), .duplicate(let c):
            initialRemoteLinks = project.remoteLinks(for: c.id)
            // 规则先用工程里带的（立刻显示），本机文件夹打开后再从本机内核取（loadFetch）
            let draft = FetchDraft(spec: project.fetchSpec(for: c.id))
            _fetch = State(initialValue: draft)
            if case .edit = mode { _fetchInitial = State(initialValue: draft) }
            _moduleId = State(initialValue: c.moduleId ?? project.modules.first?.id ?? "")
            _name = State(initialValue: { if case .duplicate = mode { return c.name + " " + tr("runconfig.copySuffix") } else { return c.name } }())
            _values = State(initialValue: c.options)
            _env = State(initialValue: c.env.map { ($0.key, $0.value) }.sorted { $0.0 < $1.0 })
            _typeId = State(initialValue: c.type)
        }
        _remoteLinks = State(initialValue: initialRemoteLinks)
    }

    static func presentNew(project: Project) {
        let id = "runconfig-new"
        AppModel.shared.dialogs.present(id: id) { RunConfigDialog(id: id, project: project, mode: .create) }
    }

    static func presentEdit(project: Project, config: RunConfig) {
        let id = "runconfig-edit-" + config.id
        AppModel.shared.dialogs.present(id: id) { RunConfigDialog(id: id, project: project, mode: .edit(config)) }
    }

    static func presentDuplicate(project: Project, config: RunConfig) {
        let id = "runconfig-dup-" + config.id
        AppModel.shared.dialogs.present(id: id) { RunConfigDialog(id: id, project: project, mode: .duplicate(config)) }
    }

    private var isEdit: Bool { if case .edit = mode { return true }; return false }
    private var isCreate: Bool { if case .create = mode { return true }; return false }

    private var module: Module? { project.module(moduleId) }

    /// 当前类型的表单字段
    private var fields: [FormField] {
        if let c = choices.first(where: { $0.type.id == typeId }) { return c.type.options }
        let plugin: String? = { if case .edit(let c) = mode { return c.plugin }; if case .duplicate(let c) = mode { return c.plugin }; return nil }()
        return data.contributions.runConfigType(plugin: plugin, type: typeId)?.options ?? []
    }

    private var optionValues: [String: [Option]] {
        var o = module?.optionValues ?? [:]
        if let c = choices.first(where: { $0.type.id == typeId }) {
            for (k, v) in c.optionValues { o[k] = v }
        }
        for (k, v) in liveOptions { o[k] = v }
        return o
    }

    /// 本类配置里标了 live 的 optionsFrom 键
    private var liveKeys: [String] { Array(Set(fields.filter(\.live).compactMap(\.optionsFrom))).sorted() }

    /// 对话框打开期间每 4 秒刷新一次（插拔设备后下拉框跟着变）；对话框关闭时任务自动取消
    private func refreshLiveOptions() async {
        let keys = liveKeys
        guard !keys.isEmpty else { return }
        while !Task.isCancelled {
            if let api = AppModel.shared.api,
               let v = try? await api.liveOptions(projectId: project.id, moduleId: moduleId, keys: keys), !Task.isCancelled {
                for (k, o) in v where liveOptions[k] != o { liveOptions[k] = o }
            }
            try? await Task.sleep(nanoseconds: 4_000_000_000)
        }
    }

    var body: some View {
        PPDialog(title: isEdit ? tr("runconfig.edit") : tr("runconfig.new"), width: M.dialogWidthLarge, onClose: close) {
            VStack(alignment: .leading, spacing: M.md) {
                if project.modules.count > 1 {
                    row(tr("project.module")) {
                        PPDropdown(options: project.modules.map { .init(value: $0.id, title: $0.name, detail: $0.relDir.isEmpty ? nil : $0.relDir) },
                                   selection: $moduleId, fullWidth: true)
                            .disabled(isEdit)
                    }
                }
                row(tr("runconfig.type")) {
                    if isCreate {
                        if loading {
                            PPSpinner(size: M.iconSmall)
                        } else {
                            PPDropdown(options: choices.map { .init(value: $0.type.id, title: $0.type.name,
                                                                    icon: IconSource.parse($0.type.icon, pluginId: $0.type.plugin)) },
                                       selection: $typeId, placeholder: tr("form.choose"), fullWidth: true)
                        }
                    } else {
                        Text(data.contributions.runConfigType(plugin: nil, type: typeId)?.name ?? typeId)
                            .frame(maxWidth: .infinity, alignment: .leading)
                    }
                }
                row(tr("common.name")) { PPTextField("", text: $name, invalid: showErrors && name.trimmingCharacters(in: .whitespaces).isEmpty) }
                if !fields.isEmpty {
                    PPDivider(subtle: true)
                    FormView(fields: fields, values: $values, optionValues: optionValues, showErrors: showErrors)
                }
                PPDivider(subtle: true)
                HStack(alignment: .top, spacing: M.md) {
                    Text(tr("config.env")).frame(width: M.formLabelWidth, alignment: .leading).padding(.top, 6)
                    KeyValueEditor(pairs: $env)
                }
                if AppModel.shared.isRemote {
                    PPDivider(subtle: true)
                    remoteLinksRow
                }
                PPDivider(subtle: true)
                FetchSettingsSection(projectId: project.id, configName: name, draft: $fetch, showErrors: showErrors)
                if let error { PPAlert(tone: "danger", title: error) }
            }
        } footer: {
            PPButton(tr("common.cancel"), action: close).keyboardShortcut(.cancelAction)
            PPButton(isEdit ? tr("common.save") : tr("common.create"), kind: .primary, busy: busy, action: submit)
                .keyboardShortcut(.defaultAction)
                .disabled(typeId.isEmpty)
        }
        .task(id: moduleId) { await loadTypes() }
        .task { await loadFetch() }
        .task(id: moduleId + "|" + typeId + "|" + liveKeys.joined(separator: ",")) { await refreshLiveOptions() }
        .onChange(of: typeId) { t in
            if isCreate {
                values = FormView.initialValues(fields, [:])
                if name.isEmpty || choices.contains(where: { $0.type.name == name }) {
                    name = choices.first { $0.type.id == t }?.type.name ?? name
                }
            }
        }
    }

    private func row<C: View>(_ title: String, @ViewBuilder _ c: () -> C) -> some View {
        HStack(spacing: M.md) {
            Text(title).frame(width: M.formLabelWidth, alignment: .leading)
            c()
        }
    }

    /// 远程访问方式：端口转发到本机 / 服务器地址（至少选一个：取消最后一个时不生效）
    private var remoteLinksRow: some View {
        HStack(spacing: M.md) {
            HStack(spacing: M.xs) {
                Text(tr("runconfig.remoteLinks"))
                PPInfoButton(text: tr("runconfig.remoteLinks.info"))
            }
            .frame(width: M.formLabelWidth, alignment: .leading)
            PPCheckbox(isOn: Binding(get: { remoteLinks.forward }, set: { v in
                if v || remoteLinks.direct { remoteLinks.forward = v }
            }), label: tr("runconfig.remoteLinks.forward"))
            PPCheckbox(isOn: Binding(get: { remoteLinks.direct }, set: { v in
                if v || remoteLinks.forward { remoteLinks.direct = v }
            }), label: tr("runconfig.remoteLinks.direct"))
            Spacer(minLength: 0)
        }
    }

    private func loadTypes() async {
        guard !moduleId.isEmpty else { return }
        loading = true
        defer { loading = false }
        do {
            choices = try await AppModel.shared.client().runConfigTypes(projectId: project.id, moduleId: moduleId)
            if isCreate, !choices.contains(where: { $0.type.id == typeId }) { typeId = choices.first?.type.id ?? "" }
        } catch {
            if isCreate { self.error = error.localizedDescription }
        }
    }

    /// 编辑 / 复制：从服务器取最新的规则、从本机内核取本机文件夹（复制时一起带到新配置上）
    private func loadFetch() async {
        let source: RunConfig? = { if case .edit(let c) = mode { return c }; if case .duplicate(let c) = mode { return c }; return nil }()
        guard let source, let api = AppModel.shared.api else { return }
        async let sp = api.fetchSpec(projectId: project.id, configId: source.id)
        async let tg = api.fetchTarget(projectId: project.id, configId: source.id)
        let spec = (try? await sp) ?? project.fetchSpec(for: source.id)
        let target = (try? await tg) ?? nil
        let loaded = FetchDraft(spec: spec, target: target)
        // 用户还没动过才替换（取回来之前已经开始编辑的不覆盖）
        if fetch == fetchInitial || fetch == FetchDraft(spec: project.fetchSpec(for: source.id)) { fetch = loaded }
        if isEdit { fetchInitial = loaded }
    }

    /// 保存取回设置：规则有变化写服务器，本机文件夹有变化（或配置改了名、文件夹名要跟着变）写本机内核
    private func saveFetch(api: APIClient, configId: String, name: String, renamed: Bool) async throws {
        if fetch.specDiffers(from: fetchInitial) {
            try await api.fetchSetSpec(projectId: project.id, configId: configId, rules: fetch.cleanRules, when: fetch.when)
        }
        if fetch.targetDiffers(from: fetchInitial) || (renamed && !fetch.cleanDir.isEmpty) {
            try await api.fetchSetTarget(projectId: project.id, configId: configId, dir: fetch.cleanDir, keep: fetch.keep, configName: name)
        }
    }

    private func close() { AppModel.shared.dialogs.dismiss(id) }

    private func submit() {
        let n = name.trimmingCharacters(in: .whitespaces)
        if n.isEmpty || !FormView.missingRequired(fields, values).isEmpty {
            showErrors = true
            return
        }
        // 只设了本机文件夹、没写要取回的文件
        if !fetch.cleanDir.isEmpty && fetch.cleanRules.isEmpty {
            showErrors = true
            error = tr("runconfig.fetch.needRules")
            return
        }
        busy = true
        error = nil
        var envDict: [String: String] = [:]
        for (k, v) in env where !k.isEmpty { envDict[k] = v }
        let opts = FormView.normalized(fields, values)
        Task {
            do {
                let api = try AppModel.shared.client()
                var configId = ""
                var renamed = false
                switch mode {
                case .edit(let c):
                    _ = try await api.updateRunConfig(projectId: project.id, configId: c.id, name: n, options: opts, env: envDict)
                    configId = c.id
                    renamed = c.name != n
                case .create, .duplicate:
                    let c = try await api.createRunConfig(projectId: project.id, moduleId: moduleId, type: typeId, name: n,
                                                          options: opts, env: envDict)
                    AppModel.shared.nav.selectedConfig[project.id] = c.id
                    configId = c.id
                }
                // 新建的配置没有记录（= 两种都要）；只在和原来不同时写
                let before: RemoteLinks = isEdit ? initialRemoteLinks : .both
                if AppModel.shared.isRemote, remoteLinks != before, !configId.isEmpty {
                    try await api.setRemoteLinks(projectId: project.id, configId: configId,
                                                 forward: remoteLinks.forward, direct: remoteLinks.direct)
                }
                if !configId.isEmpty {
                    try await saveFetch(api: api, configId: configId, name: n, renamed: renamed)
                }
                AppModel.shared.bus.projectChanged.send(project.id)
                close()
            } catch {
                self.error = error.localizedDescription
            }
            busy = false
        }
    }
}
