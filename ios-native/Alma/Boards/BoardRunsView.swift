// Native iOS Runs / Autopilot view for Boards (docs/board-autopilot.md):
// Morning digest KPI card, tappable Attempt Strip, SwiftUI Canvas Progress
// Curve, Trying / Kept / Next lazy list with inline queue + Diff sheet +
// Merge / Open PR actions.

import SwiftUI

private enum RunPaneTab: String, CaseIterable, Identifiable {
    case trying, kept, next
    var id: String { rawValue }
    var title: String {
        switch self {
        case .trying: String(localized: "Trying")
        case .kept: String(localized: "Kept")
        case .next: String(localized: "Next")
        }
    }
}

struct BoardRunsView: View {
    @AppEnvironment private var app
    let boardID: String
    let openChat: (String) -> Void
    let openSettings: () -> Void

    @State private var tab: RunPaneTab = .trying
    @State private var selectedAttemptID: String?
    @State private var diffDetail: BoardAttemptDetail?
    @State private var loadingDiff = false
    @State private var showUndone = false
    @State private var newIdea = ""
    @State private var acting = false
    @State private var alertMessage: String?
    @State private var replayCount: Int?

    private var store: BoardStore { app.boards }

    var body: some View {
        Group {
            if let run = store.runDetail?.run {
                runContent(run, allAttempts: store.runDetail?.attempts ?? [])
            } else if let runs = store.runsOverview?.runs, !runs.isEmpty {
                ProgressView()
                    .frame(maxWidth: .infinity, maxHeight: .infinity)
                    .task {
                        if let first = runs.first?.cardId {
                            await store.selectRunCard(first, api: app.boardsAPI)
                        }
                    }
            } else {
                ContentUnavailableView {
                    Label("No Autopilot runs yet", systemImage: "waveform.path.ecg")
                } description: {
                    Text("Enable Autopilot on the board or start it on any card — AI automatically chooses and tests the right check.")
                } actions: {
                    Button("Board Settings", action: openSettings).buttonStyle(.bordered)
                }
            }
        }
        .task(id: "\(boardID)|\(store.runRevision)") {
            await store.refreshRuns(boardId: boardID, api: app.boardsAPI)
            if let cid = store.selectedRunCardID {
                await store.loadRun(cardId: cid, api: app.boardsAPI)
            }
        }
        .sheet(item: Binding(
            get: { diffDetail.map { DiffSheetRef(detail: $0) } },
            set: { if $0 == nil { diffDetail = nil } }
        )) { ref in
            BoardAttemptDiffSheet(detail: ref.detail)
        }
        .alert("Autopilot", isPresented: Binding(get: { alertMessage != nil }, set: { if !$0 { alertMessage = nil } })) {
            Button("OK", role: .cancel) {}
        } message: {
            Text(alertMessage ?? "")
        }
    }

