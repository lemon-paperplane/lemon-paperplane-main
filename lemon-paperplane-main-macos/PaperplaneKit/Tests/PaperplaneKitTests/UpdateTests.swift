import XCTest
@testable import PaperplaneKit

/// 自动升级的模型解码与辅助函数（JSON 形状照内核 internal/update.Status，docs/update.md）
final class UpdateTests: XCTestCase {
    private func decode<T: Decodable>(_ json: String, as: T.Type = T.self) throws -> T {
        try APIClient.decodeEnvelope(Data(json.utf8), status: 200)
    }

    func testReadyStatus() throws {
        let s: UpdateStatus = try decode(#"""
        {"result":{"current":"0.1.15","kind":"mac-app","supported":true,"state":"ready",
          "latest":{"version":"0.1.18","commit":"abc","publishedAt":"2026-12-01T03:00:00Z","notes":"新功能","size":33554432},
          "percent":100,"source":"gh-proxy.com","checkedAt":"2026-12-01T11:40:08.123456789+08:00","auto":true}}
        """#)
        XCTAssertEqual(s.kind, "mac-app")
        XCTAssertTrue(s.isReady)
        XCTAssertTrue(s.canUpgrade)
        XCTAssertFalse(s.isBusy)
        XCTAssertEqual(s.newVersion, "0.1.18")
        XCTAssertEqual(s.latest?.notes, "新功能")
        XCTAssertEqual(s.latest?.size, 33_554_432)
        XCTAssertNotNil(s.checkedAt)
        XCTAssertTrue(s.auto)
    }

    func testUpToDateAndIdle() throws {
        // 已是最新：latest 是同一个版本，不算有新版本
        let s: UpdateStatus = try decode(#"{"result":{"current":"0.1.18","supported":true,"state":"uptodate","latest":{"version":"0.1.18"},"percent":0,"auto":true}}"#)
        XCTAssertNil(s.newVersion)
        XCTAssertFalse(s.isReady)
        XCTAssertFalse(s.canUpgrade)
        // 刚启动：没有 latest、没有 checkedAt
        let idle: UpdateStatus = try decode(#"{"result":{"current":"0.1.18","supported":true,"state":"idle","percent":0,"auto":false}}"#)
        XCTAssertNil(idle.latest)
        XCTAssertNil(idle.checkedAt)
        XCTAssertFalse(idle.auto)
    }

    func testUnsupportedStillReportsNewVersion() throws {
        // 开发构建：能告诉你有新版本，但不能一键升级
        let s: UpdateStatus = try decode(#"""
        {"result":{"current":"0.1.0","supported":false,"reason":"不是安装版（开发构建），不能自动升级","state":"available",
          "latest":{"version":"0.1.18"},"percent":0,"auto":true}}
        """#)
        XCTAssertEqual(s.newVersion, "0.1.18")
        XCTAssertFalse(s.isReady)
        XCTAssertFalse(s.canUpgrade)
        XCTAssertFalse(s.reason.isEmpty)
    }

    func testDownloadingAndError() throws {
        let d: UpdateStatus = try decode(#"{"result":{"current":"0.1.15","supported":true,"state":"downloading","latest":{"version":"0.1.18"},"percent":42.5,"source":"github","auto":true}}"#)
        XCTAssertTrue(d.isBusy)
        XCTAssertTrue(d.canUpgrade)
        XCTAssertEqual(d.percent, 42.5)
        // 下载失败：新版本已知时仍可让它重试升级
        let e: UpdateStatus = try decode(#"{"result":{"current":"0.1.15","supported":true,"state":"error","latest":{"version":"0.1.18"},"error":"下载新版本失败：timeout","percent":0,"auto":true}}"#)
        XCTAssertEqual(e.newVersion, "0.1.18")
        // 检查本身失败：没有新版本信息
        let c: UpdateStatus = try decode(#"{"result":{"current":"0.1.15","supported":true,"state":"error","error":"检查更新失败","percent":0,"auto":true}}"#)
        XCTAssertNil(c.newVersion)
    }

    func testVersionCompare() {
        XCTAssertTrue(UpdateStatus.isNewer("0.1.15", than: "0.1.9"))
        XCTAssertTrue(UpdateStatus.isNewer("0.2.0", than: "0.1.99"))
        XCTAssertFalse(UpdateStatus.isNewer("0.1.9", than: "0.1.15"))
        XCTAssertFalse(UpdateStatus.isNewer("0.1.15", than: "0.1.15"))
        XCTAssertFalse(UpdateStatus.isNewer("dev", than: "0.1.1"))
        XCTAssertTrue(UpdateStatus.isNewer("v0.1.20", than: "0.1.3"))
    }

    func testSettingsAutoUpdateDefaultsOn() throws {
        // 老内核没有 autoUpdate 字段：按默认开
        let old: AppSettings = try decode(#"{"result":{"locale":"system","theme":"system"}}"#)
        XCTAssertTrue(old.autoUpdate)
        XCTAssertEqual(old.updateMirrors, [])
        let off: AppSettings = try decode(#"{"result":{"autoUpdate":false,"updateMirrors":["https://gh-proxy.com/"]}}"#)
        XCTAssertFalse(off.autoUpdate)
        XCTAssertEqual(off.updateMirrors, ["https://gh-proxy.com/"])
    }

    func testEventTypes() {
        XCTAssertEqual(EventType.update, "update.changed")
        XCTAssertEqual(EventType.appUpdate, "appupdate.changed")
    }
}
