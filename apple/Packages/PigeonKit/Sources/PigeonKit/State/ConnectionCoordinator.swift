import Foundation

/// Owns the hot-path decision for connection state and `lastSyncedAt`.
///
/// WebSocket heartbeats repeat the same stream/high-water state many times a
/// minute, so the store feeds every frame through this coordinator and only
/// applies what the returned `Update` actually asks for. An unchanged heartbeat
/// on an already-online connection returns an empty update, which means zero
/// `@Published` writes on the hot path. A frame that advanced the reducer state
/// (new events, a moved high-water mark or cursor) still refreshes the sync
/// timestamp so the UI stays honest.
struct ConnectionCoordinator: Equatable {
    /// The exact connection/timestamp changes a hot path should apply. `nil`
    /// fields mean "leave the current value untouched".
    struct Update: Equatable, Sendable {
        var connectionState: PigeonConnectionState?
        var lastSyncedAt: Date?
        var clearsLastError: Bool

        init(
            connectionState: PigeonConnectionState? = nil,
            lastSyncedAt: Date? = nil,
            clearsLastError: Bool = false
        ) {
            self.connectionState = connectionState
            self.lastSyncedAt = lastSyncedAt
            self.clearsLastError = clearsLastError
        }

        static let none = Update()

        var isEmpty: Bool {
            connectionState == nil && lastSyncedAt == nil && !clearsLastError
        }
    }

    /// Minimum interval used for throttled (`force == false`) timestamps.
    let minimumTimestampInterval: TimeInterval
    private var lastEmittedTimestamp: Date?

    init(minimumTimestampInterval: TimeInterval = 1.0) {
        self.minimumTimestampInterval = minimumTimestampInterval
    }

    /// `.hello`: always clears the last error, flips the light to `.online`
    /// only when it is not already online, and never moves `lastSyncedAt`
    /// (the hello handshake is not a sync).
    mutating func noteHello(current: PigeonConnectionState, now: Date) -> Update {
        Update(
            connectionState: current == .online ? nil : .online,
            lastSyncedAt: nil,
            clearsLastError: true
        )
    }

    /// `.events` / `.heartbeat`.
    ///
    /// - On an online connection with `stateAdvanced == false`, nothing is
    ///   emitted: an unchanged heartbeat must not publish connection state or a
    ///   timestamp.
    /// - On an online connection with `stateAdvanced == true`, a timestamp is
    ///   always emitted so a changed high-water mark, cursor or event batch
    ///   refreshes the sync light.
    /// - When the connection is not online, the frame itself proves the socket
    ///   is alive: transition to `.online` and emit one timestamp.
    mutating func noteOnlineActivity(
        current: PigeonConnectionState, now: Date, stateAdvanced: Bool
    ) -> Update {
        var update = Update()
        if current != .online {
            update.connectionState = .online
            update.lastSyncedAt = now
            lastEmittedTimestamp = now
            return update
        }
        guard stateAdvanced else { return update }
        update.lastSyncedAt = now
        lastEmittedTimestamp = now
        return update
    }

    /// Explicit command receipt / bootstrap / authoritative-sync path.
    /// `force` always refreshes the timestamp; otherwise it is throttled by
    /// `minimumTimestampInterval`.
    mutating func noteSynced(
        current: PigeonConnectionState, now: Date, force: Bool
    ) -> Update {
        _ = current
        var update = Update()
        if force || shouldEmit(now: now) {
            update.lastSyncedAt = now
            lastEmittedTimestamp = now
        }
        return update
    }

    /// Connection transitions outside the WS hot path (restore/pair/offline).
    /// Emits `next` only when it actually differs from `current`.
    mutating func noteConnection(
        current: PigeonConnectionState, next: PigeonConnectionState
    ) -> Update {
        guard current != next else { return Update() }
        return Update(connectionState: next)
    }

    /// Clears the throttle bookkeeping on pair/unpair/revoke/stream reset so
    /// the next timestamp emits regardless of the previous one.
    mutating func reset() {
        lastEmittedTimestamp = nil
    }

    private func shouldEmit(now: Date) -> Bool {
        guard let lastEmittedTimestamp else { return true }
        return now.timeIntervalSince(lastEmittedTimestamp) >= minimumTimestampInterval
    }
}
