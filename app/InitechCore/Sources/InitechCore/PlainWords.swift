import Foundation

/// PlainlySaid is an error with words a screen can show after "The Mac did not answer: ".
public protocol PlainlySaid: Error {
    var said: String { get }
}

extension ServiceError: PlainlySaid {
    public var said: String { description }

    /// said(in:) is the service's own reason in the body of a refusal: "words"
    /// on the routes that give a verdict, "error" on the others; nil with neither.
    static func said(in body: Data) -> String? {
        struct Reason: Decodable { var words, error: String? }
        guard let r = try? JSONDecoder().decode(Reason.self, from: body) else { return nil }
        return [r.words, r.error].compactMap { $0 }.first { !$0.isEmpty }
    }
}

/// plainWords is what a screen says for any error. The error itself, with its
/// type and its code, goes to the device log (Log.shown), never to the screen.
public func plainWords(_ error: Error) -> String {
    switch error {
    case let e as PlainlySaid: e.said
    case is DecodingError: "the Mac sent an answer this app cannot read"
    case is URLError: HTTPService.plainWords(error)
    default: "something went wrong in the app"
    }
}

/// macLine is the list's whole sentence for a read or a save that failed. Only
/// a Mac that gave no answer "did not answer"; one that refused, or whose
/// answer cannot be read, is said as that.
public func macLine(_ error: Error) -> String {
    switch error {
    case ServiceError.status(_, let words?): "The Mac refused: \(words)."
    case ServiceError.status(let code, nil): "The Mac answered with status \(code)"
    case is DecodingError: "The Mac sent an answer this app cannot read."
    default: "The Mac did not answer: \(plainWords(error))"
    }
}
