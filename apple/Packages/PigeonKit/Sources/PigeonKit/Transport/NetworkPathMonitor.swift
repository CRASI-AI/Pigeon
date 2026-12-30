import Foundation
import Network

public struct NetworkPathSnapshot: Equatable, Sendable {
    public let isSatisfied: Bool
    public let signature: String

    public init(isSatisfied: Bool, signature: String) {
        self.isSatisfied = isSatisfied
        self.signature = signature
    }
}

public protocol NetworkPathMonitoring: AnyObject {
    func start(onChange: @escaping @Sendable (NetworkPathSnapshot) -> Void)
    func stop()
}

public final class SystemNetworkPathMonitor: NetworkPathMonitoring {
    private let lock = NSLock()
    private let queue = DispatchQueue(label: "pigeon.network-path.monitor")
    private var monitor: NWPathMonitor?
    private var onChange: (@Sendable (NetworkPathSnapshot) -> Void)?
    private var lastSnapshot: NetworkPathSnapshot?
    private var generation: UInt64 = 0

    public init() {}

    public func start(onChange: @escaping @Sendable (NetworkPathSnapshot) -> Void) {
        let nextMonitor = NWPathMonitor()
        lock.lock()
        let previous = monitor
        generation &+= 1
        let currentGeneration = generation
        monitor = nextMonitor
        self.onChange = onChange
        lastSnapshot = nil
        lock.unlock()
        previous?.cancel()

        nextMonitor.pathUpdateHandler = { [weak self] path in
            let snapshot = Self.snapshot(for: path)
            self?.deliver(snapshot, generation: currentGeneration)
        }
        nextMonitor.start(queue: queue)
    }

    public func stop() {
        lock.lock()
        let activeMonitor = monitor
        generation &+= 1
        monitor = nil
        onChange = nil
        lastSnapshot = nil
        lock.unlock()
        activeMonitor?.cancel()
    }

    private func deliver(_ snapshot: NetworkPathSnapshot, generation: UInt64) {
        lock.lock()
        guard generation == self.generation else {
            lock.unlock()
            return
        }
        guard snapshot != lastSnapshot else {
            lock.unlock()
            return
        }
        lastSnapshot = snapshot
        let callback = onChange
        lock.unlock()
        callback?(snapshot)
    }

    private static func snapshot(for path: NWPath) -> NetworkPathSnapshot {
        let interfaces = path.availableInterfaces
            .map { interface in
                "\(interface.name):\(interfaceTypeLabel(interface.type))"
            }
            .sorted()
            .joined(separator: ",")
        let signature = [
            "status=\(statusLabel(path.status))",
            "interfaces=\(interfaces)",
            "expensive=\(path.isExpensive)",
            "constrained=\(path.isConstrained)",
            "ipv4=\(path.supportsIPv4)",
            "ipv6=\(path.supportsIPv6)",
        ].joined(separator: ";")
        return NetworkPathSnapshot(
            isSatisfied: path.status == .satisfied,
            signature: signature
        )
    }

    private static func statusLabel(_ status: NWPath.Status) -> String {
        switch status {
        case .satisfied: return "satisfied"
        case .unsatisfied: return "unsatisfied"
        case .requiresConnection: return "requiresConnection"
        @unknown default: return "unknown"
        }
    }

    private static func interfaceTypeLabel(_ type: NWInterface.InterfaceType) -> String {
        switch type {
        case .wifi: return "wifi"
        case .cellular: return "cellular"
        case .wiredEthernet: return "wiredEthernet"
        case .loopback: return "loopback"
        case .other: return "other"
        @unknown default: return "unknown"
        }
    }
}