    @ViewBuilder
    private func runContent(_ run: BoardRunState, allAttempts: [BoardAttemptRecord]) -> some View {
        let attempts = replayCount.map { Array(allAttempts.prefix($0)) } ?? allAttempts
        let kept = attempts.filter { $0.status == "kept" }.reversed()
        let undone = attempts.filter { ["undone", "rework", "crash", "rejected"].contains($0.status) }.reversed()

        List {
            if let runs = store.runsOverview?.runs, runs.count > 1 {
                Section {
                    ScrollView(.horizontal, showsIndicators: false) {
                        HStack(spacing: 8) {
                            ForEach(runs) { rs in
                                let sel = rs.cardId == run.cardId
                                Button {
                                    Haptics.selection()
                                    replayCount = nil
                                    Task { await store.selectRunCard(rs.cardId, api: app.boardsAPI) }
                                } label: {
                                    HStack(spacing: 5) {
                                        Circle()
                                            .fill(statusColor(rs.status))
                                            .frame(width: 6, height: 6)
                                        Text(rs.cardTitle).lineLimit(1)
                                        Text("\(rs.keptCount)/\(rs.totalAttempts)")
                                            .monospacedDigit()
                                            .foregroundStyle(Theme.Text.secondary)
                                    }
                                    .font(.caption.weight(sel ? .semibold : .regular))
                                    .padding(.horizontal, 10)
                                    .padding(.vertical, 6)
                                    .background(sel ? Theme.Text.primary.opacity(0.1) : Theme.Surface.card, in: Capsule())
                                }
                                .buttonStyle(.plain)
                            }
                        }
                    }
                    .listRowInsets(EdgeInsets(top: 4, leading: 12, bottom: 4, trailing: 12))
                    .listRowBackground(Color.clear)
                }
            }

            // Morning Digest KPI Card
            Section {
                VStack(alignment: .leading, spacing: 10) {
                    HStack(spacing: 8) {
                        if run.status == "running" {
                            AgentWorkingIndicator(size: 12)
                        } else {
                            Circle().fill(statusColor(run.status)).frame(width: 8, height: 8)
                        }
                        Text(run.cardTitle)
                            .font(.headline)
                            .lineLimit(1)
                        Spacer()
                        Text(statusLabel(run.status))
                            .font(.caption.weight(.semibold))
                            .foregroundStyle(statusColor(run.status))
                    }
                    if let metric = run.verify?.metric, let best = run.bestMetric {
                        HStack(spacing: 6) {
                            Text(metric.name).font(.subheadline).foregroundStyle(Theme.Text.secondary)
                            if let base = run.baselineMetric {
                                Text("\(metric.format(base)) → \(metric.format(best))")
                                    .font(.subheadline.weight(.semibold).monospacedDigit())
                            } else {
                                Text(metric.format(best))
                                    .font(.subheadline.weight(.semibold).monospacedDigit())
                            }
                        }
                    }
                    HStack(spacing: 10) {
                        Text("\(run.totalAttempts) attempts · \(run.keptCount) kept · \(run.undoneCount) undone")
                            .font(.footnote.monospacedDigit())
                            .foregroundStyle(Theme.Text.secondary)
                        if run.costUsd > 0 {
                            Text(String(format: "$%.2f", run.costUsd))
                                .font(.footnote.monospacedDigit())
                                .foregroundStyle(Theme.Text.secondary)
                        }
                    }
                    if let reason = run.statusReason {
                        Text(reason).font(.footnote).foregroundStyle(Theme.Text.secondary)
                    }
                    HStack(spacing: 8) {
                        if run.status == "running" {
                            Button("Pause", systemImage: "pause.fill") {
                                runAction { try await store.pauseRun(cardId: run.cardId, resume: false, api: app.boardsAPI) }
                            }
                            .buttonStyle(.bordered)
                        } else if run.status == "paused" || run.status == "needs_you" {
                            Button("Resume", systemImage: "play.fill") {
                                runAction { try await store.pauseRun(cardId: run.cardId, resume: true, api: app.boardsAPI) }
                            }
                            .buttonStyle(.borderedProminent)
                        }
                        if ["running", "paused", "needs_you"].contains(run.status) {
                            Button("Stop", systemImage: "stop.fill", role: .destructive) {
                                runAction { try await store.stopRun(cardId: run.cardId, api: app.boardsAPI) }
                            }
                            .buttonStyle(.bordered)
                        }
                        Spacer()
                        if allAttempts.count > 1 {
                            Button(replayCount == nil ? "Replay" : "Stop", systemImage: "play.circle") {
                                startReplay(total: allAttempts.count)
                            }
                            .font(.footnote)
                            .buttonStyle(.borderless)
                        }
                    }
                    .disabled(acting)
                }
                .padding(.vertical, 4)
            }

            // Attempt Strip + Progress Curve
            Section {
                VStack(alignment: .leading, spacing: 10) {
                    ScrollView(.horizontal, showsIndicators: false) {
                        HStack(spacing: 4) {
                            ForEach(attempts) { att in
                                let sel = att.id == selectedAttemptID
                                Button {
                                    Haptics.selection()
                                    selectedAttemptID = att.id
                                    openDiff(cardId: run.cardId, attemptId: att.id)
                                } label: {
                                    RoundedRectangle(cornerRadius: 3, style: .continuous)
                                        .fill(attemptColor(att.status))
                                        .frame(width: 14, height: 18)
                                        .overlay {
                                            if sel {
                                                RoundedRectangle(cornerRadius: 3, style: .continuous)
                                                    .stroke(Theme.Text.primary, lineWidth: 1.5)
                                            }
                                        }
                                }
                                .buttonStyle(.plain)
                            }
                        }
                        .padding(.vertical, 2)
                    }
                    if let metric = run.verify?.metric {
                        BoardProgressCurveCanvas(attempts: attempts, metric: metric)
                            .frame(height: 110)
                    }
                }
                .padding(.vertical, 4)
            } header: {
                Text("Attempt timeline")
            }

            // Sub-picker: Trying | Kept | Next
            Section {
                Picker("Section", selection: $tab) {
                    ForEach(RunPaneTab.allCases) { t in Text(t.title).tag(t) }
                }
                .pickerStyle(.segmented)
                .listRowBackground(Color.clear)
                .listRowInsets(EdgeInsets(top: 0, leading: 0, bottom: 0, trailing: 0))
            }

            switch tab {
            case .trying:
                Section {
                    ForEach(run.tracks) { tr in
                        VStack(alignment: .leading, spacing: 6) {
                            HStack {
                                if ["editing", "verifying", "reviewing"].contains(tr.state) {
                                    AgentWorkingIndicator(size: 11)
                                }
                                Text(tr.label).font(.subheadline.weight(.medium))
                                Spacer()
                                Text(tr.state).font(.caption).foregroundStyle(Theme.Text.secondary)
                            }
                            if let prog = tr.progress {
                                Text(prog.line).font(.footnote).foregroundStyle(Theme.Text.secondary).lineLimit(1)
                            }
                            if let br = tr.branch {
                                Text(verbatim: br).font(.caption.monospaced()).foregroundStyle(Theme.Text.tertiary)
                            }
                            if let err = tr.error {
                                Text(err).font(.footnote).foregroundStyle(Theme.Text.destructive)
                            }
                            HStack(spacing: 12) {
                                if let pane = tr.paneId {
                                    Button("Open Chat", systemImage: "bubble.left") { openChat(pane) }
                                        .font(.footnote)
                                }
                                if run.status == "running" && tr.state == "editing" {
                                    Button("Verify Now", systemImage: "checkmark.seal") {
                                        runAction { try await store.checkRun(cardId: run.cardId, trackId: tr.id, api: app.boardsAPI) }
                                    }
                                    .font(.footnote)
                                }
                            }
                        }
                        .padding(.vertical, 2)
                    }
                    if !undone.isEmpty {
                        DisclosureGroup("\(undone.count) undone", isExpanded: $showUndone) {
                            ForEach(Array(undone.prefix(15))) { att in
                                Button {
                                    openDiff(cardId: run.cardId, attemptId: att.id)
                                } label: {
                                    VStack(alignment: .leading, spacing: 2) {
                                        HStack {
                                            Text("#\(att.seq) · \(att.status)").font(.caption.weight(.medium)).foregroundStyle(Theme.Text.secondary)
                                            Spacer()
                                            if let v = att.metric, let m = run.verify?.metric {
                                                Text(m.format(v)).font(.caption.monospacedDigit()).foregroundStyle(Theme.Text.secondary)
                                            }
                                        }
                                        if let txt = att.hypothesis ?? att.reason {
                                            Text(txt).font(.caption).foregroundStyle(Theme.Text.tertiary).lineLimit(1)
                                        }
                                    }
                                }
                                .buttonStyle(.plain)
                            }
                        }
                    }
                }

            case .kept:
                if !kept.isEmpty {
                    Section {
                        HStack(spacing: 10) {
                            Button("Merge", systemImage: "arrow.triangle.merge") {
                                land(run, strategy: "merge", markDone: true)
                            }
                            .buttonStyle(.borderedProminent)
                            Button("Open PR", systemImage: "arrow.triangle.pull") {
                                land(run, strategy: "pr", markDone: false)
                            }
                            .buttonStyle(.bordered)
                        }
                        .disabled(acting)
                    }
                }
                Section {
                    if kept.isEmpty {
                        Text("No improvements kept yet.").foregroundStyle(Theme.Text.secondary)
                    } else {
                        ForEach(Array(kept)) { att in
                            Button {
                                openDiff(cardId: run.cardId, attemptId: att.id)
                            } label: {
                                VStack(alignment: .leading, spacing: 4) {
                                    HStack {
                                        Text("#\(att.seq)").font(.subheadline.weight(.semibold).monospacedDigit()).foregroundStyle(Self.sageAccent)
                                        if let v = att.metric, let m = run.verify?.metric {
                                            Text(m.format(v)).font(.subheadline.weight(.semibold).monospacedDigit())
                                        }
                                        Spacer()
                                        if att.diffStat.files > 0 {
                                            Text("+\(att.diffStat.insertions) -\(att.diffStat.deletions)")
                                                .font(.caption.monospacedDigit())
                                                .foregroundStyle(Theme.Text.secondary)
                                        }
                                    }
                                    if let txt = att.hypothesis ?? att.reason {
                                        Text(txt).font(.footnote).foregroundStyle(Theme.Text.primary).lineLimit(2)
                                    }
                                }
                            }
                            .buttonStyle(.plain)
                        }
                    }
                }

            case .next:
                Section {
                    HStack {
                        TextField("Queue next idea…", text: $newIdea)
                            .submitLabel(.send)
                            .onSubmit { addIdea(cardId: run.cardId) }
                        Button("Add") { addIdea(cardId: run.cardId) }
                            .disabled(newIdea.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || acting)
                    }
                    ForEach(run.nextQueue) { q in
                        HStack {
                            Text(q.text).font(.subheadline)
                            Spacer()
                            Button(role: .destructive) {
                                runAction { try await store.queueIdea(cardId: run.cardId, removeId: q.id, api: app.boardsAPI) }
                            } label: {
                                Image(systemName: "xmark.circle.fill").foregroundStyle(Theme.Text.tertiary)
                            }
                            .buttonStyle(.plain)
                        }
                    }
                }
            }
        }
        .listStyle(.insetGrouped)
        .scrollContentBackground(.hidden)
        .refreshable {
            await store.refreshRuns(boardId: boardID, api: app.boardsAPI)
            await store.loadRun(cardId: run.cardId, api: app.boardsAPI)
        }
    }

