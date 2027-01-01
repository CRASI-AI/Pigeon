import SwiftUI
import XCTest
@testable import PigeonKit

/// Equatable semantics for the two SwiftUI skip boundaries: the timeline and
/// one message row. Equality must depend only on rendered data so the parent
/// can pass fresh closure instances on every render without invalidating the
/// child subtree.
final class MissionChatEquatableTests: XCTestCase {
    private final class ClosureProbe {
        var calls: [String] = []
    }

    // MARK: Fixtures

    private func makeMessage(
        id: String = "msg_long",
        kind: String = PigeonMessageKind.reportDone,
        body: JSONValue
    ) -> MessageView {
        MessageView(
            id: id,
            missionID: "mis_alpha",
            runID: nil,
            sessionID: "ses_exec",
            turnID: nil,
            authorID: "actor-executor",
            kind: kind,
            body: body,
            entityRef: nil,
            replyTo: nil,
            opID: nil,
            createdAt: "2026-12-30T08:00:00Z"
        )
    }

    private func longOutcome() -> String {
        let filler = "性能验证正文"
        var lines: [String] = []
        for index in 0..<30 {
            let prefix = "第\(index + 1)段："
            let repeated = String(repeating: filler, count: 8)
            lines.append(prefix + repeated)
        }
        return lines.joined(separator: "\n")
    }

    private func longReportDone(id: String = "msg_long") -> MessageView {
        makeMessage(
            id: id,
            body: .object([
                "kind": .string("done"),
                "outcome": .string(longOutcome()),
                "artifact_ids": .array([]),
            ])
        )
    }

    private var roles: [RoleProfile] {
        [
            RoleProfile(
                slot: "executor", displayName: "执行官", providerKind: "agy"
            )
        ]
    }

    private var engineCatalog: [String: EngineCatalogEntry] {
        [
            "agy": EngineCatalogEntry(
                provider: "agy",
                supportsModel: true,
                supportsEffort: true,
                supportsImages: true,
                models: []
            )
        ]
    }

    private var sessionsByID: [String: SessionSnapshot] {
        [
            "ses_exec": SessionSnapshot(
                id: "ses_exec",
                missionID: "mis_alpha",
                slot: "executor",
                generation: 1,
                active: true,
                actorID: "actor-executor",
                state: "active",
                runID: nil,
                activeTurnID: nil,
                rev: 1,
                updatedAt: "2026-12-30T08:00:00Z"
            )
        ]
    }

    private func makeTimeline(
        missionID: String = "mis_alpha",
        messages: [MessageView],
        hasLoadedMessages: Bool = true,
        sessionsByID: [String: SessionSnapshot]? = nil,
        roles: [RoleProfile]? = nil,
        engineCatalog: [String: EngineCatalogEntry]? = nil,
        isArchivedMission: Bool = false,
        canWrite: Bool = true,
        isComposerFocused: Bool = false,
        tag: String = "lhs"
    ) -> MissionTimelineView {
        let probe = ClosureProbe()
        return MissionTimelineView(
            missionID: missionID,
            messages: messages,
            hasLoadedMessages: hasLoadedMessages,
            sessionsByID: sessionsByID ?? self.sessionsByID,
            roles: roles ?? self.roles,
            engineCatalog: engineCatalog ?? self.engineCatalog,
            isArchivedMission: isArchivedMission,
            canWrite: canWrite,
            isComposerFocused: isComposerFocused,
            onDismissKeyboard: {
                probe.calls.append("dismiss-\(tag)")
            },
            onForward: { role, text in
                probe.calls.append("forward-\(tag)-\(role.slot)-\(text)")
            },
            onOpenFileLink: { target in
                probe.calls.append("file-\(tag)-\(target.path)")
            },
            onOpenArtifact: { artifactID in
                probe.calls.append("artifact-\(tag)-\(artifactID)")
            },
            onOpenImage: { artifactID in
                probe.calls.append("image-\(tag)-\(artifactID)")
            },
            onOpenCard: { message in
                AnyView(Text("\(tag)-\(message.id)"))
            },
            attachmentImage: { artifactID in
                AnyView(Text("\(tag)-\(artifactID)"))
            },
            onRefresh: {
                probe.calls.append("refresh-\(tag)")
            }
        )
    }

    private func makeModel(
        message: MessageView,
        isExpanded: Bool = false
    ) -> MessageRowDisplayModel {
        MessageRowDisplayModel.make(
            message: message,
            sessionsByID: sessionsByID,
            roles: roles,
            engineCatalog: engineCatalog,
            isArchivedMission: false,
            canWrite: true,
            isExpanded: isExpanded
        )
    }

