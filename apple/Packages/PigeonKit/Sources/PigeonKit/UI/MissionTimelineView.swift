import SwiftUI

/// Single observed snapshot of everything that can move the chat stream's
/// bottom edge. Collapsing the former separate `messages.count` and
/// `messages.last?.id` observations into one equatable value makes SwiftUI
/// deliver at most one change per layout frame.
struct MissionChatScrollTrigger: Equatable, Sendable {
    let missionID: String
    let hasLoadedMessages: Bool
    let messageCount: Int
    let lastMessageID: String?
}

struct MissionChatScrollPlan: Equatable, Sendable {
    let targetID: String
    let calibratesBottom: Bool
}

enum MissionChatScrollPlanner {
    static func plan(
        from previous: MissionChatScrollTrigger?,
        to current: MissionChatScrollTrigger
    ) -> MissionChatScrollPlan? {
        guard current.hasLoadedMessages,
              current.messageCount > 0,
              let targetID = current.lastMessageID else {
            return nil
        }
        guard let previous else {
            return MissionChatScrollPlan(targetID: targetID, calibratesBottom: true)
        }
        if previous.missionID != current.missionID {
            return MissionChatScrollPlan(targetID: targetID, calibratesBottom: true)
        }
        if !previous.hasLoadedMessages && current.hasLoadedMessages {
            return MissionChatScrollPlan(targetID: targetID, calibratesBottom: true)
        }
        if previous.lastMessageID != current.lastMessageID
            || previous.messageCount != current.messageCount {
            return MissionChatScrollPlan(targetID: targetID, calibratesBottom: false)
        }
        return nil
    }
}

struct MissionChatScrollTracker: Equatable, Sendable {
    private(set) var lastTrigger: MissionChatScrollTrigger?

    init(lastTrigger: MissionChatScrollTrigger? = nil) {
        self.lastTrigger = lastTrigger
    }

    mutating func consume(
        _ trigger: MissionChatScrollTrigger
    ) -> MissionChatScrollPlan? {
        let previous = lastTrigger
        guard previous != trigger else { return nil }
        lastTrigger = trigger
        return MissionChatScrollPlanner.plan(from: previous, to: trigger)
    }
}

/// Pure value window over the already-filtered chat stream. The newest
/// messages stay visible while older ones are revealed in fixed steps.
struct MissionChatWindowSlice: Equatable, Sendable {
    static let defaultLimit = 12
    static let step = 25

    let displayed: [MessageView]
    let hiddenCount: Int
    let nextExpandCount: Int

    init(messages: [MessageView], limit: Int) {
        let clampedLimit = max(0, limit)
        let displayed = clampedLimit > 0 ? Array(messages.suffix(clampedLimit)) : []
        self.displayed = displayed
        let hidden = max(0, messages.count - displayed.count)
        self.hiddenCount = hidden
        self.nextExpandCount = min(Self.step, hidden)
    }
}

private final class MissionChatScrollTargetBox {
    var targetID: String?
}

/// Scoped telemetry refresh key. Derived ONLY from the current mission and
/// its ACTIVE sessions' `(sessionID, rev, state, nativeRef)` so events or
/// high-water movement on other missions never re-fetch this mission's
/// telemetry. `slot`, timestamps, generation, run ids and unrelated state are
/// deliberately excluded.
enum MissionTelemetryRefreshKey {
    static func make(missionID: String, sessions: [SessionSnapshot]) -> String {
        let active = sessions
            .filter { session in
                session.missionID == missionID && session.active
            }
            .sorted { lhs, rhs in lhs.id < rhs.id }
            .map { session in
                [
                    session.id,
                    String(session.rev),
                    session.state,
                    session.nativeRef ?? "",
                ].joined(separator: "\u{1F}")
            }
        return missionID + "|" + active.joined(separator: "\u{1E}")
    }
}

enum MessageStreamProjection {
    static func visibleMessages(
        from messages: [MessageView],
        sessions: [SessionSnapshot]
    ) -> [MessageView] {
        // Preserve the legacy linear-scan first-wins semantics for duplicate
        // session ids while resolving every message in O(1).
        var sessionsByID: [String: SessionSnapshot] = [:]
        sessionsByID.reserveCapacity(sessions.count)
        for session in sessions where sessionsByID[session.id] == nil {
            sessionsByID[session.id] = session
        }
        return visibleMessages(from: messages, sessionsByID: sessionsByID)
    }

