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
}
