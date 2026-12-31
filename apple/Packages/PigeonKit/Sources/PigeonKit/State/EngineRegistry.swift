import Foundation

/// Frozen metadata for one execution engine. Mirrors the Go `engine.Spec`
/// matrix field-for-field so catalog, routing, readiness and presentation all
/// read the same static table instead of maintaining local alias lists.
struct EngineSpec: Equatable, Sendable, Identifiable {
    let id: String
    let aliases: [String]
    let displayName: String
    let toolName: String
    let hintKeys: [String]
    let canExecute: Bool
    let canQuota: Bool
    let canTelemetry: Bool
    let canDiscover: Bool
    let canObserve: Bool
    let supportsModel: Bool
    let supportsEffort: Bool
    let supportsImages: Bool
    let supportsResume: Bool
    let supportsStreamJSON: Bool
    let supportsAddDir: Bool
}

/// One option shown in the role engine picker. Kept in the registry so the
/// canonical engine list and the "no engine" sentinel share one source.
struct RoleEngineOption: Identifiable, Equatable, Sendable {
    let value: String
    let label: String
    var id: String { value }
}

/// Single source of truth for engine identity, aliases, capability flags and
/// the reasoning-effort fallback rules. Engine order is deterministic:
/// `agy`, `codex`, `dsh`, `mcode`.
enum EngineRegistry {
    /// Structured reasoning-effort resolution. Callers can explain the exact
    /// outcome instead of reverse-engineering it from an empty option list.
    enum EffortResolution: Equatable, Sendable {
        /// The model or engine advertises concrete reasoning choices.
        case options([String])
        /// No choices are advertised; the engine default remains in effect.
        case useEngineDefault
        /// The selected model explicitly carries no separate effort control.
        case modelDoesNotSupportEffort
        /// The engine itself has no reasoning-effort capability.
        case unsupported
    }

    /// The four engines in frozen order. `EngineSpec` is a value type, so
    /// callers cannot mutate the shared registry.
    static let all: [EngineSpec] = [
        EngineSpec(
            id: "agy",
            aliases: ["antigravity"],
            displayName: "Antigravity",
            toolName: "Antigravity CLI",
            hintKeys: ["agy", "antigravity"],
            canExecute: true,
            canQuota: true,
            canTelemetry: true,
            canDiscover: true,
            canObserve: true,
            supportsModel: true,
            supportsEffort: true,
            supportsImages: true,
            supportsResume: true,
            supportsStreamJSON: true,
            supportsAddDir: true
        ),
        EngineSpec(
            id: "codex",
            aliases: [],
            displayName: "Codex",
            toolName: "Codex CLI",
            hintKeys: ["codex"],
            canExecute: true,
            canQuota: true,
            canTelemetry: true,
            canDiscover: true,
            canObserve: true,
            supportsModel: true,
            supportsEffort: true,
            supportsImages: true,
            supportsResume: true,
            supportsStreamJSON: true,
            supportsAddDir: true
        ),
        EngineSpec(
            id: "dsh",
            aliases: ["dsf", "deepseek", "deepseek-flash"],
            displayName: "DSF",
            toolName: "DSF (dsh)",
            hintKeys: ["dsh", "dsf", "deepseek", "deepseek-flash"],
            canExecute: true,
            canQuota: true,
            canTelemetry: true,
            canDiscover: true,
            canObserve: true,
            supportsModel: false,
            supportsEffort: false,
            supportsImages: true,
            supportsResume: true,
            supportsStreamJSON: true,
            supportsAddDir: true
        ),
        EngineSpec(
            id: "mcode",
            aliases: ["m4", "minimax", "minimax-code"],
            displayName: "MiniMax",
            toolName: "MiniMax (mcode)",
            hintKeys: ["mcode", "m4", "minimax", "minimax-code"],
            canExecute: true,
            canQuota: true,
            canTelemetry: true,
            canDiscover: true,
            canObserve: true,
            supportsModel: true,
            supportsEffort: true,
            supportsImages: true,
            supportsResume: true,
            supportsStreamJSON: true,
            supportsAddDir: false
        ),
    ]

    /// Canonical engine choices followed by the explicit "unbound" sentinel.
    static let roleOptions: [RoleEngineOption] =
        all.map { spec in
            RoleEngineOption(value: spec.id, label: spec.displayName)
        } + [RoleEngineOption(value: "", label: "不绑定引擎")]

    /// Lookup table for canonical IDs and every alias. `hintKeys` are the
    /// canonical + alias keys in frozen order; including `id`/`aliases` keeps
    /// lookup correct even if a hint list were ever trimmed independently.
    private static let byKey: [String: EngineSpec] = {
        var table: [String: EngineSpec] = [:]
        for spec in all {
            for key in [spec.id] + spec.aliases + spec.hintKeys {
                table[key] = spec
            }
        }
        return table
    }()

    /// Trim whitespace, lowercase, and resolve any known ID/alias to its
    /// canonical ID. Unknown values stay as the normalized raw string; empty
    /// input stays `""`.
    static func normalize(_ raw: String?) -> String {
        let value = (raw ?? "")
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased()
        guard !value.isEmpty else { return "" }
        return byKey[value]?.id ?? value
    }

    /// Resolve a canonical engine ID or any alias. Unknown or empty input
    /// returns `nil` so callers never treat an unregistered string as a
    /// capability-bearing engine.
    static func lookup(_ raw: String?) -> EngineSpec? {
        let value = (raw ?? "")
            .trimmingCharacters(in: .whitespacesAndNewlines)
            .lowercased()
        guard !value.isEmpty else { return nil }
        return byKey[value]
    }

    static func isKnown(_ raw: String?) -> Bool {
        lookup(raw) != nil
    }

    static func isExecutionReady(_ raw: String?) -> Bool {
        lookup(raw)?.canExecute ?? false
    }

    /// Resolve one engine/model combination into a structured effort outcome.
    ///
    /// This is the only place that encodes the Go `omitempty` quirk: an
    /// independent agy model carries an explicit empty `efforts` slice in Go,
    /// but its JSON tag drops the key on the wire (`efforts == nil`) and the
    /// empty default effort is dropped as well (`defaultEffort == nil`). Both
    /// the omitted and the explicit-empty forms mean "this model offers no
    /// separate reasoning choices", even when the engine advertises defaults.
    /// Aliases such as `antigravity` are canonicalized through `normalize`.
    static func effortResolution(
        provider: String,
        model: EngineModelOption?,
        defaultEfforts: [String]?
    ) -> EffortResolution {
        if let model {
            if let efforts = model.efforts {
                return efforts.isEmpty ? .modelDoesNotSupportEffort : .options(efforts)
            }
            if normalize(provider) == "agy", model.defaultEffort == nil {
                return .modelDoesNotSupportEffort
            }
        }
        let defaults = defaultEfforts ?? []
        return defaults.isEmpty ? .useEngineDefault : .options(defaults)
    }

    /// Resolve the reasoning-effort choices for one engine/model combination.
    /// `effortOptions` is the legacy list shape, delegated to
    /// `effortResolution` so both views can never disagree.
    static func effortOptions(
        provider: String,
        model: EngineModelOption?,
        defaultEfforts: [String]?
    ) -> [String] {
        switch effortResolution(
            provider: provider, model: model, defaultEfforts: defaultEfforts
        ) {
        case .options(let options):
            return options
        case .useEngineDefault, .modelDoesNotSupportEffort, .unsupported:
            return []
        }
    }
}

/// Convenience alias so callers can name the structured result without
/// reaching through the registry namespace.
typealias EffortResolution = EngineRegistry.EffortResolution
