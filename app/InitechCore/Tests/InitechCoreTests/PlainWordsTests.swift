import XCTest
@testable import InitechCore

/// What a screen says for an error: always plain words, never a type, a code path or a key.
final class PlainWordsTests: XCTestCase {
    func testAnAnswerTheAppCannotRead_IsSaidPlainly() {
        var caught: Error?
        do { _ = try JSONDecoder.service.decode(StatusReply.self, from: Data(#"{"rigs": 7}"#.utf8)) } catch { caught = error }
        XCTAssertEqual(plainWords(caught!), "the Mac sent an answer this app cannot read")
        XCTAssertEqual(plainWords(NSError(domain: "x", code: 3)), "something went wrong in the app")
    }

    func testAServiceErrorKeepsItsOwnWords() {
        XCTAssertEqual(plainWords(ServiceError.unreachable("this device is offline")), "this device is offline")
        XCTAssertEqual(plainWords(ServiceError.status(500, nil)), "it answered with status 500")
        XCTAssertEqual(plainWords(URLError(.timedOut)), "it did not answer in time")
    }

    func testTheListsSentence_SaysWhatHappened() {
        XCTAssertEqual(macLine(ServiceError.unreachable("this device is offline")), "The Mac did not answer: this device is offline")
        XCTAssertEqual(macLine(ServiceError.status(503, "the rig scan has not finished")), "The Mac refused: the rig scan has not finished.")
        XCTAssertEqual(macLine(DecodingError.dataCorrupted(.init(codingPath: [], debugDescription: "x"))), "The Mac sent an answer this app cannot read.")
        XCTAssertEqual(macLine(ServiceError.status(500, nil)), "The Mac answered with status 500")
    }

    /// The service gives its reason as {"error": ...} on some routes and {"words": ...} on others.
    func testTheServicesReason_IsReadFromEitherKey() {
        XCTAssertEqual(ServiceError.said(in: Data(#"{"error":"no running rig rig-z"}"#.utf8)), "no running rig rig-z")
        XCTAssertEqual(ServiceError.said(in: Data(#"{"verdict":"refused","words":"unknown key"}"#.utf8)), "unknown key")
        for nothing in ["", "{}", #"{"error":""}"#, "<html>"] { XCTAssertNil(ServiceError.said(in: Data(nothing.utf8)), nothing) }
    }
}
