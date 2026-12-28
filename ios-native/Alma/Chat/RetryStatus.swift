import Foundation

/// Live upstream retry status emitted on `generation_retry` while the server
/// backs off or retries a failed LLM request (HTTP 499, 500, 502, 503, 504,
/// 429, connection drop, stream timeout, empty stream).
struct RetryStatus: Sendable, Equatable {
    let attempt: Int
    let maxAttempts: Int
    let statusCode: Int?
    let message: String?
    let retryAt: Date
    /// The model the turn moves on to (`provider:model`), when its own failed
    /// for good and the computer has a backup model set.
    var model: String?

    static let detailMaxChars = 48

    private static let genericHTTPTexts: [Int: String] = [
        408: "request timeout",
        409: "conflict",
        429: "too many requests",
        499: "client closed request",
        500: "internal server error",
        502: "bad gateway",
        503: "service unavailable",
        504: "gateway timeout",
        529: "overloaded",
    ]

    /// Decodes a `generation_retry` payload. Returns `.clear` when the server
    /// explicitly clears the indicator, `.set(RetryStatus)` when active, or
    /// `nil` if the frame is malformed.
    enum Parsed: Sendable, Equatable {
        case set(RetryStatus)
        case clear
    }

    static func parse(_ data: JSONValue, now: Date = Date()) -> Parsed? {
        if data["clear"]?.bool == true {
            return .clear
        }
        let attempt = max(1, data["attempt"]?.int ?? 1)
        let maxAttempts = max(attempt, data["maxAttempts"]?.int ?? attempt)
        let code = data["statusCode"]?.int.flatMap { $0 > 0 ? $0 : nil }
        let msg = data["message"]?.string?.trimmingCharacters(in: .whitespacesAndNewlines)
        let retryInMs = data["retryInMs"]?.double ?? data["retryInMs"]?.int.map(Double.init)
        let retryAtMs = data["retryAtMs"]?.double ?? data["retryAtMs"]?.int.map(Double.init)
        let retryAt: Date
        if let ms = retryInMs, ms > 0 {
            retryAt = now.addingTimeInterval(ms / 1000.0)
        } else if let atMs = retryAtMs, atMs > 0 {
            retryAt = Date(timeIntervalSince1970: atMs / 1000.0)
        } else {
            retryAt = now
        }
        return .set(RetryStatus(
            attempt: attempt,
            maxAttempts: maxAttempts,
            statusCode: code,
            message: (msg?.isEmpty == false) ? msg : nil,
            retryAt: retryAt,
            model: data["model"]?.string.flatMap { $0.isEmpty ? nil : $0 }
        ))
    }

    /// Whether the notice stays when the turn starts again with `started`: the
    /// backup model it names is at work now, and nothing else says so before
    /// its first words.
    func staysWhenStarting(_ started: String?) -> Bool {
        model != nil && model == started
    }

    func remainingSeconds(now: Date = Date()) -> Int {
        let diff = retryAt.timeIntervalSince(now)
        guard diff > 0 else { return 0 }
        return max(1, Int(ceil(diff)))
    }

    /// Explicit tick dates for `TimelineView(.explicit(...))` so the countdown
    /// updates once per second and stops automatically once `retryAt` passes.
    func countdownSchedule(from now: Date = Date()) -> [Date] {
        let rem = remainingSeconds(now: now)
        guard rem > 0 else { return [now] }
        let capped = min(rem, 60)
        var dates: [Date] = [now]
        for step in 1..<capped {
            dates.append(retryAt.addingTimeInterval(-Double(capped - step)))
        }
        dates.append(retryAt)
        return dates
    }

    static func conciseDetail(statusCode: Int?, raw: String?) -> String? {
        guard let raw else { return nil }
        let collapsed = raw.split(whereSeparator: \.isWhitespace).joined(separator: " ")
        guard !collapsed.isEmpty else { return nil }
        if let code = statusCode, code > 0 {
            let low = collapsed.lowercased()
            let cs = String(code)
            if low == cs || low == "http \(cs)" || low == "status \(cs)" {
                return nil
            }
            if let std = genericHTTPTexts[code],
               low == std || low == "\(cs) \(std)" || low == "http \(cs) \(std)" {
                return nil
            }
        }
        if collapsed.count > detailMaxChars {
            let prefix = String(collapsed.prefix(detailMaxChars - 1)).trimmingCharacters(in: .whitespaces)
            return prefix + "…"
        }
        return collapsed
    }

    func formattedLabel(now: Date = Date(), bundle: Bundle = .main) -> String {
        if let model {
            let reason = Self.conciseDetail(statusCode: statusCode, raw: message)
                ?? statusCode.map { "HTTP \($0)" }
                ?? NSLocalizedString("Upstream error", bundle: bundle, comment: "")
            let name = model.firstIndex(of: ":").map { String(model[model.index(after: $0)...]) } ?? model
            let fmt = NSLocalizedString("%@ · switching to %@…", bundle: bundle, comment: "")
            return String(format: fmt, reason, name)
        }
        let sec = remainingSeconds(now: now)
        let att = max(1, attempt)
        let maxAtt = max(att, maxAttempts)
        if let code = statusCode, code > 0 {
            let base: String
            if sec > 0 {
                let fmt = NSLocalizedString("Upstream error (%lld) · retrying in %llds (%lld/%lld)…", bundle: bundle, comment: "")
                base = String(format: fmt, Int64(code), Int64(sec), Int64(att), Int64(maxAtt))
            } else {
                let fmt = NSLocalizedString("Upstream error (%lld) · retrying (%lld/%lld)…", bundle: bundle, comment: "")
                base = String(format: fmt, Int64(code), Int64(att), Int64(maxAtt))
            }
            if let detail = Self.conciseDetail(statusCode: code, raw: message) {
                return "\(base) · \(detail)"
            }
            return base
        }
        let reason = Self.conciseDetail(statusCode: nil, raw: message)
            ?? NSLocalizedString("Upstream error", bundle: bundle, comment: "")
        if sec > 0 {
            let fmt = NSLocalizedString("%@ · retrying in %llds (%lld/%lld)…", bundle: bundle, comment: "")
            return String(format: fmt, reason, Int64(sec), Int64(att), Int64(maxAtt))
        }
        let fmt = NSLocalizedString("%@ · retrying (%lld/%lld)…", bundle: bundle, comment: "")
        return String(format: fmt, reason, Int64(att), Int64(maxAtt))
    }

    static func hasOutputToClear(_ parts: [Part]) -> Bool {
        for p in parts {
            switch p.kind {
            case .text, .reasoning:
                if !p.text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty { return true }
            case .tool, .file:
                return true
            case .stepStart, .other:
                break
            }
        }
        return false
    }
}
