import Foundation

/// Pure arbitration for snapshot and per-mission message refreshes.
///
/// Every `begin*` hands out a globally monotonic sequence tagged with the sync
/// generation and expected stream id. Completion compares that sequence with
/// the latest registered demand, so:
/// - a slow/older response can never overwrite a newer applied projection;
/// - a response from a previous generation or stream is rejected;
/// - a pending flag is cleared only by the request that satisfies the latest
///   demand (a refresh requested while a request is in flight stays pending).
///
/// Failures/cancellations clear the in-flight slot but never clear pending and
/// never advance the applied sequence, so the retry loop keeps its demand.
struct MissionRefreshCoordinator: Equatable {
    struct Request: Equatable, Sendable {
        let sequence: UInt64
        let generation: UInt64
        let streamID: String
    }

    struct MessageRequest: Equatable, Sendable {
        let missionID: String
        let request: Request
    }

    enum Verdict: Equatable, Sendable {
        case apply(clearPending: Bool)
        case stale
        case streamReset
    }

    private(set) var pendingSnapshot: Bool = false
    private(set) var pendingMessageMissionIDs: Set<String> = []
    private(set) var inFlightSnapshot: Request?
    private(set) var inFlightMessageRequests: [String: MessageRequest] = [:]
    private(set) var lastAppliedSnapshotSequence: UInt64 = 0
    private(set) var lastAppliedMessageSequence: [String: UInt64] = [:]

    /// Globally monotonic counter. `reset()` never rewinds it, so responses
    /// handed out before a reset stay older than anything allocated afterwards.
    private var nextSequence: UInt64 = 0
    /// Latest demand sequence per key. Registering a refresh while a request is
    /// in flight bumps the demand above the in-flight request's sequence, which
    /// is what keeps pending set for the completion loop to retry.
    private var latestSnapshotDemand: UInt64 = 0
    private var latestMessageDemand: [String: UInt64] = [:]

    init() {}

    // MARK: Demand registration

    mutating func requestSnapshotRefresh() {
        pendingSnapshot = true
        latestSnapshotDemand = allocateSequence()
    }

    mutating func requestMessageRefresh(missionID: String) {
        guard !missionID.isEmpty else { return }
        pendingMessageMissionIDs.insert(missionID)
        latestMessageDemand[missionID] = allocateSequence()
    }

    mutating func requestMessageRefreshes(_ missionIDs: Set<String>) {
        for missionID in missionIDs {
            requestMessageRefresh(missionID: missionID)
        }
    }

    /// Drops every piece of per-mission state (pending, demand, applied and
    /// in-flight). Completion of a dropped request therefore returns `.stale`.
    mutating func removeMission(_ missionID: String) {
        guard !missionID.isEmpty else { return }
        pendingMessageMissionIDs.remove(missionID)
        latestMessageDemand.removeValue(forKey: missionID)
        lastAppliedMessageSequence.removeValue(forKey: missionID)
        inFlightMessageRequests.removeValue(forKey: missionID)
    }

    /// Drops per-mission state for every mission no longer in the snapshot.
    mutating func pruneMissions(keeping alive: Set<String>) {
        let tracked = pendingMessageMissionIDs
            .union(latestMessageDemand.keys)
            .union(lastAppliedMessageSequence.keys)
            .union(inFlightMessageRequests.keys)
        for missionID in tracked where !alive.contains(missionID) {
            removeMission(missionID)
        }
    }

    // MARK: Begin

    /// Begins a demand-driven snapshot refresh. Returns `nil` when a
    /// same-generation snapshot request is already in flight (pending stays set
    /// for the loop to retry).
    ///
    /// A request from an older sync generation can never apply (completion
    /// compares generations and returns `.stale`), so it must not block the new
    /// generation: the new request supersedes the old in-flight slot. The old
    /// request's `complete*` then fails the identity guard (`.stale`) and its
    /// `fail*` becomes a no-op, so neither can clobber the new request.
    mutating func beginSnapshotRefresh(generation: UInt64, streamID: String) -> Request? {
        if let inFlight = inFlightSnapshot, inFlight.generation == generation {
            return nil
        }
        let request = Request(
            sequence: allocateSequence(), generation: generation, streamID: streamID
        )
        inFlightSnapshot = request
        latestSnapshotDemand = request.sequence
        return request
    }

    /// Begins a direct snapshot load (bootstrap / authoritative refresh). It is
    /// not a registered demand but still owns the single in-flight slot. A
    /// same-generation in-flight request coalesces; an older-generation one is
    /// superseded (see `beginSnapshotRefresh`).
    mutating func beginSnapshotLoad(generation: UInt64, streamID: String) -> Request? {
        if let inFlight = inFlightSnapshot, inFlight.generation == generation {
            return nil
        }
        let request = Request(
            sequence: allocateSequence(), generation: generation, streamID: streamID
        )
        inFlightSnapshot = request
        return request
    }

