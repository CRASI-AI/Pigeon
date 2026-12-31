import XCTest
@testable import PigeonKit

final class EngineRegistryTests: XCTestCase {
    private let agyDefaults = ["none", "low", "medium", "high", "xhigh", "max"]

    private let frozenSpecs: [EngineSpec] = [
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

    // MARK: - Frozen matrix

    func testEngineMatrixMatchesFrozenContract() {
        XCTAssertEqual(EngineRegistry.all.count, 4)
        XCTAssertEqual(EngineRegistry.all, frozenSpecs)
        XCTAssertEqual(
            EngineRegistry.all.map(\.id),
            ["agy", "codex", "dsh", "mcode"]
        )
        XCTAssertEqual(
            EngineRegistry.all.map(\.displayName),
            ["Antigravity", "Codex", "DSF", "MiniMax"]
        )
        XCTAssertEqual(
            EngineRegistry.all.map(\.toolName),
            ["Antigravity CLI", "Codex CLI", "DSF (dsh)", "MiniMax (mcode)"]
        )
        XCTAssertEqual(
            EngineRegistry.all.map(\.aliases),
            [
                ["antigravity"],
                [],
                ["dsf", "deepseek", "deepseek-flash"],
                ["m4", "minimax", "minimax-code"],
            ]
        )
        for spec in EngineRegistry.all {
            XCTAssertEqual(spec.hintKeys, [spec.id] + spec.aliases)
            XCTAssertTrue(spec.canExecute)
            XCTAssertTrue(spec.canQuota)
            XCTAssertTrue(spec.canTelemetry)
            XCTAssertTrue(spec.canDiscover)
            XCTAssertTrue(spec.canObserve)
            XCTAssertTrue(spec.supportsImages)
            XCTAssertTrue(spec.supportsResume)
            XCTAssertTrue(spec.supportsStreamJSON)
        }
        XCTAssertFalse(EngineRegistry.all[2].supportsModel)
        XCTAssertFalse(EngineRegistry.all[2].supportsEffort)
        XCTAssertFalse(EngineRegistry.all[3].supportsAddDir)
        XCTAssertEqual(
            EngineRegistry.all.filter { spec in spec.supportsAddDir }.map(\.id),
            ["agy", "codex", "dsh"]
        )
    }

    // MARK: - Aliases and normalization

    func testEveryCanonicalIDAliasAndHintKeyResolves() {
        let expectedKeys: [String: [String]] = [
            "agy": ["agy", "antigravity"],
            "codex": ["codex"],
            "dsh": ["dsh", "dsf", "deepseek", "deepseek-flash"],
            "mcode": ["mcode", "m4", "minimax", "minimax-code"],
        ]
        for spec in EngineRegistry.all {
            for key in expectedKeys[spec.id] ?? [] {
                XCTAssertEqual(EngineRegistry.normalize(key), spec.id)
                XCTAssertEqual(EngineRegistry.lookup(key), spec)
                XCTAssertTrue(EngineRegistry.isKnown(key), "expected known: \(key)")
                XCTAssertTrue(
                    EngineRegistry.isExecutionReady(key),
                    "expected ready: \(key)"
                )
            }
            for hintKey in spec.hintKeys {
                XCTAssertEqual(EngineRegistry.lookup(hintKey)?.id, spec.id)
            }
        }
        XCTAssertNil(EngineRegistry.lookup("mystery"))
    }

    func testNormalizationTrimsCaseAndWhitespace() {
        let cases: [(String, String)] = [
            (" AGY ", "agy"),
            ("Antigravity", "agy"),
            ("\tANTIGRAVITY\n", "agy"),
            ("CoDeX", "codex"),
            ("  DsF  ", "dsh"),
            ("DEEPSEEK", "dsh"),
            (" DeepSeek-Flash ", "dsh"),
            ("DSH", "dsh"),
            ("M4", "mcode"),
            (" MiniMax ", "mcode"),
            ("MINIMAX-CODE", "mcode"),
        ]
        for (raw, expected) in cases {
            XCTAssertEqual(EngineRegistry.normalize(raw), expected, "normalize(\(raw))")
            XCTAssertEqual(EngineRegistry.lookup(raw)?.id, expected, "lookup(\(raw))")
            XCTAssertTrue(EngineRegistry.isKnown(raw), "isKnown(\(raw))")
            XCTAssertTrue(
                EngineRegistry.isExecutionReady(raw),
                "isExecutionReady(\(raw))"
            )
        }
        XCTAssertEqual(EngineRegistry.normalize("  Mystery  "), "mystery")
        XCTAssertEqual(EngineRegistry.normalize(""), "")
        XCTAssertEqual(EngineRegistry.normalize("   "), "")
        XCTAssertEqual(EngineRegistry.normalize(nil), "")
    }

    func testUnknownEnginesFailSafe() {
        let unknown: [String?] = [nil, "", "   ", "mystery", "unknown-provider"]
        for raw in unknown {
            XCTAssertNil(EngineRegistry.lookup(raw), "lookup(\(raw ?? "nil"))")
            XCTAssertFalse(EngineRegistry.isKnown(raw), "isKnown(\(raw ?? "nil"))")
            XCTAssertFalse(
                EngineRegistry.isExecutionReady(raw),
                "isExecutionReady(\(raw ?? "nil"))"
            )
            XCTAssertFalse(
                ComposerRouting.isExecutionEngineReady(raw),
                "ComposerRouting.isExecutionEngineReady(\(raw ?? "nil"))"
            )
            XCTAssertFalse(
                isExecutionEngineReady(raw),
                "isExecutionEngineReady(\(raw ?? "nil"))"
            )
        }
        XCTAssertEqual(EngineRegistry.normalize("  Mystery  "), "mystery")

        // Display fallbacks keep unknown values honest and trim only.
        XCTAssertEqual(
            HumanPresentation.quotaProviderDisplayName(" custom-provider "),
            "custom-provider"
        )
        XCTAssertEqual(HumanPresentation.quotaProviderDisplayName("mystery"), "mystery")
        XCTAssertEqual(HumanPresentation.quotaProviderDisplayName(""), "未知引擎")
        XCTAssertEqual(HumanPresentation.quotaProviderDisplayName("   "), "未知引擎")
        XCTAssertEqual(
            DiscoveredProject.providerLabel("unknown-provider"),
            "unknown-provider"
        )
        XCTAssertEqual(DiscoveredProject.providerLabel("  Custom  "), "  Custom  ")

        // Tool fallbacks: unknown engines re-use their display name.
        XCTAssertEqual(bindEngineToolName(nil), "未绑定引擎")
        XCTAssertEqual(bindEngineToolName(""), "未绑定引擎")
        XCTAssertEqual(bindEngineToolName("   "), "未绑定引擎")
        XCTAssertEqual(bindEngineToolName("mystery"), "mystery")
        XCTAssertEqual(bindEngineToolName("  Custom  "), "Custom")

        // Role fallbacks: unknown engines stay custom, normalized like before.
        XCTAssertEqual(roleEngineLabel(nil), "不绑定引擎")
        XCTAssertEqual(roleEngineLabel(""), "不绑定引擎")
        XCTAssertEqual(roleEngineLabel("   "), "不绑定引擎")
        XCTAssertEqual(roleEngineLabel("mystery"), "mystery（自定义引擎）")
        XCTAssertEqual(roleEngineLabel("  Custom  "), "custom（自定义引擎）")
    }

    func testKnownPresentationAndBindToolNamesUseRegistry() {
        XCTAssertEqual(HumanPresentation.quotaProviderDisplayName("agy"), "Antigravity")
        XCTAssertEqual(HumanPresentation.quotaProviderDisplayName("antigravity"), "Antigravity")
        XCTAssertEqual(HumanPresentation.quotaProviderDisplayName("codex"), "Codex")
        XCTAssertEqual(HumanPresentation.quotaProviderDisplayName("dsh"), "DSF")
        XCTAssertEqual(HumanPresentation.quotaProviderDisplayName("dsf"), "DSF")
        XCTAssertEqual(HumanPresentation.quotaProviderDisplayName("deepseek"), "DSF")
        XCTAssertEqual(HumanPresentation.quotaProviderDisplayName("deepseek-flash"), "DSF")
        XCTAssertEqual(HumanPresentation.quotaProviderDisplayName("mcode"), "MiniMax")
        XCTAssertEqual(HumanPresentation.quotaProviderDisplayName("m4"), "MiniMax")
        XCTAssertEqual(HumanPresentation.quotaProviderDisplayName("minimax"), "MiniMax")
        XCTAssertEqual(HumanPresentation.quotaProviderDisplayName("minimax-code"), "MiniMax")

        XCTAssertEqual(DiscoveredProject.providerLabel("m4"), "MiniMax")
        XCTAssertEqual(DiscoveredProject.providerLabel("dsf"), "DSF")
        XCTAssertEqual(DiscoveredProject.providerLabel("antigravity"), "Antigravity")
        XCTAssertEqual(
            DiscoveredProject.providerLabel(" MCode "),
            "MiniMax"
        )

        XCTAssertEqual(canonicalBindEngine("agy"), "agy")
        XCTAssertEqual(canonicalBindEngine("antigravity"), "agy")
        XCTAssertEqual(canonicalBindEngine("dsf"), "dsh")
        XCTAssertEqual(canonicalBindEngine("  DSF  "), "dsh")
        XCTAssertEqual(canonicalBindEngine("m4"), "mcode")
        XCTAssertEqual(canonicalBindEngine(" MiniMax-Code "), "mcode")
        XCTAssertEqual(canonicalBindEngine("mystery"), "mystery")
        XCTAssertEqual(canonicalBindEngine(nil), "")

        XCTAssertEqual(bindEngineToolName("agy"), "Antigravity CLI")
        XCTAssertEqual(bindEngineToolName("antigravity"), "Antigravity CLI")
        XCTAssertEqual(bindEngineToolName("codex"), "Codex CLI")
        XCTAssertEqual(bindEngineToolName("dsh"), "DSF (dsh)")
        XCTAssertEqual(bindEngineToolName("dsf"), "DSF (dsh)")
        XCTAssertEqual(bindEngineToolName("mcode"), "MiniMax (mcode)")
        XCTAssertEqual(bindEngineToolName("m4"), "MiniMax (mcode)")

        XCTAssertEqual(roleEngineLabel("agy"), "Antigravity")
        XCTAssertEqual(roleEngineLabel("antigravity"), "Antigravity")
        XCTAssertEqual(roleEngineLabel("dsh"), "DSF")
        XCTAssertEqual(roleEngineLabel("dsf"), "DSF")
        XCTAssertEqual(roleEngineLabel("mcode"), "MiniMax")
        XCTAssertEqual(roleEngineLabel("m4"), "MiniMax")
    }

    // MARK: - Role options and readiness

    func testRoleOptionsUseCanonicalValuesAndDisplayLabels() {
        XCTAssertEqual(
            EngineRegistry.roleOptions,
            [
                RoleEngineOption(value: "agy", label: "Antigravity"),
                RoleEngineOption(value: "codex", label: "Codex"),
                RoleEngineOption(value: "dsh", label: "DSF"),
                RoleEngineOption(value: "mcode", label: "MiniMax"),
                RoleEngineOption(value: "", label: "不绑定引擎"),
            ]
        )
        XCTAssertEqual(
            EngineRegistry.roleOptions.map(\.id),
            ["agy", "codex", "dsh", "mcode", ""]
        )
        XCTAssertEqual(
            EngineRegistry.roleOptions.map(\.value),
            ["agy", "codex", "dsh", "mcode", ""]
        )
        for option in EngineRegistry.roleOptions where !option.value.isEmpty {
            XCTAssertEqual(EngineRegistry.lookup(option.value)?.displayName, option.label)
        }
    }

    func testExecutionReadinessCoversCanonicalIDsAndEveryAlias() {
        let ready: [String] = [
            "agy", "antigravity",
            "codex",
            "dsh", "dsf", "deepseek", "deepseek-flash",
            "mcode", "m4", "minimax", "minimax-code",
            " AGY ", "Antigravity", "DSF", "DeepSeek", "DeepSeek-Flash",
            "M4", "MiniMax", "MiniMax-Code",
        ]
        for provider in ready {
            XCTAssertTrue(
                EngineRegistry.isExecutionReady(provider),
                "expected registry-ready engine for \(provider)"
            )
            XCTAssertTrue(
                ComposerRouting.isExecutionEngineReady(provider),
                "expected routing-ready engine for \(provider)"
            )
            XCTAssertTrue(
                isExecutionEngineReady(provider),
                "expected file-level ready engine for \(provider)"
            )
        }
        let unavailable: [String?] = [nil, "", "   ", "mystery", "unknown"]
        for provider in unavailable {
            XCTAssertFalse(
                EngineRegistry.isExecutionReady(provider),
                "expected unavailable engine for \(provider ?? "nil")"
            )
            XCTAssertFalse(
                ComposerRouting.isExecutionEngineReady(provider),
                "expected unavailable engine for \(provider ?? "nil")"
            )
        }
    }

    // MARK: - Reasoning-effort resolution

    func testEffortOptionsImplementsAgyOmittedEffortsSemantics() {
        let omitted = EngineModelOption(
            id: "independent", displayName: "Independent",
            defaultEffort: nil, efforts: nil
        )
        for provider in ["agy", "antigravity", " AGY ", "Antigravity"] {
            XCTAssertEqual(
                EngineRegistry.effortOptions(
                    provider: provider, model: omitted, defaultEfforts: agyDefaults
                ),
                [],
                "agy omitempty case must suppress engine defaults for \(provider)"
            )
            XCTAssertEqual(
                EngineRegistry.effortOptions(
                    provider: provider, model: omitted, defaultEfforts: nil
                ),
                []
            )
            XCTAssertEqual(
                EngineRegistry.effortOptions(
                    provider: provider, model: omitted, defaultEfforts: []
                ),
                []
            )
        }

        let explicitEmpty = EngineModelOption(
            id: "independent", displayName: "Independent",
            defaultEffort: nil, efforts: []
        )
        for provider in ["agy", "antigravity", "codex", "mcode", "m4", "dsf"] {
            XCTAssertEqual(
                EngineRegistry.effortOptions(
                    provider: provider, model: explicitEmpty, defaultEfforts: agyDefaults
                ),
                [],
                "explicit empty efforts stays empty for \(provider)"
            )
        }

        let omittedGeneric = EngineModelOption(
            id: "generic", displayName: "Generic",
            defaultEffort: nil, efforts: nil
        )
        for provider in ["codex", "dsh", "mcode", "m4", "minimax", "dsf"] {
            XCTAssertEqual(
                EngineRegistry.effortOptions(
                    provider: provider, model: omittedGeneric,
                    defaultEfforts: ["low", "medium", "high"]
                ),
                ["low", "medium", "high"],
                "other engines fall back to engine defaults for \(provider)"
            )
        }
        XCTAssertEqual(
            EngineRegistry.effortOptions(
                provider: "codex", model: omittedGeneric, defaultEfforts: nil
            ),
            []
        )

        let agyWithDefaultEffort = EngineModelOption(
            id: "listed", displayName: "Listed",
            defaultEffort: "high", efforts: nil
        )
        XCTAssertEqual(
            EngineRegistry.effortOptions(
                provider: "agy", model: agyWithDefaultEffort,
                defaultEfforts: agyDefaults
            ),
            agyDefaults,
            "an agy model with a default effort keeps engine defaults"
        )

        let explicit = EngineModelOption(
            id: "listed", displayName: "Listed",
            defaultEffort: "medium", efforts: ["low", "medium", "high"]
        )
        XCTAssertEqual(
            EngineRegistry.effortOptions(
                provider: "agy", model: explicit, defaultEfforts: agyDefaults
            ),
            ["low", "medium", "high"]
        )

        XCTAssertEqual(
            EngineRegistry.effortOptions(
                provider: "agy", model: nil, defaultEfforts: agyDefaults
            ),
            agyDefaults
        )
        XCTAssertEqual(
            EngineRegistry.effortOptions(
                provider: "codex", model: nil, defaultEfforts: nil
            ),
            []
        )
        XCTAssertEqual(
            EngineRegistry.effortOptions(
                provider: "codex", model: nil, defaultEfforts: ["low"]
            ),
            ["low"]
        )
    }

    func testCatalogEntryEffortAvailabilityForAgyAliasesAndNegatives() {
        let engineDefaults = agyDefaults
        let models = [
            EngineModelOption(
                id: "independent", displayName: "Independent",
                defaultEffort: nil, efforts: nil
            ),
            EngineModelOption(
                id: "explicit-empty", displayName: "Explicit Empty",
                defaultEffort: nil, efforts: []
            ),
            EngineModelOption(
                id: "listed", displayName: "Listed",
                defaultEffort: "high", efforts: ["low", "high"]
            ),
        ]
        for provider in ["agy", "antigravity", " AGY "] {
            let entry = EngineCatalogEntry(
                provider: provider, supportsModel: true, supportsEffort: true,
                supportsImages: true, defaultEfforts: engineDefaults,
                models: models, note: nil
            )
            let omitted = entry.effortAvailability(selectedModelID: "independent")
            XCTAssertEqual(omitted.options, [], "provider \(provider)")
            XCTAssertEqual(
                omitted.readOnlyHint, "所选模型不提供单独推理程度",
                "provider \(provider)"
            )
            XCTAssertFalse(omitted.canChoose)

            let explicitEmpty = entry.effortAvailability(
                selectedModelID: "explicit-empty"
            )
            XCTAssertEqual(explicitEmpty.options, [], "provider \(provider)")
            XCTAssertEqual(
                explicitEmpty.readOnlyHint, "所选模型不提供单独推理程度",
                "provider \(provider)"
            )

            let listed = entry.effortAvailability(selectedModelID: "listed")
            XCTAssertEqual(listed.options, ["low", "high"], "provider \(provider)")
            XCTAssertNil(listed.readOnlyHint)

            let engineDefault = entry.effortAvailability(selectedModelID: nil)
            XCTAssertEqual(engineDefault.options, engineDefaults)
            XCTAssertNil(engineDefault.readOnlyHint)

            let missingModel = entry.effortAvailability(selectedModelID: "missing")
            XCTAssertEqual(missingModel.options, engineDefaults)
            XCTAssertNil(missingModel.readOnlyHint)
        }

        // A model with a default effort but omitted `efforts` is not the
        // agy omitempty case, so engine defaults remain available.
        let agyListedWithoutEfforts = EngineCatalogEntry(
            provider: "agy", supportsModel: true, supportsEffort: true,
            supportsImages: true, defaultEfforts: ["low", "high"],
            models: [
                EngineModelOption(
                    id: "listed", displayName: "Listed",
                    defaultEffort: "high", efforts: nil
                )
            ], note: nil
        )
        let fallback = agyListedWithoutEfforts.effortAvailability(
            selectedModelID: "listed"
        )
        XCTAssertEqual(fallback.options, ["low", "high"])
        XCTAssertNil(fallback.readOnlyHint)

        // Other providers keep engine defaults when a model omits efforts.
        for provider in ["codex", "mcode", "m4", "DeepSeek"] {
            let entry = EngineCatalogEntry(
                provider: provider, supportsModel: true, supportsEffort: true,
                supportsImages: true, defaultEfforts: ["low", "medium"],
                models: [
                    EngineModelOption(
                        id: "generic", displayName: "Generic",
                        defaultEffort: nil, efforts: nil
                    )
                ], note: nil
            )
            let availability = entry.effortAvailability(selectedModelID: "generic")
            XCTAssertEqual(
                availability.options, ["low", "medium"],
                "engine defaults for \(provider)"
            )
            XCTAssertNil(availability.readOnlyHint)
        }

        // An explicit empty list is the model's restriction for every engine.
        for provider in ["codex", "m4"] {
            let entry = EngineCatalogEntry(
                provider: provider, supportsModel: true, supportsEffort: true,
                supportsImages: true, defaultEfforts: ["low", "high"],
                models: [
                    EngineModelOption(
                        id: "explicit-empty", displayName: "Explicit Empty",
                        defaultEffort: nil, efforts: []
                    )
                ], note: nil
            )
            let availability = entry.effortAvailability(
                selectedModelID: "explicit-empty"
            )
            XCTAssertEqual(availability.options, [])
            XCTAssertEqual(
                availability.readOnlyHint, "所选模型不提供单独推理程度"
            )
        }

        // The model-level hint wins even when the engine has no defaults.
        let agyNoDefaults = EngineCatalogEntry(
            provider: "antigravity", supportsModel: true, supportsEffort: true,
            supportsImages: true, defaultEfforts: [],
            models: [
                EngineModelOption(
                    id: "independent", displayName: "Independent",
                    defaultEffort: nil, efforts: nil
                )
            ], note: nil
        )
        let agyNoDefaultsAvailability = agyNoDefaults.effortAvailability(
            selectedModelID: "independent"
        )
        XCTAssertEqual(agyNoDefaultsAvailability.options, [])
        XCTAssertEqual(
            agyNoDefaultsAvailability.readOnlyHint, "所选模型不提供单独推理程度"
        )

        let codexNoDefaults = EngineCatalogEntry(
            provider: "codex", supportsModel: true, supportsEffort: true,
            supportsImages: true, defaultEfforts: [],
            models: [
                EngineModelOption(
                    id: "generic", displayName: "Generic",
                    defaultEffort: nil, efforts: nil
                )
            ], note: nil
        )
        let codexNoDefaultsAvailability = codexNoDefaults.effortAvailability(
            selectedModelID: "generic"
        )
        XCTAssertEqual(codexNoDefaultsAvailability.options, [])
        XCTAssertEqual(
            codexNoDefaultsAvailability.readOnlyHint, "当前引擎沿用默认推理配置"
        )
    }

    func testCatalogEntryEffortAvailabilityForUnsupportedEngine() {
        for provider in ["dsh", "dsf", "deepseek", "deepseek-flash"] {
            let entry = EngineCatalogEntry(
                provider: provider, supportsModel: false, supportsEffort: false,
                supportsImages: true, defaultEfforts: ["low", "high"],
                models: [
                    EngineModelOption(
                        id: "ignored", displayName: "Ignored",
                        defaultEffort: "high", efforts: ["low", "high"]
                    )
                ], note: nil
            )
            let availability = entry.effortAvailability(selectedModelID: "ignored")
            XCTAssertEqual(availability.options, [], "provider \(provider)")
            XCTAssertEqual(
                availability.readOnlyHint, "当前引擎沿用默认推理配置",
                "provider \(provider)"
            )
            XCTAssertFalse(availability.canChoose)
            let engineDefault = entry.effortAvailability(selectedModelID: nil)
            XCTAssertEqual(engineDefault.options, [])
            XCTAssertEqual(
                engineDefault.readOnlyHint, "当前引擎沿用默认推理配置"
            )
        }
    }

    func testEffortResolutionReturnsStructuredOutcomes() {
        let omitted = EngineModelOption(
            id: "independent", displayName: "Independent",
            defaultEffort: nil, efforts: nil
        )
        let explicitEmpty = EngineModelOption(
            id: "empty", displayName: "Empty", defaultEffort: nil, efforts: []
        )
        let explicit = EngineModelOption(
            id: "listed", displayName: "Listed",
            defaultEffort: "medium", efforts: ["low", "medium", "high"]
        )
        let agyListed = EngineModelOption(
            id: "listed", displayName: "Listed", defaultEffort: "high", efforts: nil
        )
        let generic = EngineModelOption(
            id: "generic", displayName: "Generic", defaultEffort: nil, efforts: nil
        )

        // Explicit model efforts always win, empty means the model has no
        // separate effort control, and other engines keep the engine defaults.
        XCTAssertEqual(
            EngineRegistry.effortResolution(
                provider: "agy", model: explicit, defaultEfforts: ["low", "high"]
            ),
            .options(["low", "medium", "high"])
        )
        for provider in ["agy", "codex", "mcode", "m4"] {
            XCTAssertEqual(
                EngineRegistry.effortResolution(
                    provider: provider, model: explicitEmpty, defaultEfforts: ["low", "high"]
                ),
                .modelDoesNotSupportEffort,
                "provider \(provider)"
            )
        }

        // The agy omitempty case: omitted efforts + omitted default effort
        // means the model offers no separate reasoning choices.
        for provider in ["agy", "antigravity", " AGY ", "Antigravity"] {
            XCTAssertEqual(
                EngineRegistry.effortResolution(
                    provider: provider, model: omitted, defaultEfforts: ["low", "high"]
                ),
                .modelDoesNotSupportEffort,
                "provider \(provider)"
            )
            XCTAssertEqual(
                EngineRegistry.effortResolution(
                    provider: provider, model: omitted, defaultEfforts: nil
                ),
                .modelDoesNotSupportEffort,
                "provider \(provider)"
            )
        }
        XCTAssertEqual(
            EngineRegistry.effortResolution(
                provider: "agy", model: agyListed, defaultEfforts: ["low", "high"]
            ),
            .options(["low", "high"]),
            "an agy model with a default effort keeps engine defaults"
        )

        // Other providers fall back to engine defaults, or explicitly report
        // that the engine default is in effect when none are advertised.
        for provider in ["codex", "dsh", "mcode", "m4", "minimax", "dsf"] {
            XCTAssertEqual(
                EngineRegistry.effortResolution(
                    provider: provider, model: generic, defaultEfforts: ["low", "high"]
                ),
                .options(["low", "high"]),
                "provider \(provider)"
            )
            XCTAssertEqual(
                EngineRegistry.effortResolution(
                    provider: provider, model: generic, defaultEfforts: nil
                ),
                .useEngineDefault,
                "provider \(provider)"
            )
            XCTAssertEqual(
                EngineRegistry.effortResolution(
                    provider: provider, model: generic, defaultEfforts: []
                ),
                .useEngineDefault,
                "provider \(provider)"
            )
        }

        // No selected model: engine defaults when present, otherwise the
        // engine default is in effect.
        XCTAssertEqual(
            EngineRegistry.effortResolution(
                provider: "codex", model: nil, defaultEfforts: ["low"]
            ),
            .options(["low"])
        )
        XCTAssertEqual(
            EngineRegistry.effortResolution(
                provider: "codex", model: nil, defaultEfforts: nil
            ),
            .useEngineDefault
        )
        XCTAssertEqual(
            EngineRegistry.effortResolution(
                provider: "agy", model: nil, defaultEfforts: []
            ),
            .useEngineDefault
        )
    }
}
