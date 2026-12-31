import XCTest
import Foundation
@testable import PigeonKit

/// Pure arbitration tests for snapshot / per-mission message refreshes:
/// monotonic sequences, sync generation, stream guards, in-flight coalescing,
/// pending clearing only for the latest demand, stale rejection and resets.
final class MissionRefreshCoordinatorTests: XCTestCase {
    private let generation: UInt64 = 7
    private let stream = "stream-alpha"

    // MARK: Snapshot

    func testBeginHandsOutGloballyMonotonicSequencesTaggedWithGenerationAndStream() {
        var coordinator = MissionRefreshCoordinator()

        coordinator.requestSnapshotRefresh()
        let snapshot = coordinator.beginSnapshotRefresh(
            generation: generation, streamID: stream
        )
        XCTAssertNotNil(snapshot)
        XCTAssertEqual(
            coordinator.completeSnapshot(
                snapshot!, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .apply(clearPending: true)
        )

        coordinator.requestMessageRefresh(missionID: "mis_a")
        let messageA = coordinator.beginMessageRefresh(
            missionID: "mis_a", generation: generation, streamID: stream
        )
        coordinator.requestMessageRefresh(missionID: "mis_b")
        let messageB = coordinator.beginMessageRefresh(
            missionID: "mis_b", generation: generation, streamID: stream
        )
        coordinator.requestSnapshotRefresh()
        let secondSnapshot = coordinator.beginSnapshotRefresh(
            generation: generation + 1, streamID: "stream-beta"
        )
        XCTAssertNotNil(messageA)
        XCTAssertNotNil(messageB)
        XCTAssertNotNil(secondSnapshot)

        let sequences = [
            snapshot!.sequence,
            messageA!.request.sequence,
            messageB!.request.sequence,
            secondSnapshot!.sequence,
        ]
        XCTAssertEqual(sequences, sequences.sorted(), "every begin hands out a larger sequence")
        XCTAssertEqual(Set(sequences).count, sequences.count, "sequences are unique")
        XCTAssertEqual(messageA!.missionID, "mis_a")
        XCTAssertEqual(messageB!.missionID, "mis_b")
        XCTAssertEqual(messageA!.request.generation, generation)
        XCTAssertEqual(messageA!.request.streamID, stream)
        XCTAssertEqual(secondSnapshot!.generation, generation + 1)
        XCTAssertEqual(secondSnapshot!.streamID, "stream-beta")
    }

    // MARK: P1-07 same-generation freshness

    func testStaleSnapshotByAppliedCursorIsRejectedAndKeepsPending() {
        var coordinator = MissionRefreshCoordinator()
        coordinator.requestSnapshotRefresh()
        let request = coordinator.beginSnapshotRefresh(
            generation: generation, streamID: stream
        )!

        // The same generation's WS has already applied seq 101 while this
        // snapshot only carries highWater 100. It must not apply and must not
        // clear the pending refresh demand; the in-flight slot is freed so the
        // caller can refetch.
        let stale = coordinator.completeSnapshot(
            request, responseStreamID: stream, generation: generation, streamID: stream,
            snapshotHighWater: 100, appliedCursor: 101, appliedHighWater: 101
        )
        XCTAssertEqual(stale, .stale)
        XCTAssertTrue(coordinator.pendingSnapshot)
        XCTAssertNil(coordinator.inFlightSnapshot)
        XCTAssertEqual(coordinator.lastAppliedSnapshotSequence, 0)

        let retry = coordinator.beginSnapshotRefresh(
            generation: generation, streamID: stream
        )
        XCTAssertNotNil(retry)
        XCTAssertGreaterThan(retry!.sequence, request.sequence)
        let applied = coordinator.completeSnapshot(
            retry!, responseStreamID: stream, generation: generation, streamID: stream,
            snapshotHighWater: 101, appliedCursor: 101, appliedHighWater: 101
        )
        XCTAssertEqual(applied, .apply(clearPending: true))
        XCTAssertFalse(coordinator.pendingSnapshot)
        XCTAssertEqual(coordinator.lastAppliedSnapshotSequence, retry!.sequence)
    }

    func testStaleSnapshotByAppliedHighWaterIsRejected() {
        var coordinator = MissionRefreshCoordinator()
        coordinator.requestSnapshotRefresh()
        let request = coordinator.beginSnapshotRefresh(
            generation: generation, streamID: stream
        )!
        // Even before the cursor reaches the snapshot's highWater, a snapshot
        // older than the accepted highWater cannot be applied.
        let verdict = coordinator.completeSnapshot(
            request, responseStreamID: stream, generation: generation, streamID: stream,
            snapshotHighWater: 100, appliedCursor: 90, appliedHighWater: 101
        )
        XCTAssertEqual(verdict, .stale)
        XCTAssertTrue(coordinator.pendingSnapshot)
        XCTAssertNil(coordinator.inFlightSnapshot)
        XCTAssertEqual(coordinator.lastAppliedSnapshotSequence, 0)
    }

    func testEqualHighWaterSnapshotStillAppliesAndStreamResetWinsOverFreshness() {
        var coordinator = MissionRefreshCoordinator()
        coordinator.requestSnapshotRefresh()
        let equal = coordinator.beginSnapshotRefresh(
            generation: generation, streamID: stream
        )!
        XCTAssertEqual(
            coordinator.completeSnapshot(
                equal, responseStreamID: stream, generation: generation, streamID: stream,
                snapshotHighWater: 101, appliedCursor: 101, appliedHighWater: 101
            ),
            .apply(clearPending: true)
        )

        // A new stream may legitimately restart its highWater below the old
        // cursor; stream mismatch must be reported as a reset, not stale.
        coordinator.requestSnapshotRefresh()
        let request = coordinator.beginSnapshotRefresh(
            generation: generation, streamID: stream
        )!
        XCTAssertEqual(
            coordinator.completeSnapshot(
                request, responseStreamID: "stream-beta",
                generation: generation, streamID: stream,
                snapshotHighWater: 5, appliedCursor: 101, appliedHighWater: 101
            ),
            .streamReset
        )
    }

    func testSnapshotRefreshDuringInFlightKeepsPendingUntilLatestDemandCompletes() {
        var coordinator = MissionRefreshCoordinator()
        coordinator.requestSnapshotRefresh()
        XCTAssertTrue(coordinator.pendingSnapshot)

        let first = coordinator.beginSnapshotRefresh(
            generation: generation, streamID: stream
        )
        XCTAssertNotNil(first)

        // A newer refresh demand arrives while the first request is suspended.
        coordinator.requestSnapshotRefresh()
        XCTAssertTrue(coordinator.pendingSnapshot)
        // Coalesce: no second concurrent fetch for the same key.
        XCTAssertNil(
            coordinator.beginSnapshotRefresh(generation: generation, streamID: stream)
        )
        XCTAssertEqual(coordinator.inFlightSnapshot, first)

        // The older in-flight completion applies but must NOT clear pending.
        let firstVerdict = coordinator.completeSnapshot(
            first!, responseStreamID: stream, generation: generation, streamID: stream
        )
        XCTAssertEqual(firstVerdict, .apply(clearPending: false))
        XCTAssertTrue(coordinator.pendingSnapshot)
        XCTAssertEqual(coordinator.lastAppliedSnapshotSequence, first!.sequence)
        XCTAssertNil(coordinator.inFlightSnapshot)

        // The completion loop retries for the newer demand; only that request
        // may clear pending.
        let second = coordinator.beginSnapshotRefresh(
            generation: generation, streamID: stream
        )
        XCTAssertNotNil(second)
        XCTAssertGreaterThan(second!.sequence, first!.sequence)
        let secondVerdict = coordinator.completeSnapshot(
            second!, responseStreamID: stream, generation: generation, streamID: stream
        )
        XCTAssertEqual(secondVerdict, .apply(clearPending: true))
        XCTAssertFalse(coordinator.pendingSnapshot)
        XCTAssertEqual(coordinator.lastAppliedSnapshotSequence, second!.sequence)
    }

    func testLateOldSnapshotResponseCannotOverwriteNewerAppliedState() {
        var coordinator = MissionRefreshCoordinator()
        coordinator.requestSnapshotRefresh()
        let old = coordinator.beginSnapshotRefresh(
            generation: generation, streamID: stream
        )!

        // The old transport read failed/cancelled (clearing its slot), but its
        // response still arrives late.
        coordinator.failSnapshot(old)
        XCTAssertNil(coordinator.inFlightSnapshot)
        XCTAssertTrue(coordinator.pendingSnapshot)
        XCTAssertEqual(coordinator.lastAppliedSnapshotSequence, 0)

        let newer = coordinator.beginSnapshotRefresh(
            generation: generation, streamID: stream
        )!
        XCTAssertGreaterThan(newer.sequence, old.sequence)
        XCTAssertEqual(
            coordinator.completeSnapshot(
                newer, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .apply(clearPending: true)
        )
        let applied = coordinator.lastAppliedSnapshotSequence
        XCTAssertEqual(applied, newer.sequence)

        // Late, out-of-order old response is stale and never advances applied.
        XCTAssertEqual(
            coordinator.completeSnapshot(
                old, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .stale
        )
        XCTAssertEqual(coordinator.lastAppliedSnapshotSequence, applied)
        XCTAssertFalse(coordinator.pendingSnapshot)

        // A duplicate completion of the already-applied request is stale too.
        XCTAssertEqual(
            coordinator.completeSnapshot(
                newer, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .stale
        )
        XCTAssertEqual(coordinator.lastAppliedSnapshotSequence, applied)
    }

    func testDirectSnapshotLoadDoesNotClearPendingRefreshDemand() {
        var coordinator = MissionRefreshCoordinator()
        coordinator.requestSnapshotRefresh()

        // An authoritative direct load starts while a refresh demand is pending.
        let load = coordinator.beginSnapshotLoad(
            generation: generation, streamID: stream
        )
        XCTAssertNotNil(load)
        XCTAssertEqual(
            coordinator.completeSnapshot(
                load!, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .apply(clearPending: false)
        )
        XCTAssertTrue(coordinator.pendingSnapshot)
        XCTAssertEqual(coordinator.lastAppliedSnapshotSequence, load!.sequence)

        let refresh = coordinator.beginSnapshotRefresh(
            generation: generation, streamID: stream
        )
        XCTAssertNotNil(refresh)
        XCTAssertEqual(
            coordinator.completeSnapshot(
                refresh!, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .apply(clearPending: true)
        )
        XCTAssertFalse(coordinator.pendingSnapshot)
        XCTAssertEqual(coordinator.lastAppliedSnapshotSequence, refresh!.sequence)
    }

    func testDirectSnapshotLoadWithoutDemandCompletesWithoutClearingPending() {
        var coordinator = MissionRefreshCoordinator()
        let load = coordinator.beginSnapshotLoad(
            generation: generation, streamID: stream
        )!
        XCTAssertEqual(
            coordinator.completeSnapshot(
                load, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .apply(clearPending: false)
        )
        XCTAssertFalse(coordinator.pendingSnapshot)
        XCTAssertEqual(coordinator.lastAppliedSnapshotSequence, load.sequence)
    }

    func testSnapshotFromPreviousGenerationIsStaleAndLeavesPendingForRetry() {
        var coordinator = MissionRefreshCoordinator()
        coordinator.requestSnapshotRefresh()
        let request = coordinator.beginSnapshotRefresh(
            generation: generation, streamID: stream
        )!
        XCTAssertEqual(
            coordinator.completeSnapshot(
                request, responseStreamID: stream,
                generation: generation + 1, streamID: stream
            ),
            .stale
        )
        XCTAssertNil(coordinator.inFlightSnapshot)
        XCTAssertTrue(coordinator.pendingSnapshot)
        XCTAssertEqual(coordinator.lastAppliedSnapshotSequence, 0)

        let retry = coordinator.beginSnapshotRefresh(
            generation: generation + 1, streamID: stream
        )!
        XCTAssertGreaterThan(retry.sequence, request.sequence)
        XCTAssertEqual(
            coordinator.completeSnapshot(
                retry, responseStreamID: stream,
                generation: generation + 1, streamID: stream
            ),
            .apply(clearPending: true)
        )
        XCTAssertFalse(coordinator.pendingSnapshot)
    }

    func testSnapshotStreamMismatchReturnsStreamReset() {
        var coordinator = MissionRefreshCoordinator()

        coordinator.requestSnapshotRefresh()
        let expectedMismatch = coordinator.beginSnapshotRefresh(
            generation: generation, streamID: stream
        )!
        XCTAssertEqual(
            coordinator.completeSnapshot(
                expectedMismatch, responseStreamID: "stream-beta",
                generation: generation, streamID: stream
            ),
            .streamReset
        )
        XCTAssertNil(coordinator.inFlightSnapshot)
        XCTAssertEqual(coordinator.lastAppliedSnapshotSequence, 0)

        // A response matching the request but disagreeing with the current
        // non-empty stream also requires a reset.
        coordinator.requestSnapshotRefresh()
        let currentMismatch = coordinator.beginSnapshotRefresh(
            generation: generation, streamID: stream
        )!
        XCTAssertEqual(
            coordinator.completeSnapshot(
                currentMismatch, responseStreamID: stream,
                generation: generation, streamID: "stream-beta"
            ),
            .streamReset
        )
        XCTAssertNil(coordinator.inFlightSnapshot)
        XCTAssertEqual(coordinator.lastAppliedSnapshotSequence, 0)

        // Empty expected/current stream never triggers a false reset.
        coordinator.reset()
        coordinator.requestSnapshotRefresh()
        let fresh = coordinator.beginSnapshotRefresh(
            generation: generation, streamID: ""
        )!
        XCTAssertEqual(
            coordinator.completeSnapshot(
                fresh, responseStreamID: stream,
                generation: generation, streamID: ""
            ),
            .apply(clearPending: true)
        )
    }

    func testFailSnapshotNeverClearsPendingOrAdvancesAppliedSequence() {
        var coordinator = MissionRefreshCoordinator()
        coordinator.requestSnapshotRefresh()
        let request = coordinator.beginSnapshotRefresh(
            generation: generation, streamID: stream
        )!
        coordinator.failSnapshot(request)
        XCTAssertNil(coordinator.inFlightSnapshot)
        XCTAssertTrue(coordinator.pendingSnapshot)
        XCTAssertEqual(coordinator.lastAppliedSnapshotSequence, 0)

        // A stale fail cannot clear a newer in-flight request's slot.
        let retry = coordinator.beginSnapshotRefresh(
            generation: generation, streamID: stream
        )!
        coordinator.failSnapshot(request)
        XCTAssertEqual(coordinator.inFlightSnapshot, retry)
        XCTAssertTrue(coordinator.pendingSnapshot)
        XCTAssertEqual(
            coordinator.completeSnapshot(
                retry, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .apply(clearPending: true)
        )
    }

    // MARK: Messages

    func testConcurrentMessageRefreshPendingIsNotMisCleared() {
        var coordinator = MissionRefreshCoordinator()
        coordinator.requestMessageRefresh(missionID: "mis_a")
        XCTAssertTrue(coordinator.pendingMessageMissionIDs.contains("mis_a"))

        let first = coordinator.beginMessageRefresh(
            missionID: "mis_a", generation: generation, streamID: stream
        )!
        // A second refresh demand arrives while the first fetch is suspended.
        coordinator.requestMessageRefresh(missionID: "mis_a")
        XCTAssertTrue(coordinator.pendingMessageMissionIDs.contains("mis_a"))
        // Coalesce: begin returns nil and pending stays for the completion loop.
        XCTAssertNil(
            coordinator.beginMessageRefresh(
                missionID: "mis_a", generation: generation, streamID: stream
            )
        )
        XCTAssertEqual(coordinator.inFlightMessageRequests["mis_a"], first)

        // First completion applies, but the newer demand keeps pending set.
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                first, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .apply(clearPending: false)
        )
        XCTAssertTrue(coordinator.pendingMessageMissionIDs.contains("mis_a"))
        XCTAssertEqual(
            coordinator.lastAppliedMessageSequence["mis_a"], first.request.sequence
        )

        // Second fetch for the latest demand clears pending on completion.
        let second = coordinator.beginMessageRefresh(
            missionID: "mis_a", generation: generation, streamID: stream
        )!
        XCTAssertGreaterThan(second.request.sequence, first.request.sequence)
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                second, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .apply(clearPending: true)
        )
        XCTAssertFalse(coordinator.pendingMessageMissionIDs.contains("mis_a"))
        XCTAssertEqual(
            coordinator.lastAppliedMessageSequence["mis_a"], second.request.sequence
        )
        XCTAssertTrue(coordinator.inFlightMessageRequests.isEmpty)
    }

    func testStaleMessageResponseIsRejectedAndNeverRollsBack() {
        var coordinator = MissionRefreshCoordinator()
        coordinator.requestMessageRefresh(missionID: "mis_a")
        let first = coordinator.beginMessageRefresh(
            missionID: "mis_a", generation: generation, streamID: stream
        )!
        coordinator.requestMessageRefresh(missionID: "mis_a")
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                first, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .apply(clearPending: false)
        )
        let appliedA = coordinator.lastAppliedMessageSequence["mis_a"]

        // A late duplicate of the already-completed older request is stale.
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                first, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .stale
        )
        XCTAssertEqual(coordinator.lastAppliedMessageSequence["mis_a"], appliedA)
        XCTAssertTrue(coordinator.pendingMessageMissionIDs.contains("mis_a"))

        // An old response arriving after its failed request and a newer applied
        // response must not overwrite the newer state or clear pending.
        coordinator.requestMessageRefresh(missionID: "mis_b")
        let old = coordinator.beginMessageRefresh(
            missionID: "mis_b", generation: generation, streamID: stream
        )!
        coordinator.failMessageRefresh(old)
        XCTAssertTrue(coordinator.pendingMessageMissionIDs.contains("mis_b"))
        XCTAssertNil(coordinator.lastAppliedMessageSequence["mis_b"])

        let newer = coordinator.beginMessageRefresh(
            missionID: "mis_b", generation: generation, streamID: stream
        )!
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                newer, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .apply(clearPending: true)
        )
        XCTAssertFalse(coordinator.pendingMessageMissionIDs.contains("mis_b"))
        XCTAssertEqual(
            coordinator.lastAppliedMessageSequence["mis_b"], newer.request.sequence
        )

        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                old, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .stale
        )
        XCTAssertEqual(
            coordinator.lastAppliedMessageSequence["mis_b"], newer.request.sequence
        )
        XCTAssertNil(coordinator.inFlightMessageRequests["mis_b"])
    }

    func testMessageRefreshCoalescingIsPerMission() {
        var coordinator = MissionRefreshCoordinator()
        coordinator.requestMessageRefreshes(["mis_a", "mis_b"])
        let a = coordinator.beginMessageRefresh(
            missionID: "mis_a", generation: generation, streamID: stream
        )
        let b = coordinator.beginMessageRefresh(
            missionID: "mis_b", generation: generation, streamID: stream
        )
        XCTAssertNotNil(a)
        XCTAssertNotNil(b)
        XCTAssertNil(
            coordinator.beginMessageRefresh(
                missionID: "mis_a", generation: generation, streamID: stream
            )
        )
        XCTAssertNil(
            coordinator.beginMessageRefresh(
                missionID: "mis_b", generation: generation, streamID: stream
            )
        )

        // Completing mis_a clears only mis_a.
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                a!, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .apply(clearPending: true)
        )
        XCTAssertFalse(coordinator.pendingMessageMissionIDs.contains("mis_a"))
        XCTAssertTrue(coordinator.pendingMessageMissionIDs.contains("mis_b"))
        XCTAssertEqual(
            coordinator.lastAppliedMessageSequence["mis_a"], a!.request.sequence
        )
        XCTAssertNil(coordinator.lastAppliedMessageSequence["mis_b"])
        XCTAssertEqual(coordinator.inFlightMessageRequests["mis_b"], b)

        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                b!, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .apply(clearPending: true)
        )
        XCTAssertTrue(coordinator.pendingMessageMissionIDs.isEmpty)
        XCTAssertNil(coordinator.inFlightMessageRequests["mis_b"])
    }