    private static let sageAccent = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0x8D/255, green: 0xB1/255, blue: 0x9A/255, alpha: 1)
            : UIColor(red: 0x62/255, green: 0x84/255, blue: 0x6D/255, alpha: 1)
    })

    private func statusColor(_ st: String) -> Color {
        switch st {
        case "running", "completed": Self.sageAccent
        case "needs_you": Theme.Status.waiting
        default: Theme.Text.secondary
        }
    }

    private func statusLabel(_ st: String) -> String {
        switch st {
        case "running": String(localized: "Running")
        case "paused": String(localized: "Paused")
        case "needs_you": String(localized: "Needs You")
        case "completed": String(localized: "Completed")
        case "stopped": String(localized: "Stopped")
        default: st
        }
    }

    private func attemptColor(_ st: String) -> Color {
        switch st {
        case "kept": Self.sageAccent.opacity(0.85)
        case "baseline": Theme.Text.secondary.opacity(0.45)
        case "crash", "rejected": Theme.Text.destructive.opacity(0.55)
        default: Theme.Text.primary.opacity(0.12)
        }
    }

    private func openDiff(cardId: String, attemptId: String) {
        guard !loadingDiff else { return }
        loadingDiff = true
        Task {
            defer { loadingDiff = false }
            do {
                diffDetail = try await store.attemptDetail(cardId: cardId, attemptId: attemptId, api: app.boardsAPI)
            } catch {
                alertMessage = error.localizedDescription
            }
        }
    }

    private func addIdea(cardId: String) {
        let txt = newIdea.trimmingCharacters(in: .whitespacesAndNewlines)
        guard !txt.isEmpty else { return }
        newIdea = ""
        runAction { try await store.queueIdea(cardId: cardId, text: txt, api: app.boardsAPI) }
    }

    private func land(_ run: BoardRunState, strategy: String, markDone: Bool) {
        runAction {
            let res = try await store.landRun(cardId: run.cardId, trackId: run.bestTrackId, strategy: strategy, markDone: markDone, api: app.boardsAPI)
            Haptics.notify(.success)
            alertMessage = String(localized: "Landed (\(res))")
        }
    }

    private func runAction(_ work: @escaping @MainActor () async throws -> Void) {
        guard !acting else { return }
        acting = true
        Task {
            defer { acting = false }
            do {
                try await work()
            } catch {
                Haptics.notify(.error)
                alertMessage = error.localizedDescription
            }
        }
    }

    private func startReplay(total: Int) {
        if replayCount != nil {
            replayCount = nil
            return
        }
        replayCount = 1
        let stepMs = max(120, min(600, 10_000 / max(1, total)))
        Task {
            for i in 2...total {
                try? await Task.sleep(for: .milliseconds(stepMs))
                guard replayCount != nil else { return }
                replayCount = i
            }
            replayCount = nil
        }
    }
}