    /// Begins a demand-driven message refresh for one mission. Returns `nil`
    /// when that mission already has a same-generation message request in
    /// flight; an older-generation in-flight request for the mission is
    /// superseded the same way as snapshots.
    mutating func beginMessageRefresh(
        missionID: String, generation: UInt64, streamID: String
    ) -> MessageRequest? {
        guard !missionID.isEmpty else { return nil }
        if let inFlight = inFlightMessageRequests[missionID],
           inFlight.request.generation == generation {
            return nil
        }
        let request = Request(
            sequence: allocateSequence(), generation: generation, streamID: streamID
        )
        let messageRequest = MessageRequest(missionID: missionID, request: request)
        inFlightMessageRequests[missionID] = messageRequest
        latestMessageDemand[missionID] = request.sequence
        return messageRequest
    }

    /// Begins a direct message load (bootstrap / ensure / authoritative
    /// refresh). It does not register a demand but owns the mission's in-flight
    /// slot so a same-generation concurrent refresh coalesces onto it; an
    /// older-generation in-flight request is superseded.
    mutating func beginMessageLoad(
        missionID: String, generation: UInt64, streamID: String
    ) -> MessageRequest? {
        guard !missionID.isEmpty else { return nil }
        if let inFlight = inFlightMessageRequests[missionID],
           inFlight.request.generation == generation {
            return nil
        }
        let request = Request(
            sequence: allocateSequence(), generation: generation, streamID: streamID
        )
        let messageRequest = MessageRequest(missionID: missionID, request: request)
        inFlightMessageRequests[missionID] = messageRequest
        return messageRequest
    }

    // MARK: Complete

    mutating func completeSnapshot(
        _ request: Request,
        responseStreamID: String,
        generation: UInt64,
        streamID: String,
        snapshotHighWater: Int64 = .max,
        appliedCursor: Int64 = 0,
        appliedHighWater: Int64 = 0
    ) -> Verdict {
        guard inFlightSnapshot == request else { return .stale }
        inFlightSnapshot = nil
        guard request.generation == generation else { return .stale }
        if Self.streamChanged(
            responseStreamID: responseStreamID,
            expected: request.streamID,
            current: streamID
        ) {
            return .streamReset
        }
        // Same-generation but older than what the event stream has already
        // applied: never apply it and keep the refresh demand pending so the
        // caller can fetch a newer snapshot. The in-flight slot is cleared.
        if snapshotHighWater < appliedCursor || snapshotHighWater < appliedHighWater {
            return .stale
        }
        guard request.sequence >= lastAppliedSnapshotSequence else { return .stale }
        lastAppliedSnapshotSequence = request.sequence
        let clearsPending = request.sequence == latestSnapshotDemand
        if clearsPending {
            pendingSnapshot = false
        }
        return .apply(clearPending: clearsPending)
    }

    mutating func completeMessageRefresh(
        _ request: MessageRequest,
        responseStreamID: String,
        generation: UInt64,
        streamID: String
    ) -> Verdict {
        let missionID = request.missionID
        guard inFlightMessageRequests[missionID] == request else { return .stale }
        inFlightMessageRequests.removeValue(forKey: missionID)
        guard request.request.generation == generation else { return .stale }
        if Self.streamChanged(
            responseStreamID: responseStreamID,
            expected: request.request.streamID,
            current: streamID
        ) {
            return .streamReset
        }
        guard request.request.sequence >= (lastAppliedMessageSequence[missionID] ?? 0) else {
            return .stale
        }
        lastAppliedMessageSequence[missionID] = request.request.sequence
        let clearsPending = request.request.sequence == latestMessageDemand[missionID]
        if clearsPending {
            pendingMessageMissionIDs.remove(missionID)
        }
        return .apply(clearPending: clearsPending)
    }

    // MARK: Fail

    /// Clears the in-flight slot without touching pending or the applied
    /// sequence. A cancelled/failed read stays pending for the retry loop.
    mutating func failSnapshot(_ request: Request) {
        guard inFlightSnapshot == request else { return }
        inFlightSnapshot = nil
    }

    mutating func failMessageRefresh(_ request: MessageRequest) {
        guard inFlightMessageRequests[request.missionID] == request else { return }
        inFlightMessageRequests.removeValue(forKey: request.missionID)
    }

    // MARK: Reset

    /// Clears pending / in-flight / applied / demand state while keeping the
    /// monotonic sequence counter moving forward, so old responses stay stale.
    mutating func reset() {
        pendingSnapshot = false
        pendingMessageMissionIDs.removeAll()
        inFlightSnapshot = nil
        inFlightMessageRequests.removeAll()
        lastAppliedSnapshotSequence = 0
        lastAppliedMessageSequence.removeAll()
        latestSnapshotDemand = 0
        latestMessageDemand.removeAll()
    }

    private mutating func allocateSequence() -> UInt64 {
        nextSequence &+= 1
        return nextSequence
    }

    private static func streamChanged(
        responseStreamID: String, expected: String, current: String
    ) -> Bool {
        if !current.isEmpty, responseStreamID != current { return true }
        if !expected.isEmpty, responseStreamID != expected { return true }
        return false
    }
}