    private func makeRow(
        model: MessageRowDisplayModel,
        containerWidth: CGFloat = 420,
        tag: String = "lhs"
    ) -> MessageRow {
        let probe = ClosureProbe()
        return MessageRow(
            model: model,
            containerWidth: containerWidth,
            onForward: { role, text in
                probe.calls.append("forward-\(tag)-\(role.slot)-\(text)")
            },
            onOpenFileLink: { target in
                probe.calls.append("file-\(tag)-\(target.path)")
            },
            onOpenArtifact: { artifactID in
                probe.calls.append("artifact-\(tag)-\(artifactID)")
            },
            onOpenImage: { artifactID in
                probe.calls.append("image-\(tag)-\(artifactID)")
            },
            onOpenCard: { message in
                AnyView(Text("\(tag)-\(message.id)"))
            },
            attachmentImage: { artifactID in
                AnyView(Text("\(tag)-\(artifactID)"))
            },
            onToggleBodyExpansion: {
                probe.calls.append("toggle-\(tag)")
            }
        )
    }

    // MARK: Timeline equality

    func testTimelineEqualityIgnoresClosureInstances() {
        let message = longReportDone()
        let lhs = makeTimeline(messages: [message], tag: "lhs")
        let rhs = makeTimeline(messages: [message], tag: "rhs")

        XCTAssertEqual(lhs, rhs)
        XCTAssertEqual(rhs, lhs)
    }

    func testTimelineEqualityComparesEveryDataField() {
        let first = longReportDone(id: "msg_a")
        let second = longReportDone(id: "msg_b")
        let baseline = makeTimeline(messages: [first], tag: "baseline")

        // Same data, different closures: still equal.
        XCTAssertEqual(
            baseline, makeTimeline(messages: [first], tag: "same-data")
        )
        // missionID
        XCTAssertNotEqual(
            baseline, makeTimeline(missionID: "mis_beta", messages: [first])
        )
        // messages
        XCTAssertNotEqual(
            baseline, makeTimeline(messages: [second])
        )
        XCTAssertNotEqual(
            baseline, makeTimeline(messages: [first, second])
        )
        // hasLoadedMessages
        XCTAssertNotEqual(
            baseline, makeTimeline(messages: [first], hasLoadedMessages: false)
        )
        // sessionsByID
        XCTAssertNotEqual(
            baseline, makeTimeline(messages: [first], sessionsByID: [:])
        )
        // roles
        XCTAssertNotEqual(
            baseline, makeTimeline(messages: [first], roles: [])
        )
        // engineCatalog
        XCTAssertNotEqual(
            baseline, makeTimeline(messages: [first], engineCatalog: [:])
        )
        // isArchivedMission
        XCTAssertNotEqual(
            baseline, makeTimeline(messages: [first], isArchivedMission: true)
        )
        // canWrite
        XCTAssertNotEqual(
            baseline, makeTimeline(messages: [first], canWrite: false)
        )
        // isComposerFocused
        XCTAssertNotEqual(
            baseline, makeTimeline(messages: [first], isComposerFocused: true)
        )
    }

    // MARK: Row equality

    func testRowEqualityIgnoresClosureInstances() {
        let model = makeModel(message: longReportDone())
        let lhs = makeRow(model: model, tag: "lhs")
        let rhs = makeRow(model: model, tag: "rhs")

        XCTAssertEqual(lhs, rhs)
        XCTAssertEqual(rhs, lhs)
    }

    func testRowEqualityComparesModelAndContainerWidth() {
        let message = longReportDone()
        let collapsedModel = makeModel(message: message, isExpanded: false)
        let expandedModel = makeModel(message: message, isExpanded: true)
        let baseline = makeRow(model: collapsedModel, containerWidth: 420)

        // Same model and width, fresh closures: equal.
        XCTAssertEqual(
            baseline, makeRow(model: collapsedModel, containerWidth: 420, tag: "other")
        )
        // Width change invalidates equality.
        XCTAssertNotEqual(
            baseline, makeRow(model: collapsedModel, containerWidth: 421, tag: "wide")
        )
        // Expansion change invalidates equality through the model.
        XCTAssertNotEqual(
            baseline, makeRow(model: expandedModel, containerWidth: 420, tag: "expanded")
        )
        XCTAssertTrue(collapsedModel.isBodyCollapsed)
        XCTAssertTrue(expandedModel.isBodyExpanded)
    }
}