private struct DiffSheetRef: Identifiable {
    let detail: BoardAttemptDetail
    var id: String { detail.attempt.id }
}

private struct BoardProgressCurveCanvas: View {
    let attempts: [BoardAttemptRecord]
    let metric: BoardMetricSpec

    var body: some View {
        Canvas { ctx, size in
            let pts: [(idx: Int, val: Double, kept: Bool)] = attempts.enumerated().compactMap { i, a in
                guard let v = a.metric else { return nil }
                return (i, v, a.status == "kept" || a.status == "baseline")
            }
            guard !pts.isEmpty else { return }
            var minV = pts.map(\.val).min() ?? 0
            var maxV = pts.map(\.val).max() ?? 1
            if let t = metric.target {
                minV = min(minV, t)
                maxV = max(maxV, t)
            }
            let span = max(1e-9, maxV - minV)
            let pad: CGFloat = 8
            let cw = max(1, size.width - pad * 2)
            let ch = max(1, size.height - pad * 2)
            let toX: (Int) -> CGFloat = { i in
                attempts.count <= 1 ? size.width / 2 : pad + cw * CGFloat(i) / CGFloat(attempts.count - 1)
            }
            let toY: (Double) -> CGFloat = { v in
                pad + ch * CGFloat(1 - (v - minV) / span)
            }

            let sage = Color(UIColor { tc in
                tc.userInterfaceStyle == .dark
                    ? UIColor(red: 0x8D/255, green: 0xB1/255, blue: 0x9A/255, alpha: 1)
                    : UIColor(red: 0x62/255, green: 0x84/255, blue: 0x6D/255, alpha: 1)
            })
            if let t = metric.target {
                var tp = Path()
                let y = toY(t)
                tp.move(to: CGPoint(x: pad, y: y))
                tp.addLine(to: CGPoint(x: size.width - pad, y: y))
                ctx.stroke(tp, with: .color(sage.opacity(0.45)), style: StrokeStyle(lineWidth: 1, dash: [4, 3]))
            }

            var line = Path()
            var started = false
            var best = 0.0
            var lastY: CGFloat = 0
            for q in pts where q.kept {
                let x = toX(q.idx)
                if !started {
                    best = q.val
                    let y = toY(best)
                    line.move(to: CGPoint(x: x, y: y))
                    started = true
                    lastY = y
                } else {
                    let better = metric.direction == "higher" ? q.val > best : q.val < best
                    if better { best = q.val }
                    let y = toY(best)
                    line.addLine(to: CGPoint(x: x, y: lastY))
                    line.addLine(to: CGPoint(x: x, y: y))
                    lastY = y
                }
            }
            if started {
                line.addLine(to: CGPoint(x: toX(attempts.count - 1), y: lastY))
                ctx.stroke(line, with: .color(sage), lineWidth: 1.9)
            }
            for q in pts {
                let pt = CGPoint(x: toX(q.idx), y: toY(q.val))
                let r: CGFloat = q.kept ? 3.2 : 2
                let rect = CGRect(x: pt.x - r, y: pt.y - r, width: r * 2, height: r * 2)
                ctx.fill(Path(ellipseIn: rect), with: .color(q.kept ? sage : .secondary.opacity(0.32)))
            }
        }
    }
}

