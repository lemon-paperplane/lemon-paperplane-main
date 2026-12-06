import XCTest
@testable import PaperplaneKit

/// 对真实 daemon 的联调测试。默认跳过；设置 PAPERPLANE_LIVE_DATA_DIR=<独立实例的数据目录> 后运行。
final class LiveDaemonTests: XCTestCase {
    private func manager() throws -> DaemonManager {
        guard let dir = ProcessInfo.processInfo.environment["PAPERPLANE_LIVE_DATA_DIR"], !dir.isEmpty else {
            throw XCTSkip("未设置 PAPERPLANE_LIVE_DATA_DIR")
        }
        return DaemonManager(dataDir: URL(fileURLWithPath: dir))
    }

    /// 登录会话已结束的 daemon 要被换掉。准备：在已结束的会话里（比如注销前启动、至今没退的 daemon 开的终端里）
    /// 用 PAPERPLANE_DATA_DIR 指向独立目录启动 `paperplane daemon --detach`，再带上
    /// PAPERPLANE_LIVE_STALE=1、PAPERPLANE_LIVE_DATA_DIR、PAPERPLANE_DATA_DIR（同一目录）、PAPERPLANE_BIN 运行。
    func testReplacesDaemonWhoseLoginSessionEnded() async throws {
        guard ProcessInfo.processInfo.environment["PAPERPLANE_LIVE_STALE"] == "1" else {
            throw XCTSkip("未设置 PAPERPLANE_LIVE_STALE")
        }
        let m = try manager()
        guard let (_, before) = await m.probe() else { return XCTFail("daemon 不可达") }
        XCTAssertEqual(before.loginSession?.alive, false, "前提：daemon 要在已结束的登录会话里")
        let (_, after) = try await m.connect()
        XCTAssertNotEqual(after.pid, before.pid)
        XCTAssertEqual(after.loginSession?.alive, true)
        XCTAssertTrue(m.takeRenewedStaleSession())
        XCTAssertFalse(m.takeRenewedStaleSession(), "读一次后清掉")
    }

    func testCallsAndDecoding() async throws {
        let m = try manager()
        guard let (api, info) = await m.probe() else { return XCTFail("daemon 不可达") }
        XCTAssertFalse(info.version.isEmpty)
        _ = try await api.workspaces()
        _ = try await api.projects()
        _ = try await api.runs()
        _ = try await api.tasks()
        _ = try await api.settings()
        _ = try await api.contributions()
        _ = try await api.plugins()
        _ = try await api.toolchainKinds()
        _ = try await api.toolchains()
        _ = try await api.mirrorsStatus()
        _ = try await api.mcpConfig()
        _ = try await api.pendingPrompts()
        let ops = try await api.ops()
        XCTAssertGreaterThan(ops.arrayValue?.count ?? 0, 50)
        // 错误信封
        do {
            _ = try await api.project("no-such-project")
            XCTFail("应当报错")
        } catch let e as APIError {
            XCTAssertEqual(e.code, "not_found")
        }
        // 插件图标
        let svg = try await api.pluginFile(pluginId: "python", path: "icons/python.svg")
        XCTAssertFalse(try SVGParser.parse(svg).shapes.isEmpty)
    }

    /// 自动升级：update.* 与 appupdate.* 在本机接口上都是这个内核自己的；隔离数据目录下不能自动升级（给出原因）
    func testUpdateStatus() async throws {
        let m = try manager()
        guard let (api, info) = await m.probe() else { return XCTFail("daemon 不可达") }
        let s = try await api.updateStatus()
        XCTAssertEqual(s.current, info.version)
        XCTAssertFalse(s.state.isEmpty)
        let a = try await api.appUpdateStatus()
        XCTAssertEqual(a.current, info.version)
        if !s.supported { XCTAssertFalse(s.reason.isEmpty) }
        let st = try await api.settings()
        XCTAssertEqual(s.auto, st.autoUpdate)
    }

    func testEventStreamHello() async throws {
        let m = try manager()
        guard let (api, _) = await m.probe() else { return XCTFail("daemon 不可达") }
        let exp = expectation(description: "hello")
        let stream = EventStream()
        stream.start(client: api) { u in
            if case .event(let e) = u, e.type == EventType.hello { exp.fulfill() }
        }
        await fulfillment(of: [exp], timeout: 5)
        stream.stop()
    }

    func testConsoleStreamReplaysAndEnds() async throws {
        let m = try manager()
        guard let (api, _) = await m.probe() else { return XCTFail("daemon 不可达") }
        guard let run = try await api.runs().first(where: { !$0.isActive && $0.lines > 0 }) else {
            throw XCTSkip("没有已结束且有日志的运行")
        }
        let gotLines = expectation(description: "lines")
        gotLines.assertForOverFulfill = false
        let ended = expectation(description: "end")
        let box = LinesBox()
        let s = ConsoleStream(consoleId: run.id, since: 0)
        s.start(client: api) { u in
            switch u {
            case .lines(let l, _):
                // 只有实时尾部的消息不算回放的行
                if !l.isEmpty { box.add(l.count); gotLines.fulfill() }
            case .ended: ended.fulfill()
            case .disconnected: break
            }
        }
        await fulfillment(of: [gotLines, ended], timeout: 10)
        s.stop()
        XCTAssertGreaterThan(box.count, 0)
        // run.logs 尾部
        let logs = try await api.logs(consoleId: run.id, tail: 3)
        XCTAssertLessThanOrEqual(logs.lines.count, 3)
    }

