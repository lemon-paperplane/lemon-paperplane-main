import XCTest
@testable import PaperplaneKit

/// 「完成后取回」的模型解码与辅助函数（JSON 形状照内核 internal/model、internal/fetch、internal/engine/fetch.go）
final class FetchTests: XCTestCase {
    private func decode<T: Decodable>(_ json: String, as: T.Type = T.self) throws -> T {
        try APIClient.decodeEnvelope(Data(json.utf8), status: 200)
    }

    func testSpecAndNull() throws {
        let s: FetchSpec? = try decode(#"{"result":{"rules":[{"path":"dist/**"},{"path":"!*.pdb"},{"path":"out/*.dll","into":"lib"}],"when":"always"}}"#)
        let spec = try XCTUnwrap(s)
        XCTAssertEqual(spec.rules.count, 3)
        XCTAssertEqual(spec.rules[2].into, "lib")
        XCTAssertEqual(spec.rules[0].into, "")
        XCTAssertTrue(spec.rules[1].isExclude)
        XCTAssertEqual(spec.effectiveWhen, FetchWhen.always)
        // 没设置时内核回 null
        let none: FetchSpec? = try decode(#"{"result":null}"#)
        XCTAssertNil(none)
        // when 缺省 / 未知按 success
        let s2: FetchSpec = try decode(#"{"result":{"rules":null}}"#)
        XCTAssertEqual(s2.rules, [])
        XCTAssertEqual(s2.effectiveWhen, FetchWhen.success)
    }

    func testRuleEncodingOmitsEmptyInto() throws {
        let d = try JSONCoding.encoder.encode([FetchRule(path: "dist/*.exe"), FetchRule(path: "a", into: "x")])
        XCTAssertEqual(String(decoding: d, as: UTF8.self), #"[{"path":"dist\/*.exe"},{"into":"x","path":"a"}]"#)
    }

    func testTarget() throws {
        let t: FetchTarget? = try decode(#"""
        {"result":{"serverId":"9f2c00aa11bb22cc33dd44ee","serverName":"WIN-BUILD","url":"https://192.0.2.20:47290",
          "fingerprint":"sha256:abcd","projectId":"p1","configId":"c1","configName":"build release",
          "dir":"/tmp/out","keep":2,"updatedAt":"2026-12-01T15:30:12.123456789+08:00"}}
        """#)
        let target = try XCTUnwrap(t)
        XCTAssertEqual(target.keep, 2)
        XCTAssertEqual(target.dir, "/tmp/out")
        XCTAssertFalse(target.trusted)
        XCTAssertNotNil(target.updatedAt)
    }

    func testJobsAndPercent() throws {
        let jobs: [FetchJob] = try decode(#"""
        {"result":[
          {"id":"f1-1","serverId":"s","serverName":"WIN","projectId":"p","configId":"c","configName":"build","trigger":"auto",
           "state":"running","files":4,"doneFiles":1,"bytes":1000,"doneBytes":250,"current":"lib/a.dll","startedAt":"2026-12-01T15:30:12+08:00"},
          {"id":"f1-0","serverId":"s","serverName":"WIN","projectId":"p","configId":"c","configName":"build","runId":"r1","trigger":"manual",
           "state":"succeeded","files":3,"doneFiles":3,"bytes":0,"doneBytes":0,"dir":"/tmp/out/build_20261201-153012",
           "unmatched":["dist/*.msi"],"startedAt":"2026-12-01T15:30:12+08:00","endedAt":"2026-12-01T15:30:20+08:00"}
        ]}
        """#)
        XCTAssertEqual(jobs.count, 2)
        XCTAssertTrue(jobs[0].isRunning)
        XCTAssertEqual(jobs[0].percent, 25)
        XCTAssertNil(jobs[0].runId)
        XCTAssertFalse(jobs[1].isRunning)
        XCTAssertNil(jobs[1].percent)
        XCTAssertEqual(jobs[1].unmatched, ["dist/*.msi"])
        XCTAssertEqual(jobs[1].dir, "/tmp/out/build_20261201-153012")
        // 还没拿到文件清单
        var j = FetchJob(id: "x")
        XCTAssertNil(j.percent)
        // 只有文件数没有字节数（全是空文件）按文件数算
        j.files = 4
        j.doneFiles = 2
        XCTAssertEqual(j.percent, 50)
        // 事件
        let ev = try JSONCoding.decoder.decode(DaemonEvent.self, from: Data(#"{"type":"fetch.changed","data":{"id":"f2","state":"failed","error":"boom"}}"#.utf8))
        XCTAssertEqual(ev.type, EventType.fetch)
        let job = try ev.decode(FetchJob.self)
        XCTAssertEqual(job.error, "boom")
        XCTAssertEqual(job.unmatched, [])
    }

    func testMatch() throws {
        let m: FetchMatch = try decode(#"""
        {"result":{"spec":{"rules":[{"path":"dist/*"}],"when":"success"},
          "files":[{"path":"dist/app.exe","dest":"app.exe","size":5000000,"modTime":"2026-12-01T15:30:12+08:00"},
                   {"path":"C:\\out\\x.dll","dest":"lib/x.dll","size":12,"modTime":"2026-12-01T15:30:12+08:00"}],
          "bytes":5000012,"unmatched":["dist/*.msi"],"truncated":true}}
        """#)
        XCTAssertEqual(m.files.count, 2)
        XCTAssertEqual(m.files[1].path, "C:\\out\\x.dll")
        XCTAssertEqual(m.bytes, 5_000_012)
        XCTAssertTrue(m.truncated)
        XCTAssertEqual(m.spec?.rules.first?.path, "dist/*")
        // 没设置规则时：spec 为 null、files 为 []
        let empty: FetchMatch = try decode(#"{"result":{"spec":null,"files":[],"bytes":0}}"#)
        XCTAssertNil(empty.spec)
        XCTAssertEqual(empty.files, [])
        XCTAssertEqual(empty.unmatched, [])
        XCTAssertFalse(empty.truncated)
    }

    func testServers() throws {
        let s: [FetchServer] = try decode(#"{"result":[{"id":"9f2c","name":"WIN","url":"https://192.0.2.20:47290","fingerprint":"sha256:ab","watching":true}]}"#)
        XCTAssertEqual(s.first?.watching, true)
        XCTAssertEqual(s.first?.trusted, false)
    }

    func testSummaryProjectAndSystemInfoFields() throws {
        let ps: [ProjectSummary] = try decode(#"{"result":[{"id":"p","name":"x","path":"/x","workspaceId":"w","status":"idle","configs":[],"fetch":{"c1":"success","c2":"manual"}}]}"#)
        XCTAssertEqual(ps[0].fetchWhen(for: "c1"), "success")
        XCTAssertNil(ps[0].fetchWhen(for: "c3"))
        // 老内核没有 fetch 键
        let old: [ProjectSummary] = try decode(#"{"result":[{"id":"p","name":"x","path":"/x","workspaceId":"w","status":"idle","configs":[]}]}"#)
        XCTAssertEqual(old[0].fetch, [:])

        let p: Project = try decode(#"{"result":{"id":"p","name":"x","path":"/x","workspaceId":"w","modules":[],"fetch":{"c1":{"rules":[{"path":"dist/*.exe"}],"when":"success"},"c2":{"rules":[]}}}}"#)
        XCTAssertEqual(p.fetchSpec(for: "c1")?.rules.first?.path, "dist/*.exe")
        XCTAssertNil(p.fetchSpec(for: "c2"))
        XCTAssertNil(p.fetchSpec(for: "c3"))

        let info: SystemInfo = try decode(#"{"result":{"version":"0.1.0","instanceId":"9f2c00aa11bb22cc33dd44ee"}}"#)
        XCTAssertEqual(info.instanceId, "9f2c00aa11bb22cc33dd44ee")
        let oldInfo: SystemInfo = try decode(#"{"result":{"version":"0.1.0"}}"#)
        XCTAssertEqual(oldInfo.instanceId, "")
    }

    func testServerId() {
        XCTAssertEqual(FetchNaming.serverId(instanceId: "abc", url: "https://h:1", fingerprint: "sha256:AB"), "abc")
        XCTAssertEqual(FetchNaming.serverId(instanceId: "", url: "https://h:1", fingerprint: "sha256:ABcd"), "fp:abcd")
        XCTAssertEqual(FetchNaming.serverId(instanceId: "", url: "https://h:1", fingerprint: ""), "url:https://h:1")
    }

    func testFolderName() {
        var c = DateComponents()
        (c.year, c.month, c.day, c.hour, c.minute, c.second) = (2026, 12, 1, 15, 30, 12)
        let d = Calendar.current.date(from: c)!
        XCTAssertEqual(FetchNaming.folderName(configName: "build release", at: d), "build release_20261201-153012")
        XCTAssertEqual(FetchNaming.safeName(" a/b:c*? "), "a_b_c__")
        XCTAssertEqual(FetchNaming.safeName(".. "), "fetch")
        XCTAssertEqual(FetchNaming.safeName(String(repeating: "长", count: 80)).count, 60)
    }
}
