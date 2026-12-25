import Foundation

// Server -> client frames from internal/api/ws.go. The server only sends
// hello, events and heartbeat; unknown types are decoded as .unknown so a
// forward-compatible server frame cannot crash the client.

public struct WSHelloFrame: Codable, Equatable, Sendable {
    public let type: String
    public let v: String?
    public let streamID: String
    public let after: Int64
    public let highWater: Int64

    enum CodingKeys: String, CodingKey {
        case type, v
        case streamID = "stream_id"
        case after
        case highWater = "high_water"
    }
}

public struct WSEventsFrame: Codable, Equatable, Sendable {
    public let type: String
    public let v: String?
    public let streamID: String
    public let after: Int64?
    public let highWater: Int64
    public let events: [EventView]

    enum CodingKeys: String, CodingKey {
        case type, v
        case streamID = "stream_id"
        case after
        case highWater = "high_water"
        case events
    }
}

public struct WSHeartbeatFrame: Codable, Equatable, Sendable {
    public let type: String
    public let v: String?
    public let streamID: String?
    public let highWater: Int64
    public let at: String?

    enum CodingKeys: String, CodingKey {
        case type, v
        case streamID = "stream_id"
        case highWater = "high_water"
        case at
    }
}

public enum PigeonWSFrame: Equatable, Sendable {
    case hello(WSHelloFrame)
    case events(WSEventsFrame)
    case heartbeat(WSHeartbeatFrame)
    case unknown(type: String)

    public var streamID: String? {
        switch self {
        case .hello(let frame): return frame.streamID
        case .events(let frame): return frame.streamID
        case .heartbeat(let frame): return frame.streamID
        case .unknown: return nil
        }
    }

    public var typeName: String {
        switch self {
        case .hello(let frame): return frame.type
        case .events(let frame): return frame.type
        case .heartbeat(let frame): return frame.type
        case .unknown(let type): return type
        }
    }
}

extension PigeonWSFrame: Codable {
    private struct AnyFrame: Decodable {
        let type: String
        let v: String?
        let streamID: String?
        let after: Int64?
        let highWater: Int64?
        let events: [EventView]?
        let at: String?

        enum CodingKeys: String, CodingKey {
            case type, v
            case streamID = "stream_id"
            case after
            case highWater = "high_water"
            case events, at
        }
    }

    public init(from decoder: Decoder) throws {
        let raw = try AnyFrame(from: decoder)
        switch raw.type {
        case "hello":
            self = .hello(WSHelloFrame(
                type: raw.type, v: raw.v, streamID: raw.streamID ?? "",
                after: raw.after ?? 0, highWater: raw.highWater ?? 0
            ))
        case "events":
            self = .events(WSEventsFrame(
                type: raw.type, v: raw.v, streamID: raw.streamID ?? "",
                after: raw.after, highWater: raw.highWater ?? 0, events: raw.events ?? []
            ))
        case "heartbeat":
            self = .heartbeat(WSHeartbeatFrame(
                type: raw.type, v: raw.v, streamID: raw.streamID,
                highWater: raw.highWater ?? 0, at: raw.at
            ))
        default:
            self = .unknown(type: raw.type)
        }
    }

    public func encode(to encoder: Encoder) throws {
        switch self {
        case .hello(let frame): try frame.encode(to: encoder)
        case .events(let frame): try frame.encode(to: encoder)
        case .heartbeat(let frame): try frame.encode(to: encoder)
        case .unknown(let type):
            var container = encoder.container(keyedBy: CodingKeys.self)
            try container.encode(type, forKey: .type)
        }
    }

    private enum CodingKeys: String, CodingKey {
        case type
    }
}