    static func visibleMessages(
        from messages: [MessageView],
        sessionsByID: [String: SessionSnapshot]
    ) -> [MessageView] {
        var keep = Array(repeating: true, count: messages.count)
        var pendingProgress: [String: Int] = [:]
        for (index, message) in messages.enumerated() {
            guard let role = roleKey(for: message, sessionsByID: sessionsByID) else { continue }
            switch message.kind {
            case PigeonMessageKind.reportProgress:
                if let previous = pendingProgress[role] {
                    keep[previous] = false
                }
                pendingProgress[role] = index
            case PigeonMessageKind.reportDone, PigeonMessageKind.commandDispatch:
                if let previous = pendingProgress.removeValue(forKey: role) {
                    keep[previous] = false
                }
            default:
                break
            }
        }
        return messages.enumerated().compactMap { index, message in
            keep[index] ? message : nil
        }
    }

    private static func roleKey(
        for message: MessageView,
        sessionsByID: [String: SessionSnapshot]
    ) -> String? {
        if message.kind == PigeonMessageKind.commandDispatch,
           let slot = normalized(
               message.body["slot"]?.stringValue ?? message.dispatchBody?.slot
           ) {
            return "slot:" + slot
        }
        if let sessionID = normalized(message.sessionID),
           let session = sessionsByID[sessionID],
           let slot = normalized(session.slot) {
            return "slot:" + slot
        }
        if let sessionID = normalized(message.sessionID) {
            return "session:" + sessionID
        }
        if let author = normalized(message.authorID) {
            return "slot:" + author
        }
        return nil
    }

    private static func normalized(_ value: String?) -> String? {
        guard let trimmed = value?.trimmingCharacters(in: .whitespacesAndNewlines),
              !trimmed.isEmpty else { return nil }
        return trimmed
    }
}

/// The chat stream. Deliberately non-lazy: a plain `VStack` over the
/// `MissionChatWindowSlice` keeps the Wave 6e windowed rendering and scroll
/// planner behavior exactly as before. Never use a lazy stack here.
///
/// Equatable compares only the data the stream renders, so parent re-renders
/// that only replace closure instances skip rebuilding every visible row.
struct MissionTimelineView: View, Equatable {
    let missionID: String
    let messages: [MessageView]
    let hasLoadedMessages: Bool
    let sessionsByID: [String: SessionSnapshot]
    let roles: [RoleProfile]
    let engineCatalog: [String: EngineCatalogEntry]
    let isArchivedMission: Bool
    let canWrite: Bool
    let isComposerFocused: Bool
    let onDismissKeyboard: () -> Void
    let onForward: (RoleProfile, String) -> Void
    let onOpenFileLink: (WorkspaceFileLinkTarget) -> Void
    let onOpenArtifact: (String) -> Void
    let onOpenImage: (String) -> Void
    let onOpenCard: (MessageView) -> AnyView
    let attachmentImage: (String) -> AnyView
    let onRefresh: () async -> Void

    static let bottomAnchorID = "mission-chat-bottom-anchor"

    @State private var visibleMessageLimit = MissionChatWindowSlice.defaultLimit
    @State private var expandedMessageIDs: Set<String> = []
    @State private var scrollTask: Task<Void, Never>?
    @State private var scrollTracker = MissionChatScrollTracker()
    @State private var scrollTargetBox = MissionChatScrollTargetBox()

    static func == (lhs: MissionTimelineView, rhs: MissionTimelineView) -> Bool {
        lhs.missionID == rhs.missionID
            && lhs.messages == rhs.messages
            && lhs.hasLoadedMessages == rhs.hasLoadedMessages
            && lhs.sessionsByID == rhs.sessionsByID
            && lhs.roles == rhs.roles
            && lhs.engineCatalog == rhs.engineCatalog
            && lhs.isArchivedMission == rhs.isArchivedMission
            && lhs.canWrite == rhs.canWrite
            && lhs.isComposerFocused == rhs.isComposerFocused
    }