private struct BoardAttemptDiffSheet: View {
    let detail: BoardAttemptDetail
    @Environment(\.dismiss) private var dismiss

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 14) {
                    if let h = detail.attempt.hypothesis ?? detail.attempt.reason {
                        Text(h).font(.subheadline)
                    }
                    if !detail.diff.isEmpty {
                        VStack(alignment: .leading, spacing: 2) {
                            Text("Git Diff").font(.caption.weight(.semibold)).foregroundStyle(Theme.Text.secondary)
                            ScrollView(.horizontal, showsIndicators: true) {
                                VStack(alignment: .leading, spacing: 1) {
                                    ForEach(Array(detail.diff.split(separator: "\n", omittingEmptySubsequences: false).prefix(400).enumerated()), id: \.offset) { _, line in
                                        let s = String(line).replacingOccurrences(of: "\t", with: "    ")
                                        Text(verbatim: s)
                                            .font(.caption.monospaced())
                                            .foregroundStyle(diffLineColor(s))
                                            .padding(.horizontal, 6)
                                            .padding(.vertical, 1)
                                            .frame(maxWidth: .infinity, alignment: .leading)
                                            .background(diffLineBg(s))
                                            .textSelection(.enabled)
                                    }
                                }
                                .padding(10)
                            }
                            .background(Theme.Surface.card, in: RoundedRectangle(cornerRadius: 10))
                        }
                    }
                    if !detail.log.isEmpty {
                        VStack(alignment: .leading, spacing: 4) {
                            Text("Verification Output").font(.caption.weight(.semibold)).foregroundStyle(Theme.Text.secondary)
                            Text(verbatim: detail.log)
                                .font(.caption.monospaced())
                                .foregroundStyle(Theme.Text.secondary)
                                .textSelection(.enabled)
                                .padding(10)
                                .frame(maxWidth: .infinity, alignment: .leading)
                                .background(Theme.Surface.card, in: RoundedRectangle(cornerRadius: 10))
                        }
                    }
                }
                .padding()
            }
            .navigationTitle("#\(detail.attempt.seq) · \(attemptStatusLabel(detail.attempt.status))")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .confirmationAction) {
                    Button("Done") { dismiss() }
                }
            }
        }
    }

    private static let sageColor = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0x8D/255, green: 0xB1/255, blue: 0x9A/255, alpha: 1)
            : UIColor(red: 0x62/255, green: 0x84/255, blue: 0x6D/255, alpha: 1)
    })

    private static let roseColor = Color(UIColor { tc in
        tc.userInterfaceStyle == .dark
            ? UIColor(red: 0xBE/255, green: 0x93/255, blue: 0x92/255, alpha: 1)
            : UIColor(red: 0x9B/255, green: 0x6E/255, blue: 0x6A/255, alpha: 1)
    })

    private func attemptStatusLabel(_ st: String) -> String {
        switch st {
        case "kept": String(localized: "Kept")
        case "undone": String(localized: "Undone")
        case "baseline": String(localized: "Baseline")
        case "crash": String(localized: "Failed")
        case "rejected": String(localized: "Rejected")
        default: st.capitalized
        }
    }

    private func diffLineColor(_ line: String) -> Color {
        if line.hasPrefix("+") && !line.hasPrefix("+++") { return Self.sageColor }
        if line.hasPrefix("-") && !line.hasPrefix("---") { return Self.roseColor }
        if line.hasPrefix("@@") { return Theme.Text.secondary }
        return Theme.Text.primary
    }

    private func diffLineBg(_ line: String) -> Color {
        if line.hasPrefix("+") && !line.hasPrefix("+++") { return Self.sageColor.opacity(0.12) }
        if line.hasPrefix("-") && !line.hasPrefix("---") { return Self.roseColor.opacity(0.12) }
        if line.hasPrefix("@@") { return Theme.Text.primary.opacity(0.04) }
        return .clear
    }
}