    func testRefreshRequestedDuringDirectMessageLoadIsNotLost() {
        var coordinator = MissionRefreshCoordinator()
        let load = coordinator.beginMessageLoad(
            missionID: "mis_a", generation: generation, streamID: stream
        )!
        coordinator.requestMessageRefresh(missionID: "mis_a")
        XCTAssertNil(
            coordinator.beginMessageRefresh(
                missionID: "mis_a", generation: generation, streamID: stream
            )
        )
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                load, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .apply(clearPending: false)
        )
        XCTAssertTrue(coordinator.pendingMessageMissionIDs.contains("mis_a"))
        XCTAssertEqual(
            coordinator.lastAppliedMessageSequence["mis_a"], load.request.sequence
        )

        let refresh = coordinator.beginMessageRefresh(
            missionID: "mis_a", generation: generation, streamID: stream
        )!
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                refresh, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .apply(clearPending: true)
        )
        XCTAssertFalse(coordinator.pendingMessageMissionIDs.contains("mis_a"))
    }

    func testDirectMessageLoadDoesNotClearPendingRefreshDemand() {
        var coordinator = MissionRefreshCoordinator()
        coordinator.requestMessageRefresh(missionID: "mis_a")
        let load = coordinator.beginMessageLoad(
            missionID: "mis_a", generation: generation, streamID: stream
        )!
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                load, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .apply(clearPending: false)
        )
        XCTAssertTrue(coordinator.pendingMessageMissionIDs.contains("mis_a"))

        let refresh = coordinator.beginMessageRefresh(
            missionID: "mis_a", generation: generation, streamID: stream
        )!
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                refresh, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .apply(clearPending: true)
        )
        XCTAssertFalse(coordinator.pendingMessageMissionIDs.contains("mis_a"))
    }

    func testFailMessageRefreshKeepsPendingAndNeverAdvancesAppliedSequence() {
        var coordinator = MissionRefreshCoordinator()
        coordinator.requestMessageRefresh(missionID: "mis_a")
        let request = coordinator.beginMessageRefresh(
            missionID: "mis_a", generation: generation, streamID: stream
        )!
        coordinator.failMessageRefresh(request)
        XCTAssertNil(coordinator.inFlightMessageRequests["mis_a"])
        XCTAssertTrue(coordinator.pendingMessageMissionIDs.contains("mis_a"))
        XCTAssertNil(coordinator.lastAppliedMessageSequence["mis_a"])

        let retry = coordinator.beginMessageRefresh(
            missionID: "mis_a", generation: generation, streamID: stream
        )!
        XCTAssertGreaterThan(retry.request.sequence, request.request.sequence)
        // A late fail of the old request cannot clear the new in-flight slot.
        coordinator.failMessageRefresh(request)
        XCTAssertEqual(coordinator.inFlightMessageRequests["mis_a"], retry)
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                retry, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .apply(clearPending: true)
        )
        XCTAssertFalse(coordinator.pendingMessageMissionIDs.contains("mis_a"))
        XCTAssertEqual(
            coordinator.lastAppliedMessageSequence["mis_a"], retry.request.sequence
        )
    }

    func testMessageGenerationMismatchIsStaleAndStreamMismatchResets() {
        var coordinator = MissionRefreshCoordinator()
        coordinator.requestMessageRefresh(missionID: "mis_a")
        let staleGeneration = coordinator.beginMessageRefresh(
            missionID: "mis_a", generation: generation, streamID: stream
        )!
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                staleGeneration, responseStreamID: stream,
                generation: generation + 1, streamID: stream
            ),
            .stale
        )
        XCTAssertNil(coordinator.inFlightMessageRequests["mis_a"])
        XCTAssertTrue(coordinator.pendingMessageMissionIDs.contains("mis_a"))
        XCTAssertNil(coordinator.lastAppliedMessageSequence["mis_a"])

        let expectedStreamMismatch = coordinator.beginMessageRefresh(
            missionID: "mis_a", generation: generation + 1, streamID: stream
        )!
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                expectedStreamMismatch, responseStreamID: "stream-beta",
                generation: generation + 1, streamID: stream
            ),
            .streamReset
        )
        XCTAssertNil(coordinator.inFlightMessageRequests["mis_a"])
        XCTAssertNil(coordinator.lastAppliedMessageSequence["mis_a"])

        let currentStreamMismatch = coordinator.beginMessageRefresh(
            missionID: "mis_a", generation: generation + 1, streamID: stream
        )!
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                currentStreamMismatch, responseStreamID: stream,
                generation: generation + 1, streamID: "stream-beta"
            ),
            .streamReset
        )
        XCTAssertNil(coordinator.inFlightMessageRequests["mis_a"])
        XCTAssertNil(coordinator.lastAppliedMessageSequence["mis_a"])
    }

    func testEmptyMissionIDIsIgnored() {
        var coordinator = MissionRefreshCoordinator()
        coordinator.requestMessageRefresh(missionID: "")
        coordinator.requestMessageRefreshes([""])
        XCTAssertTrue(coordinator.pendingMessageMissionIDs.isEmpty)
        XCTAssertNil(
            coordinator.beginMessageRefresh(
                missionID: "", generation: generation, streamID: stream
            )
        )
        XCTAssertNil(
            coordinator.beginMessageLoad(
                missionID: "", generation: generation, streamID: stream
            )
        )
        XCTAssertTrue(coordinator.inFlightMessageRequests.isEmpty)
    }

    // MARK: Remove / prune

    func testRemoveMissionDropsPerMissionStateAndDroppedCompletionIsStale() {
        var coordinator = MissionRefreshCoordinator()
        coordinator.requestMessageRefresh(missionID: "mis_a")
        coordinator.requestMessageRefresh(missionID: "mis_b")
        let a = coordinator.beginMessageRefresh(
            missionID: "mis_a", generation: generation, streamID: stream
        )!
        let bLoad = coordinator.beginMessageLoad(
            missionID: "mis_b", generation: generation, streamID: stream
        )!
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                bLoad, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .apply(clearPending: false)
        )
        XCTAssertNotNil(coordinator.lastAppliedMessageSequence["mis_b"])
        XCTAssertTrue(coordinator.pendingMessageMissionIDs.contains("mis_b"))

        coordinator.removeMission("mis_a")
        XCTAssertFalse(coordinator.pendingMessageMissionIDs.contains("mis_a"))
        XCTAssertNil(coordinator.inFlightMessageRequests["mis_a"])
        XCTAssertNil(coordinator.lastAppliedMessageSequence["mis_a"])
        // mis_b is untouched: its direct load did not satisfy its refresh demand.
        XCTAssertTrue(coordinator.pendingMessageMissionIDs.contains("mis_b"))
        XCTAssertNotNil(coordinator.lastAppliedMessageSequence["mis_b"])

        // Completion of the dropped request is stale.
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                a, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .stale
        )
        XCTAssertNil(coordinator.lastAppliedMessageSequence["mis_a"])

        // A fresh demand for the same mission works and gets a newer sequence.
        coordinator.requestMessageRefresh(missionID: "mis_a")
        let retry = coordinator.beginMessageRefresh(
            missionID: "mis_a", generation: generation, streamID: stream
        )!
        XCTAssertGreaterThan(retry.request.sequence, a.request.sequence)
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                retry, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .apply(clearPending: true)
        )
        XCTAssertFalse(coordinator.pendingMessageMissionIDs.contains("mis_a"))
    }

    func testPruneMissionsRemovesOnlyDeadMissions() {
        var coordinator = MissionRefreshCoordinator()
        coordinator.requestMessageRefreshes(["mis_a", "mis_b", "mis_dead"])
        let alive = coordinator.beginMessageRefresh(
            missionID: "mis_a", generation: generation, streamID: stream
        )!
        let dead = coordinator.beginMessageRefresh(
            missionID: "mis_dead", generation: generation, streamID: stream
        )!

        coordinator.pruneMissions(keeping: ["mis_a", "mis_b"])
        XCTAssertFalse(coordinator.pendingMessageMissionIDs.contains("mis_dead"))
        XCTAssertTrue(coordinator.pendingMessageMissionIDs.contains("mis_a"))
        XCTAssertTrue(coordinator.pendingMessageMissionIDs.contains("mis_b"))
        XCTAssertNil(coordinator.inFlightMessageRequests["mis_dead"])
        XCTAssertEqual(coordinator.inFlightMessageRequests["mis_a"], alive)

        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                dead, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .stale
        )
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                alive, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .apply(clearPending: true)
        )
    }

    // MARK: New sync generation supersedes stale in-flight requests (B-1)

    func testNewGenerationSupersedesInFlightSnapshotRefresh() {
        var coordinator = MissionRefreshCoordinator()
        coordinator.requestSnapshotRefresh()
        let old = coordinator.beginSnapshotRefresh(
            generation: 1, streamID: stream
        )!
        XCTAssertEqual(coordinator.inFlightSnapshot, old)

        // `cancelSyncLoop` / `reconnectNow` bumped the generation. The old
        // generation's request still occupies the slot, but it can never apply,
        // so the new generation must supersede it instead of getting `nil`.
        let fresh = coordinator.beginSnapshotRefresh(generation: 2, streamID: stream)
        XCTAssertNotNil(fresh, "new generation must supersede the old in-flight request")
        XCTAssertGreaterThan(fresh!.sequence, old.sequence)
        XCTAssertEqual(coordinator.inFlightSnapshot, fresh)
        XCTAssertTrue(coordinator.pendingSnapshot)

        // The superseded request's fail is a no-op and must not clear the slot.
        coordinator.failSnapshot(old)
        XCTAssertEqual(coordinator.inFlightSnapshot, fresh)

        // Its late completion is stale under either generation and must not
        // touch the new in-flight slot, applied state or pending flag.
        XCTAssertEqual(
            coordinator.completeSnapshot(
                old, responseStreamID: stream, generation: 2, streamID: stream
            ),
            .stale
        )
        XCTAssertEqual(coordinator.inFlightSnapshot, fresh)
        XCTAssertEqual(coordinator.lastAppliedSnapshotSequence, 0)
        XCTAssertTrue(coordinator.pendingSnapshot)
        XCTAssertEqual(
            coordinator.completeSnapshot(
                old, responseStreamID: stream, generation: 1, streamID: stream
            ),
            .stale
        )
        XCTAssertEqual(coordinator.inFlightSnapshot, fresh)

        // The new request applies and clears pending normally.
        XCTAssertEqual(
            coordinator.completeSnapshot(
                fresh!, responseStreamID: stream, generation: 2, streamID: stream
            ),
            .apply(clearPending: true)
        )
        XCTAssertNil(coordinator.inFlightSnapshot)
        XCTAssertFalse(coordinator.pendingSnapshot)
        XCTAssertEqual(coordinator.lastAppliedSnapshotSequence, fresh!.sequence)
    }

    func testNewGenerationSupersedesInFlightSnapshotLoad() {
        var coordinator = MissionRefreshCoordinator()
        let old = coordinator.beginSnapshotLoad(
            generation: 1, streamID: stream
        )!
        let fresh = coordinator.beginSnapshotLoad(
            generation: 2, streamID: stream
        )
        XCTAssertNotNil(fresh, "new generation must supersede the old in-flight load")
        XCTAssertGreaterThan(fresh!.sequence, old.sequence)
        XCTAssertEqual(coordinator.inFlightSnapshot, fresh)

        coordinator.failSnapshot(old)
        XCTAssertEqual(coordinator.inFlightSnapshot, fresh)
        XCTAssertEqual(
            coordinator.completeSnapshot(
                old, responseStreamID: stream, generation: 2, streamID: stream
            ),
            .stale
        )
        XCTAssertEqual(coordinator.inFlightSnapshot, fresh)
        XCTAssertEqual(coordinator.lastAppliedSnapshotSequence, 0)

        XCTAssertEqual(
            coordinator.completeSnapshot(
                fresh!, responseStreamID: stream, generation: 2, streamID: stream
            ),
            .apply(clearPending: false)
        )
        XCTAssertEqual(coordinator.lastAppliedSnapshotSequence, fresh!.sequence)
        XCTAssertFalse(coordinator.pendingSnapshot)
    }

    func testSameGenerationInFlightSnapshotStillCoalescesAcrossLoadAndRefresh() {
        var coordinator = MissionRefreshCoordinator()
        let load = coordinator.beginSnapshotLoad(
            generation: 2, streamID: stream
        )!
        XCTAssertNil(coordinator.beginSnapshotLoad(generation: 2, streamID: stream))
        XCTAssertNil(coordinator.beginSnapshotRefresh(generation: 2, streamID: stream))
        XCTAssertEqual(coordinator.inFlightSnapshot, load)
        XCTAssertEqual(
            coordinator.completeSnapshot(
                load, responseStreamID: stream, generation: 2, streamID: stream
            ),
            .apply(clearPending: false)
        )
    }

    func testNewGenerationSupersedesInFlightMessageRefreshPerMission() {
        var coordinator = MissionRefreshCoordinator()
        coordinator.requestMessageRefresh(missionID: "mis_a")
        coordinator.requestMessageRefresh(missionID: "mis_b")
        let oldA = coordinator.beginMessageRefresh(
            missionID: "mis_a", generation: 1, streamID: stream
        )!
        let oldB = coordinator.beginMessageRefresh(
            missionID: "mis_b", generation: 1, streamID: stream
        )!

        let freshAOptional = coordinator.beginMessageRefresh(
            missionID: "mis_a", generation: 2, streamID: stream
        )
        XCTAssertNotNil(freshAOptional, "new generation must supersede the old in-flight refresh")
        let freshA = freshAOptional!
        XCTAssertGreaterThan(freshA.request.sequence, oldA.request.sequence)
        XCTAssertEqual(coordinator.inFlightMessageRequests["mis_a"], freshA)
        // Superseding one mission's slot leaves the other mission untouched.
        XCTAssertEqual(coordinator.inFlightMessageRequests["mis_b"], oldB)
        XCTAssertTrue(coordinator.pendingMessageMissionIDs.contains("mis_a"))

        // Old fail is a no-op; old late completion is stale; neither can clear
        // or overwrite the new generation's request.
        coordinator.failMessageRefresh(oldA)
        XCTAssertEqual(coordinator.inFlightMessageRequests["mis_a"], freshA)
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                oldA, responseStreamID: stream, generation: 2, streamID: stream
            ),
            .stale
        )
        XCTAssertEqual(coordinator.inFlightMessageRequests["mis_a"], freshA)
        XCTAssertNil(coordinator.lastAppliedMessageSequence["mis_a"])
        XCTAssertTrue(coordinator.pendingMessageMissionIDs.contains("mis_a"))

        let freshB = coordinator.beginMessageRefresh(
            missionID: "mis_b", generation: 2, streamID: stream
        )!
        XCTAssertGreaterThan(freshB.request.sequence, oldB.request.sequence)
        XCTAssertEqual(coordinator.inFlightMessageRequests["mis_b"], freshB)
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                oldB, responseStreamID: stream, generation: 2, streamID: stream
            ),
            .stale
        )
        XCTAssertEqual(coordinator.inFlightMessageRequests["mis_b"], freshB)
        XCTAssertNil(coordinator.lastAppliedMessageSequence["mis_b"])

        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                freshA, responseStreamID: stream, generation: 2, streamID: stream
            ),
            .apply(clearPending: true)
        )
        XCTAssertFalse(coordinator.pendingMessageMissionIDs.contains("mis_a"))
        XCTAssertTrue(coordinator.pendingMessageMissionIDs.contains("mis_b"))
        XCTAssertEqual(
            coordinator.lastAppliedMessageSequence["mis_a"], freshA.request.sequence
        )
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                freshB, responseStreamID: stream, generation: 2, streamID: stream
            ),
            .apply(clearPending: true)
        )
        XCTAssertTrue(coordinator.pendingMessageMissionIDs.isEmpty)
        XCTAssertEqual(
            coordinator.lastAppliedMessageSequence["mis_b"], freshB.request.sequence
        )
    }

    func testNewGenerationSupersedesInFlightMessageLoadAndKeepsRefreshDemand() {
        var coordinator = MissionRefreshCoordinator()
        // Old-generation direct load is in flight, then a refresh is demanded.
        let oldLoad = coordinator.beginMessageLoad(
            missionID: "mis_a", generation: 1, streamID: stream
        )!
        coordinator.requestMessageRefresh(missionID: "mis_a")

        // The reconnect's new generation begins a refresh: it supersedes the
        // old load and becomes the latest demand.
        let fresh = coordinator.beginMessageRefresh(
            missionID: "mis_a", generation: 2, streamID: stream
        )
        XCTAssertNotNil(fresh)
        XCTAssertGreaterThan(fresh!.request.sequence, oldLoad.request.sequence)
        XCTAssertEqual(coordinator.inFlightMessageRequests["mis_a"], fresh)
        XCTAssertTrue(coordinator.pendingMessageMissionIDs.contains("mis_a"))

        coordinator.failMessageRefresh(oldLoad)
        XCTAssertEqual(coordinator.inFlightMessageRequests["mis_a"], fresh)
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                oldLoad, responseStreamID: stream, generation: 2, streamID: stream
            ),
            .stale
        )
        XCTAssertEqual(coordinator.inFlightMessageRequests["mis_a"], fresh)
        XCTAssertNil(coordinator.lastAppliedMessageSequence["mis_a"])
        XCTAssertTrue(coordinator.pendingMessageMissionIDs.contains("mis_a"))

        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                fresh!, responseStreamID: stream, generation: 2, streamID: stream
            ),
            .apply(clearPending: true)
        )
        XCTAssertFalse(coordinator.pendingMessageMissionIDs.contains("mis_a"))
        XCTAssertEqual(
            coordinator.lastAppliedMessageSequence["mis_a"], fresh!.request.sequence
        )
    }

    func testNewGenerationSupersedesInFlightMessageLoad() {
        var coordinator = MissionRefreshCoordinator()
        let old = coordinator.beginMessageLoad(
            missionID: "mis_a", generation: 1, streamID: stream
        )!
        let fresh = coordinator.beginMessageLoad(
            missionID: "mis_a", generation: 2, streamID: stream
        )
        XCTAssertNotNil(fresh, "new generation must supersede the old in-flight load")
        XCTAssertGreaterThan(fresh!.request.sequence, old.request.sequence)
        XCTAssertEqual(coordinator.inFlightMessageRequests["mis_a"], fresh)

        coordinator.failMessageRefresh(old)
        XCTAssertEqual(coordinator.inFlightMessageRequests["mis_a"], fresh)
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                old, responseStreamID: stream, generation: 2, streamID: stream
            ),
            .stale
        )
        XCTAssertEqual(coordinator.inFlightMessageRequests["mis_a"], fresh)
        XCTAssertNil(coordinator.lastAppliedMessageSequence["mis_a"])

        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                fresh!, responseStreamID: stream, generation: 2, streamID: stream
            ),
            .apply(clearPending: false)
        )
        XCTAssertEqual(
            coordinator.lastAppliedMessageSequence["mis_a"], fresh!.request.sequence
        )
    }

    // MARK: Reset

    func testResetClearsStateButKeepsSequenceCounterAdvancing() {
        var coordinator = MissionRefreshCoordinator()
        coordinator.requestSnapshotRefresh()
        let oldSnapshot = coordinator.beginSnapshotRefresh(
            generation: generation, streamID: stream
        )!
        coordinator.requestMessageRefresh(missionID: "mis_a")
        let oldMessage = coordinator.beginMessageRefresh(
            missionID: "mis_a", generation: generation, streamID: stream
        )!

        coordinator.reset()
        XCTAssertFalse(coordinator.pendingSnapshot)
        XCTAssertTrue(coordinator.pendingMessageMissionIDs.isEmpty)
        XCTAssertNil(coordinator.inFlightSnapshot)
        XCTAssertTrue(coordinator.inFlightMessageRequests.isEmpty)
        XCTAssertEqual(coordinator.lastAppliedSnapshotSequence, 0)
        XCTAssertTrue(coordinator.lastAppliedMessageSequence.isEmpty)

        // Requests handed out before the reset can never apply afterwards.
        XCTAssertEqual(
            coordinator.completeSnapshot(
                oldSnapshot, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .stale
        )
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                oldMessage, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .stale
        )

        // New requests get strictly larger sequences and apply normally.
        coordinator.requestSnapshotRefresh()
        let newSnapshot = coordinator.beginSnapshotRefresh(
            generation: generation, streamID: stream
        )!
        XCTAssertGreaterThan(newSnapshot.sequence, oldSnapshot.sequence)
        XCTAssertEqual(
            coordinator.completeSnapshot(
                newSnapshot, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .apply(clearPending: true)
        )
        coordinator.requestMessageRefresh(missionID: "mis_a")
        let newMessage = coordinator.beginMessageRefresh(
            missionID: "mis_a", generation: generation, streamID: stream
        )!
        XCTAssertGreaterThan(newMessage.request.sequence, oldMessage.request.sequence)
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                newMessage, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .apply(clearPending: true)
        )
        XCTAssertEqual(
            coordinator.lastAppliedMessageSequence["mis_a"], newMessage.request.sequence
        )

        // Old responses arriving after the new ones were applied stay stale.
        XCTAssertEqual(
            coordinator.completeSnapshot(
                oldSnapshot, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .stale
        )
        XCTAssertEqual(
            coordinator.completeMessageRefresh(
                oldMessage, responseStreamID: stream,
                generation: generation, streamID: stream
            ),
            .stale
        )
        XCTAssertEqual(coordinator.lastAppliedSnapshotSequence, newSnapshot.sequence)
        XCTAssertEqual(
            coordinator.lastAppliedMessageSequence["mis_a"], newMessage.request.sequence
        )

        // A second reset clears the applied sequence but still advances the
        // global counter.
        coordinator.reset()
        XCTAssertEqual(coordinator.lastAppliedSnapshotSequence, 0)
        XCTAssertTrue(coordinator.lastAppliedMessageSequence.isEmpty)
        coordinator.requestSnapshotRefresh()
        let thirdSnapshot = coordinator.beginSnapshotRefresh(
            generation: generation, streamID: stream
        )!
        XCTAssertGreaterThan(thirdSnapshot.sequence, newSnapshot.sequence)
        XCTAssertGreaterThan(thirdSnapshot.sequence, newMessage.request.sequence)
    }
}