    /// 完成后取回：规则存服务器、文件夹存本机，立即取回 → 新文件夹里有文件；进度事件能解码（本机内核既是服务器也是客户端）
    func testFetchRoundTrip() async throws {
        let m = try manager()
        guard let (api, info) = await m.probe() else { return XCTFail("daemon 不可达") }
        XCTAssertFalse(info.instanceId.isEmpty)
        let fm = FileManager.default
        let root = fm.temporaryDirectory.appendingPathComponent("pp-fetch-\(UUID().uuidString)")
        let proj = root.appendingPathComponent("proj"), out = root.appendingPathComponent("out")
        try fm.createDirectory(at: proj.appendingPathComponent("dist/lib"), withIntermediateDirectories: true)
        try Data("exe".utf8).write(to: proj.appendingPathComponent("dist/app.exe"))
        try Data("dll".utf8).write(to: proj.appendingPathComponent("dist/lib/a.dll"))
        try Data("pdb".utf8).write(to: proj.appendingPathComponent("dist/app.pdb"))
        defer { try? fm.removeItem(at: root) }
        let ws = try await api.workspaces()
        let p = try await api.importProject(path: proj.path, workspaceId: try XCTUnwrap(ws.first?.id))
        defer { Task { try? await api.removeProject(p.id) } }
        let c = try await api.launchAddCommand(projectId: p.id, name: "build release", command: "echo ok", cwd: "")

        // 预览未保存的规则
        let pv = try await api.fetchMatch(projectId: p.id, rules: [FetchRule(path: "dist/**"), FetchRule(path: "!*.pdb"), FetchRule(path: "dist/*.msi")])
        XCTAssertEqual(pv.files.map(\.dest).sorted(), ["app.exe", "lib/a.dll"])
        XCTAssertEqual(pv.unmatched, ["dist/*.msi"])
        // 规则（服务器）
        let none = try await api.fetchSpec(projectId: p.id, configId: c.configId)
        XCTAssertNil(none)
        let spec = try await api.fetchSetSpec(projectId: p.id, configId: c.configId, rules: [FetchRule(path: "dist/**", into: "bin"), FetchRule(path: "!*.pdb")], when: FetchWhen.manual)
        XCTAssertEqual(spec?.effectiveWhen, FetchWhen.manual)
        let saved = try await api.fetchSpec(projectId: p.id, configId: c.configId)
        XCTAssertEqual(saved?.rules.first?.into, "bin")
        let summary = try await api.projects().first { $0.id == p.id }
        XCTAssertEqual(summary?.fetchWhen(for: c.configId), FetchWhen.manual)
        let full = try await api.project(p.id)
        XCTAssertEqual(full.fetchSpec(for: c.configId)?.rules.count, 2)
        // 没设本机文件夹时立即取回报错
        do {
            _ = try await api.fetchStart(projectId: p.id, configId: c.configId)
            XCTFail("应当报错")
        } catch let e as APIError {
            XCTAssertEqual(e.code, APIError.codeUserError)
        }
        // 本机文件夹
        let t = try await api.fetchSetTarget(projectId: p.id, configId: c.configId, dir: out.path, keep: 3, configName: "build release")
        XCTAssertEqual(t?.dir, out.path)
        let t2 = try await api.fetchTarget(projectId: p.id, configId: c.configId)
        XCTAssertEqual(t2?.keep, 3)

        let events = EventStream()
        let gotEnd = expectation(description: "fetch.changed ended")
        gotEnd.assertForOverFulfill = false
        events.start(client: api) { u in
            if case .event(let e) = u, e.type == EventType.fetch, let j = try? e.decode(FetchJob.self), !j.isRunning { gotEnd.fulfill() }
        }
        try await Task.sleep(nanoseconds: 300_000_000)
        let job = try await api.fetchStart(projectId: p.id, configId: c.configId, configName: "build release")
        XCTAssertEqual(job.trigger, "manual")
        await fulfillment(of: [gotEnd], timeout: 20)
        events.stop()
        let done = try await api.fetchJobs(projectId: p.id, configId: c.configId).first { $0.id == job.id }
        XCTAssertEqual(done?.state, FetchJob.succeeded)
        let dir = try XCTUnwrap(done?.dir)
        XCTAssertTrue(URL(fileURLWithPath: dir).lastPathComponent.hasPrefix("build release_"))
        XCTAssertTrue(fm.fileExists(atPath: dir + "/bin/app.exe"))
        XCTAssertTrue(fm.fileExists(atPath: dir + "/bin/lib/a.dll"))
        XCTAssertFalse(fm.fileExists(atPath: dir + "/bin/app.pdb"))
        // 本机自己不在「要盯的远程服务器」里
        let servers = try await api.fetchServers()
        XCTAssertEqual(servers, [])
        // 删掉本机设置与规则
        let cleared = try await api.fetchSetTarget(projectId: p.id, configId: c.configId, dir: "", keep: 0)
        XCTAssertNil(cleared)
        let removed = try await api.fetchSetSpec(projectId: p.id, configId: c.configId, rules: [], when: FetchWhen.success)
        XCTAssertNil(removed)
    }
}

private final class LinesBox: @unchecked Sendable {
    private let lock = NSLock()
    private var n = 0
    func add(_ k: Int) { lock.lock(); n += k; lock.unlock() }
    var count: Int { lock.lock(); defer { lock.unlock() }; return n }
}
