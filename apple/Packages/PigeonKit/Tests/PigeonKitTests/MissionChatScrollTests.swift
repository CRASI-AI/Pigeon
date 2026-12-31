import XCTest
@testable import PigeonKit

final class MissionChatScrollTests: XCTestCase {
    private func trigger(
        missionID: String = "mis_alpha",
        hasLoadedMessages: Bool = true,
        messageCount: Int = 0,
        lastMessageID: String? = nil
    ) -> MissionChatScrollTrigger {
        MissionChatScrollTrigger(
            missionID: missionID,
            hasLoadedMessages: hasLoadedMessages,
            messageCount: messageCount,
            lastMessageID: lastMessageID
        )
    }

    private func message(id: String) -> MessageView {
        MessageView(
            id: id,
            missionID: "mis_alpha",
            runID: nil,
            sessionID: nil,
            turnID: nil,
            authorID: "actor-executor",
            kind: PigeonMessageKind.chatHuman,
            body: .object(["text": .string("message \(id)")]),
            entityRef: nil,
            replyTo: nil,
            opID: nil,
            createdAt: "2026-12-30T08:00:00Z"
        )
    }

    func testEmptyListHasNoScrollTarget() {
        var tracker = MissionChatScrollTracker()
        XCTAssertNil(tracker.consume(trigger(hasLoadedMessages: false)))
        XCTAssertNil(
            tracker.consume(
                trigger(hasLoadedMessages: true, messageCount: 0, lastMessageID: nil)
            )
        )
    }

    func testInitialLoadAndMissionSwitchUseCalibrationPath() {
        var tracker = MissionChatScrollTracker()
        XCTAssertNil(tracker.consume(trigger(hasLoadedMessages: false)))
        XCTAssertEqual(
            tracker.consume(
                trigger(hasLoadedMessages: true, messageCount: 1, lastMessageID: "msg_1")
            ),
            MissionChatScrollPlan(targetID: "msg_1", calibratesBottom: true)
        )
        XCTAssertEqual(
            tracker.consume(
                trigger(
                    missionID: "mis_beta",
                    hasLoadedMessages: true,
                    messageCount: 1,
                    lastMessageID: "msg_beta"
                )
            ),
            MissionChatScrollPlan(targetID: "msg_beta", calibratesBottom: true)
        )
    }

    func testInitialAppearanceWithLoadedMessagesCalibratesBottom() {
        var tracker = MissionChatScrollTracker()
        XCTAssertEqual(
            tracker.consume(trigger(messageCount: 2, lastMessageID: "msg_2")),
            MissionChatScrollPlan(targetID: "msg_2", calibratesBottom: true)
        )
    }

    func testAppendingMessageChangingCountAndLastIDTriggersOnce() {
        var tracker = MissionChatScrollTracker()
        _ = tracker.consume(trigger(messageCount: 1, lastMessageID: "msg_1"))
        let appended = trigger(messageCount: 2, lastMessageID: "msg_2")
        XCTAssertEqual(
            tracker.consume(appended),
            MissionChatScrollPlan(targetID: "msg_2", calibratesBottom: false)
        )
        XCTAssertNil(tracker.consume(appended))
    }

    func testProgressReplacedByDoneWithSameCountTriggersScroll() {
        var tracker = MissionChatScrollTracker()
        _ = tracker.consume(trigger(messageCount: 2, lastMessageID: "msg_progress"))
        let done = trigger(messageCount: 2, lastMessageID: "msg_done")
        XCTAssertEqual(
            tracker.consume(done),
            MissionChatScrollPlan(targetID: "msg_done", calibratesBottom: false)
        )
        XCTAssertNil(tracker.consume(done))
    }

    func testIdenticalSnapshotDoesNotRetriggerScroll() {
        var tracker = MissionChatScrollTracker()
        let snapshot = trigger(messageCount: 3, lastMessageID: "msg_3")
        XCTAssertEqual(
            tracker.consume(snapshot),
            MissionChatScrollPlan(targetID: "msg_3", calibratesBottom: true)
        )
        XCTAssertNil(tracker.consume(snapshot))
        XCTAssertNil(tracker.consume(snapshot))
    }

    func testWindowSliceEmptyList() {
        let slice = MissionChatWindowSlice(
            messages: [],
            limit: MissionChatWindowSlice.defaultLimit
        )
        XCTAssertTrue(slice.displayed.isEmpty)
        XCTAssertEqual(slice.hiddenCount, 0)
        XCTAssertEqual(slice.nextExpandCount, 0)
    }

    func testWindowSliceKeepsAllMessagesBelowDefaultLimit() {
        let messages = (0..<10).map { index in
            message(id: "msg_\(index)")
        }
        let slice = MissionChatWindowSlice(
            messages: messages,
            limit: MissionChatWindowSlice.defaultLimit
        )
        XCTAssertEqual(slice.displayed, messages)
        XCTAssertEqual(slice.hiddenCount, 0)
        XCTAssertEqual(slice.nextExpandCount, 0)
    }

    func testWindowSliceDefaultsToNewest25Of100Messages() {
        let messages = (0..<100).map { index in
            message(id: "msg_\(index)")
        }
        let slice = MissionChatWindowSlice(
            messages: messages,
            limit: MissionChatWindowSlice.defaultLimit
        )
        XCTAssertEqual(MissionChatWindowSlice.defaultLimit, 25)
        XCTAssertEqual(MissionChatWindowSlice.step, 25)
        XCTAssertEqual(
            slice.displayed.map { message in message.id },
            (75..<100).map { index in "msg_\(index)" }
        )
        XCTAssertEqual(slice.hiddenCount, 75)
        XCTAssertEqual(slice.nextExpandCount, 25)
    }

    func testWindowSliceExpandsInStepsAndStopsAtFullWindow() {
        let messages = (0..<100).map { index in
            message(id: "msg_\(index)")
        }

        let expandedOnce = MissionChatWindowSlice(messages: messages, limit: 50)
        XCTAssertEqual(expandedOnce.displayed.count, 50)
        XCTAssertEqual(expandedOnce.displayed.first?.id, "msg_50")
        XCTAssertEqual(expandedOnce.displayed.last?.id, "msg_99")
        XCTAssertEqual(expandedOnce.hiddenCount, 50)
        XCTAssertEqual(expandedOnce.nextExpandCount, 25)

        let expandedTwice = MissionChatWindowSlice(messages: messages, limit: 75)
        XCTAssertEqual(expandedTwice.displayed.count, 75)
        XCTAssertEqual(expandedTwice.displayed.first?.id, "msg_25")
        XCTAssertEqual(expandedTwice.hiddenCount, 25)
        XCTAssertEqual(expandedTwice.nextExpandCount, 25)

        let finalStep = MissionChatWindowSlice(messages: messages, limit: 90)
        XCTAssertEqual(finalStep.displayed.count, 90)
        XCTAssertEqual(finalStep.hiddenCount, 10)
        XCTAssertEqual(finalStep.nextExpandCount, 10)

        let fullyExpanded = MissionChatWindowSlice(messages: messages, limit: 100)
        XCTAssertEqual(fullyExpanded.displayed, messages)
        XCTAssertEqual(fullyExpanded.hiddenCount, 0)
        XCTAssertEqual(fullyExpanded.nextExpandCount, 0)

        let overExpanded = MissionChatWindowSlice(messages: messages, limit: 150)
        XCTAssertEqual(overExpanded.displayed, messages)
        XCTAssertEqual(overExpanded.hiddenCount, 0)
        XCTAssertEqual(overExpanded.nextExpandCount, 0)
    }
}