    var body: some View {
        GeometryReader { geometry in
            let containerWidth = max(geometry.size.width - 24, 0)
            let slice = MissionChatWindowSlice(
                messages: messages,
                limit: visibleMessageLimit
            )
            let trigger = MissionChatScrollTrigger(
                missionID: missionID,
                hasLoadedMessages: hasLoadedMessages,
                messageCount: messages.count,
                lastMessageID: messages.last?.id
            )
            ScrollViewReader { proxy in
                ScrollView {
                    VStack(alignment: .leading, spacing: 14) {
                        if slice.hiddenCount > 0 {
                            Button {
                                cancelScrollTask()
                                visibleMessageLimit += MissionChatWindowSlice.step
                            } label: {
                                Text(
                                    "显示更早的 \(slice.nextExpandCount) 条消息（还有 \(slice.hiddenCount) 条）"
                                )
                                .font(.caption.weight(.semibold))
                                .padding(.horizontal, 10)
                                .padding(.vertical, 5)
                                .background(Color.secondary.opacity(0.10), in: Capsule())
                            }
                            .buttonStyle(.plain)
                            .frame(maxWidth: .infinity, alignment: .center)
                        }
                        if messages.isEmpty {
                            if hasLoadedMessages {
                                Text("还没有消息。可以在下方发送第一条，或等待团队回复。")
                                    .font(.callout)
                                    .foregroundStyle(.secondary)
                                    .padding(.vertical, 20)
                            } else {
                                ProgressView("正在加载消息…")
                                    .font(.callout)
                                    .foregroundStyle(.secondary)
                                    .padding(.vertical, 20)
                            }
                        }
                        ForEach(slice.displayed) { message in
                            MessageRow(
                                model: MessageRowDisplayModel.make(
                                    message: message,
                                    sessionsByID: sessionsByID,
                                    roles: roles,
                                    engineCatalog: engineCatalog,
                                    isArchivedMission: isArchivedMission,
                                    canWrite: canWrite,
                                    isExpanded: expandedMessageIDs.contains(message.id)
                                ),
                                containerWidth: containerWidth,
                                onForward: onForward,
                                onOpenFileLink: onOpenFileLink,
                                onOpenArtifact: onOpenArtifact,
                                onOpenImage: onOpenImage,
                                onOpenCard: onOpenCard,
                                attachmentImage: attachmentImage,
                                onToggleBodyExpansion: {
                                    toggleBodyExpansion(for: message.id)
                                }
                            )
                            .equatable()
                            .id(message.id)
                        }
                        Color.clear
                            .frame(height: 1)
                            .id(Self.bottomAnchorID)
                    }
                    .padding(12)
                    .frame(maxWidth: .infinity, alignment: .leading)
                }
                .refreshable {
                    await onRefresh()
                }
                #if os(iOS)
                .scrollDismissesKeyboard(.interactively)
                .simultaneousGesture(
                    TapGesture().onEnded {
                        if isComposerFocused {
                            onDismissKeyboard()
                        }
                    }
                )
                #endif
                .onChange(of: trigger) { _, newTrigger in
                    handleScrollTrigger(newTrigger, proxy: proxy)
                }
                .onAppear {
                    handleScrollTrigger(trigger, proxy: proxy)
                }
                .onDisappear {
                    cancelScrollTask()
                    scrollTracker = MissionChatScrollTracker()
                    scrollTargetBox.targetID = nil
                }
            }
        }
        .onChange(of: missionID) { _, _ in
            if !expandedMessageIDs.isEmpty {
                expandedMessageIDs.removeAll()
            }
            if visibleMessageLimit != MissionChatWindowSlice.defaultLimit {
                visibleMessageLimit = MissionChatWindowSlice.defaultLimit
            }
        }
    }

    private func toggleBodyExpansion(for messageID: String) {
        if expandedMessageIDs.contains(messageID) {
            expandedMessageIDs.remove(messageID)
        } else {
            expandedMessageIDs.insert(messageID)
        }
    }

    private func handleScrollTrigger(
        _ trigger: MissionChatScrollTrigger,
        proxy: ScrollViewProxy
    ) {
        var tracker = scrollTracker
        let plan = tracker.consume(trigger)
        scrollTracker = tracker
        guard let plan else {
            cancelScrollTask()
            return
        }
        scheduleScroll(plan, proxy: proxy)
    }

    private func scheduleScroll(
        _ plan: MissionChatScrollPlan,
        proxy: ScrollViewProxy
    ) {
        scrollTask?.cancel()
        scrollTargetBox.targetID = plan.targetID
        let planTargetID = plan.targetID
        scrollTask = Task { @MainActor in
            await Task.yield()
            guard !Task.isCancelled,
                  scrollTargetBox.targetID == planTargetID else { return }
            proxy.scrollTo(Self.bottomAnchorID, anchor: .bottom)
            // Initial loads, mission switches, and appended messages all get
            // one delayed, non-animated calibration after long Markdown and
            // images settle. The sentinel keeps huge messages out of the
            // anchor target path.
            try? await Task.sleep(nanoseconds: 120_000_000)
            guard !Task.isCancelled,
                  scrollTargetBox.targetID == planTargetID else { return }
            proxy.scrollTo(Self.bottomAnchorID, anchor: .bottom)
        }
    }

    private func cancelScrollTask() {
        scrollTask?.cancel()
        scrollTask = nil
    }
}
