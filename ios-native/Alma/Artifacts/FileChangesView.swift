// Every change the agent made to one file, oldest first, each as a line
// diff. A rewrite with a known previous version diffs against it; a fresh
// write shows all lines as added; an edit diffs old string against new.

import SwiftUI
import UIKit

struct FileChangesView: View {
    let ws: WorkspaceModel
    let filePath: String

    private var group: FileChangeGroup? { ws.groups.first { $0.filePath == filePath } }

    var body: some View {
        ScrollView {
            if let group {
                VStack(alignment: .leading, spacing: 20) {
                    HStack(spacing: 8) {
                        DiffCount(added: group.added, removed: group.removed)
                        if !group.folder.isEmpty {
                            PathLine(group.folder).foregroundStyle(.secondary)
                        }
                    }
                    .font(.footnote)
                    ForEach(Array(group.writes.enumerated()), id: \.element.id) { i, w in
                        VStack(alignment: .leading, spacing: 8) {
                            HStack(spacing: 6) {
                                Image(systemName: w.isEdit ? "pencil.line" : "square.and.pencil")
                                    .font(.caption.weight(.semibold))
                                Text(w.isEdit ? "Edited" : "Wrote")
                                    .font(.subheadline.weight(.semibold))
                                Text(w.timestamp, format: .dateTime.hour().minute())
                                    .font(.footnote).foregroundStyle(.secondary)
                                Spacer()
                                if group.writes.count > 1 {
                                    Text("\(i + 1) of \(group.writes.count)").font(.caption.monospacedDigit()).foregroundStyle(.tertiary)
                                }
                            }
                            diff(for: w)
                        }
                    }
                }
                .padding(.horizontal, Theme.Spacing.gutter)
                .padding(.vertical, 12)
            } else {
                ContentUnavailableView("No changes", systemImage: "pencil.slash")
            }
        }
        .background(Theme.Surface.background.ignoresSafeArea())
        .navigationTitle((filePath as NSString).lastPathComponent)
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            if let rel = group?.relativePath, ws.workspaceId != nil {
                ToolbarItem(placement: .topBarTrailing) {
                    NavigationLink(value: WorkspaceRoute.file(rel)) {
                        Label("Open file", systemImage: "doc.text")
                    }
                    .accessibilityLabel("Open file")
                }
            }
        }
    }

    private func diff(for w: FileWrite) -> some View {
        let change: DiffPage.Change = switch w.kind {
        case .write(let content, let previous): .sides(old: previous ?? "", new: content)
        case .edit(let old, let new, _): .sides(old: old, new: new)
        }
        return DiffView(change: change, path: filePath, atOnce: false)
    }
}
