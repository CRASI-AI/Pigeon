# Pigeon Phase 1a · Wave 3a — HANDOFF REPORT

> **结论：COMPLETED（本地）。** 群聊消息只读口、零第三方依赖的同源 `PigeonKit`、macOS + iOS
> Multiplatform Xcode 工程、Swift ↔ 真实 `pigeond serve` 跨语言闭环以及跨仓库脱敏/鉴权守卫
> 均已落地；`go vet` + `go test -race`、`swift test`（26 个测试）和 macOS / iOS Simulator
> 两次 `xcodebuild` 全部通过（exit 0）。
> 日期：2026-12-25（Asia/Shanghai）
> 工作目录：`~/Workspaces/Pigeon`（`develop` 分支；未切回 `main`，未执行 `git push`，未执行微信通知）

## 1. 交付标识

| 项目 | 值 |
|---|---|
| 任务开始时 HEAD（先决核对） | `8e275a09fd8316e10c9fa1de1060d16d96ce83d4`（短 `8e275a0`），`develop`，工作区干净 |
| Wave 2 基线 | `8e275a0`（`docs(wave2): add sanitized acceptance handoff report`） |
| **Wave 3a 实现 commit SHA** | `1f3253b5d098c4f515399e17bfa28d4e43ead682`（短 `1f3253b`） |
| 本回执 | `docs/evidence/wave3a/HANDOFF_REPORT.md`：由实现 commit 的 docs-only 后续提交收录（最终 HEAD 以 `git log -1` 为准） |
| 分支 | `develop`（未切回 `main`，未 `git push`） |
| 工具链 | macOS 27.3（BuildVersion 26C62）；Xcode 27.3（BuildVersion 27C47）；Swift 6.4.4（swiftlang-6.4.4.3.6 clang-2100.5.3.3，target arm64-apple-macosx27.3.0）；Go 1.27.5 darwin/arm64 |
| 变更规模 | 42 files changed, 6448 insertions(+), 4 deletions(-) |
| 白名单遵守 | 仅改 / 新增任务白名单文件；未触碰 `docs/phase0/`、`docs/architecture-baseline-v1.md`、`docs/evidence/wave1/`、`docs/evidence/wave2/`、`docs/templates/mcp-wiring.md`、`internal/mcp`、`internal/uds`、`internal/quota`、`internal/store`；未改 `go.mod`/`go.sum`；未新增第三方依赖 |

## 2. 验收命令完整原始输出

5 条命令均在 `~/Workspaces/Pigeon` 下、在 **Wave 3a 实现 commit `1f3253b`** 的干净工作区上
按任务原文执行；5 条退出码均为 `0`。输出为 stdout+stderr 合并的原始结果。

**脱敏处理说明（必需的最小替换，未删节任何测试/构建行）：**
xcodebuild 原始输出含本机用户名路径与一个宿主机设备标识；为满足仓库脱敏红线，仅做了
以下占位符替换后嵌入：`/Users/<用户名>/Workspaces/Pigeon` → `<REPO>`，其余
`/Users/<用户名>` → `<HOME>`，xcodebuild 目标选择列表里的设备 id → `<DEVICE-ID>`。
其余内容逐字保留；输出中未出现凭据。

### 2.1 `go vet ./... && go test -race -count=1 ./...`（exit 0）

`go vet ./...` 无输出（静默通过），随后 `go test` 原始输出：

```text
?   	pigeon/cmd/pigeond	[no test files]
ok  	pigeon/internal/api	3.434s
ok  	pigeon/internal/archguard	3.728s
ok  	pigeon/internal/core	3.380s
ok  	pigeon/internal/mcp	3.026s
ok  	pigeon/internal/protocol	1.334s
ok  	pigeon/internal/quota	1.391s
ok  	pigeon/internal/store	1.564s
ok  	pigeon/internal/uds	1.537s
?   	pigeon/internal/uds/client	[no test files]
```

### 2.2 `cd apple/Packages/PigeonKit && swift test`（exit 0）

```text
Building for debugging...
[1 / 1]
Build complete! (0.29秒)
Test Suite 'All tests' started at 2026-12-25 15:54:14.924.
Test Suite 'PigeonKitTests.xctest' started at 2026-12-25 15:54:14.924.
Test Suite 'PigeonIntegrationTests' started at 2026-12-25 15:54:14.924.
Test Case '-[PigeonKitTests.PigeonIntegrationTests testSwiftPigeonKitAgainstRealPigeondAcrossUDSAndHTTP]' started.
Test Case '-[PigeonKitTests.PigeonIntegrationTests testSwiftPigeonKitAgainstRealPigeondAcrossUDSAndHTTP]' passed (1.802 seconds).
Test Suite 'PigeonIntegrationTests' passed at 2026-12-25 15:54:16.727.
	 Executed 1 test, with 0 failures (0 unexpected) in 1.802 (1.803) seconds
Test Suite 'PigeonReducerTests' started at 2026-12-25 15:54:16.727.
Test Case '-[PigeonKitTests.PigeonReducerTests testClosedGateIsNeverDowngradedByOlderHistoryCardBody]' started.
Test Case '-[PigeonKitTests.PigeonReducerTests testClosedGateIsNeverDowngradedByOlderHistoryCardBody]' passed (0.002 seconds).
Test Case '-[PigeonKitTests.PigeonReducerTests testControlStoppedAndRearmedProjectionsUpdateControl]' started.
Test Case '-[PigeonKitTests.PigeonReducerTests testControlStoppedAndRearmedProjectionsUpdateControl]' passed (0.000 seconds).
Test Case '-[PigeonKitTests.PigeonReducerTests testEventsDedupBySeqAndApplyOutOfOrderBatchesInSeqOrder]' started.
Test Case '-[PigeonKitTests.PigeonReducerTests testEventsDedupBySeqAndApplyOutOfOrderBatchesInSeqOrder]' passed (0.002 seconds).
Test Case '-[PigeonKitTests.PigeonReducerTests testGateEventsUpdateAuthoritativeGateAndRequestHistoryRefresh]' started.
Test Case '-[PigeonKitTests.PigeonReducerTests testGateEventsUpdateAuthoritativeGateAndRequestHistoryRefresh]' passed (0.001 seconds).
Test Case '-[PigeonKitTests.PigeonReducerTests testRefreshingSnapshotOnSameStreamNeverMovesCursor]' started.
Test Case '-[PigeonKitTests.PigeonReducerTests testRefreshingSnapshotOnSameStreamNeverMovesCursor]' passed (0.001 seconds).
Test Case '-[PigeonKitTests.PigeonReducerTests testReportMessageEventRequestsAuthoritativeHistoryRefresh]' started.
Test Case '-[PigeonKitTests.PigeonReducerTests testReportMessageEventRequestsAuthoritativeHistoryRefresh]' passed (0.001 seconds).
Test Case '-[PigeonKitTests.PigeonReducerTests testServerReceiptsUpdateMissionRevGateAndControl]' started.
Test Case '-[PigeonKitTests.PigeonReducerTests testServerReceiptsUpdateMissionRevGateAndControl]' passed (0.000 seconds).
Test Case '-[PigeonKitTests.PigeonReducerTests testSnapshotHydrationSetsCursorAndHistoryNeverMovesIt]' started.
Test Case '-[PigeonKitTests.PigeonReducerTests testSnapshotHydrationSetsCursorAndHistoryNeverMovesIt]' passed (0.001 seconds).
Test Case '-[PigeonKitTests.PigeonReducerTests testStreamIDChangeDropsEverythingAndReportsReset]' started.
Test Case '-[PigeonKitTests.PigeonReducerTests testStreamIDChangeDropsEverythingAndReportsReset]' passed (0.002 seconds).
Test Suite 'PigeonReducerTests' passed at 2026-12-25 15:54:16.737.
	 Executed 9 tests, with 0 failures (0 unexpected) in 0.009 (0.010) seconds
Test Suite 'PigeonStoreTests' started at 2026-12-25 15:54:16.737.
Test Case '-[PigeonKitTests.PigeonStoreTests testKeychainStorePinsThisDeviceOnlyAccessibilityAndDisablesSync]' started.
Test Case '-[PigeonKitTests.PigeonStoreTests testKeychainStorePinsThisDeviceOnlyAccessibilityAndDisablesSync]' passed (0.000 seconds).
Test Case '-[PigeonKitTests.PigeonStoreTests testNormalizeBaseURLRejectsUnsupportedSchemes]' started.
Test Case '-[PigeonKitTests.PigeonStoreTests testNormalizeBaseURLRejectsUnsupportedSchemes]' passed (0.000 seconds).
Test Case '-[PigeonKitTests.PigeonStoreTests testOfflineShowsLastSyncAndHardBlocksEveryWrite]' started.
Test Case '-[PigeonKitTests.PigeonStoreTests testOfflineShowsLastSyncAndHardBlocksEveryWrite]' passed (0.028 seconds).
Test Case '-[PigeonKitTests.PigeonStoreTests testPairStoresTokenOnlyInTokenStoreAndHydratesInOrder]' started.
Test Case '-[PigeonKitTests.PigeonStoreTests testPairStoresTokenOnlyInTokenStoreAndHydratesInOrder]' passed (0.026 seconds).
Test Case '-[PigeonKitTests.PigeonStoreTests testUnauthorizedClearsTokenStateDisconnectsAndEntersRevoked]' started.
Test Case '-[PigeonKitTests.PigeonStoreTests testUnauthorizedClearsTokenStateDisconnectsAndEntersRevoked]' passed (0.026 seconds).
Test Case '-[PigeonKitTests.PigeonStoreTests testUnconfiguredQuotaPresentationIsHonest]' started.
Test Case '-[PigeonKitTests.PigeonStoreTests testUnconfiguredQuotaPresentationIsHonest]' passed (0.000 seconds).
Test Suite 'PigeonStoreTests' passed at 2026-12-25 15:54:16.819.
	 Executed 6 tests, with 0 failures (0 unexpected) in 0.081 (0.082) seconds
Test Suite 'ProtocolContractTests' started at 2026-12-25 15:54:16.819.
Test Case '-[PigeonKitTests.ProtocolContractTests testAllFourGateCardKindsDecode]' started.
Test Case '-[PigeonKitTests.ProtocolContractTests testAllFourGateCardKindsDecode]' passed (0.001 seconds).
Test Case '-[PigeonKitTests.ProtocolContractTests testAllMessageAndCardKindsDecodeWithoutLosingPayloads]' started.
Test Case '-[PigeonKitTests.ProtocolContractTests testAllMessageAndCardKindsDecodeWithoutLosingPayloads]' passed (0.002 seconds).
Test Case '-[PigeonKitTests.ProtocolContractTests testAllWebSocketFramesDecode]' started.
Test Case '-[PigeonKitTests.ProtocolContractTests testAllWebSocketFramesDecode]' passed (0.002 seconds).
Test Case '-[PigeonKitTests.ProtocolContractTests testArtifactPreviewAndQuotaDecode]' started.
Test Case '-[PigeonKitTests.ProtocolContractTests testArtifactPreviewAndQuotaDecode]' passed (0.000 seconds).
Test Case '-[PigeonKitTests.ProtocolContractTests testCommandResponseAndErrorEnvelopeDecode]' started.
Test Case '-[PigeonKitTests.ProtocolContractTests testCommandResponseAndErrorEnvelopeDecode]' passed (0.000 seconds).
Test Case '-[PigeonKitTests.ProtocolContractTests testCommonCardShapeIsStable]' started.
Test Case '-[PigeonKitTests.ProtocolContractTests testCommonCardShapeIsStable]' passed (0.000 seconds).
Test Case '-[PigeonKitTests.ProtocolContractTests testDateAndQuotaPresentationHelpers]' started.
Test Case '-[PigeonKitTests.ProtocolContractTests testDateAndQuotaPresentationHelpers]' passed (0.005 seconds).
Test Case '-[PigeonKitTests.ProtocolContractTests testDeviceCommandEncodesSnakeCaseAndOmitsNilFields]' started.
Test Case '-[PigeonKitTests.ProtocolContractTests testDeviceCommandEncodesSnakeCaseAndOmitsNilFields]' passed (0.000 seconds).
Test Case '-[PigeonKitTests.ProtocolContractTests testPairCompleteResponseDecodesWithoutConfusingDeviceView]' started.
Test Case '-[PigeonKitTests.ProtocolContractTests testPairCompleteResponseDecodesWithoutConfusingDeviceView]' passed (0.000 seconds).
Test Case '-[PigeonKitTests.ProtocolContractTests testSnapshotDecodesFrozenSyncContract]' started.
Test Case '-[PigeonKitTests.ProtocolContractTests testSnapshotDecodesFrozenSyncContract]' passed (0.000 seconds).
Test Suite 'ProtocolContractTests' passed at 2026-12-25 15:54:16.832.
	 Executed 10 tests, with 0 failures (0 unexpected) in 0.012 (0.012) seconds
Test Suite 'PigeonKitTests.xctest' passed at 2026-12-25 15:54:16.832.
	 Executed 26 tests, with 0 failures (0 unexpected) in 1.904 (1.908) seconds
Test Suite 'All tests' passed at 2026-12-25 15:54:16.832.
	 Executed 26 tests, with 0 failures (0 unexpected) in 1.904 (1.908) seconds
◇ Test run started.
↳ Testing Library Version: 2503
↳ Target Platform: arm64e-apple-macos14.0
✔ Test run with 0 tests in 0 suites passed after 0.001 seconds.
```

### 2.3 `xcodebuild -project apple/PigeonApp/PigeonApp.xcodeproj -scheme PigeonApp -destination 'platform=macOS' CODE_SIGNING_ALLOWED=NO build`（exit 0）

```text
Command line invocation:
    /Applications/Xcode.app/Contents/Developer/usr/bin/xcodebuild -project apple/PigeonApp/PigeonApp.xcodeproj -scheme PigeonApp -destination platform=macOS CODE_SIGNING_ALLOWED=NO build

Build settings from command line:
    CODE_SIGNING_ALLOWED = NO

Resolve Package Graph


Resolved source packages:
  PigeonKit: <REPO>/apple/Packages/PigeonKit @ local

--- xcodebuild: WARNING: Using the first of multiple matching destinations:
{ platform:macOS, arch:arm64, id:<DEVICE-ID>, name:My Mac }
{ platform:macOS, arch:x86_64, id:<DEVICE-ID>, name:My Mac }
ComputePackagePrebuildTargetDependencyGraph

Prepare packages

CreateBuildRequest

SendProjectDescription

CreateBuildOperation

ComputeTargetDependencyGraph
note: Building targets in dependency order
note: Target dependency graph (3 targets)
    Target 'PigeonApp' in project 'PigeonApp'
        ➜ Explicit dependency on target 'PigeonKit-product' in project 'PigeonKit'
    Target 'PigeonKit-product' in project 'PigeonKit'
        ➜ Explicit dependency on target 'PigeonKit' in project 'PigeonKit'
    Target 'PigeonKit' in project 'PigeonKit' (no dependencies)

GatherProvisioningInputs

CreateBuildDescription

ClangStatCache /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/clang-stat-cache /Applications/Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/SDKs/MacOSX27.3.sdk <HOME>/Library/Developer/Xcode/DerivedData/SDKStatCaches.noindex/macosx27.3-26C57-9839732bbbaeb55941afa31d70fd75ba60bbb079a850423d2fe444141f48ebf6.sdkstatcache
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/clang-stat-cache /Applications/Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/SDKs/MacOSX27.3.sdk -o <HOME>/Library/Developer/Xcode/DerivedData/SDKStatCaches.noindex/macosx27.3-26C57-9839732bbbaeb55941afa31d70fd75ba60bbb079a850423d2fe444141f48ebf6.sdkstatcache

SwiftDriver PigeonKit normal arm64 com.apple.xcode.tools.swift.compiler (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftDriver -- /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/swiftc -parse-as-library -module-name PigeonKit -Onone @<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.SwiftFileList -DSWIFT_PACKAGE -DDEBUG -DSWIFT_MODULE_RESOURCE_BUNDLE_UNAVAILABLE -DXcode -plugin-path /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/lib/swift/host/plugins/testing -enable-experimental-feature DebugDescriptionMacro -sdk /Applications/Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/SDKs/MacOSX27.3.sdk -target arm64-apple-macos14.0 -g -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -Xfrontend -serialize-debugging-options -enable-testing -index-store-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Index.noindex/DataStore -Xcc -D_LIBCPP_HARDENING_MODE\=_LIBCPP_HARDENING_MODE_DEBUG -swift-version 5 -I <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug -Isystem /Applications/Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/usr/lib -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug -F /Applications/Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/Library/Frameworks -c -j10 -enable-batch-mode -incremental -Xcc -ivfsstatcache -Xcc <HOME>/Library/Developer/Xcode/DerivedData/SDKStatCaches.noindex/macosx27.3-26C57-9839732bbbaeb55941afa31d70fd75ba60bbb079a850423d2fe444141f48ebf6.sdkstatcache -output-file-map <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit-OutputFileMap.json -save-temps -no-color-diagnostics -explicit-module-build -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/SwiftExplicitPrecompiledModules -clang-scanner-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -sdk-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/SDKExplicitPrecompiledModules -emit-dependencies -emit-module -emit-module-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.swiftmodule -serialize-diagnostics -dependency-scan-serialize-diagnostics-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit-dependency-scan.dia -validate-clang-modules-once -clang-build-session-file <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex/Session.modulevalidation -Xcc -fmodules-prune-interval\=86400 -Xcc -fmodules-prune-after\=345600 -package-name pigeonkit -emit-const-values -const-gather-protocols-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit_const_extract_protocols.json -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/include -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/DerivedSources-normal/arm64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/DerivedSources/arm64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/DerivedSources -Xcc -DSWIFT_PACKAGE -Xcc -DDEBUG\=1 -emit-objc-header -emit-objc-header-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit-Swift.h -working-directory <REPO>/apple/PigeonApp/PigeonApp.xcodeproj -experimental-emit-module-separately -disable-cmo

SwiftCompile normal arm64 Compiling\ PigeonStore.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/State/PigeonStore.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/State/PigeonStore.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile PigeonStore.swift

SwiftCompile normal arm64 Compiling\ PigeonHTTPClient.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/Transport/PigeonHTTPClient.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/Transport/PigeonHTTPClient.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile PigeonHTTPClient.swift

SwiftCompile normal arm64 Compiling\ MissionChatView.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/MissionChatView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/MissionChatView.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile MissionChatView.swift

SwiftCompile normal arm64 Compiling\ PigeonRootView.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/PigeonRootView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/PigeonRootView.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile PigeonRootView.swift

SwiftEmitModule normal arm64 Emitting\ module\ for\ PigeonKit (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    

SwiftCompile normal arm64 Compiling\ PigeonReducer.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/State/PigeonReducer.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/State/PigeonReducer.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile PigeonReducer.swift

SwiftCompile normal arm64 Compiling\ PigeonWSClient.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/Transport/PigeonWSClient.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/Transport/PigeonWSClient.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile PigeonWSClient.swift

SwiftCompile normal arm64 Compiling\ JSONValue.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/Models/JSONValue.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/Models/JSONValue.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile JSONValue.swift

SwiftCompile normal arm64 Compiling\ TokenStore.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/Storage/TokenStore.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/Storage/TokenStore.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile TokenStore.swift

SwiftCompile normal arm64 Compiling\ MissionListView.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/MissionListView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/MissionListView.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile MissionListView.swift

SwiftDriverJobDiscovery normal arm64 Compiling TokenStore.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftDriverJobDiscovery normal arm64 Compiling JSONValue.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftDriverJobDiscovery normal arm64 Compiling PigeonWSClient.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftDriverJobDiscovery normal arm64 Compiling PigeonReducer.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftDriverJobDiscovery normal arm64 Compiling PigeonHTTPClient.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftDriverJobDiscovery normal arm64 Compiling PigeonStore.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftDriverJobDiscovery normal arm64 Compiling MissionListView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 Compiling\ ArtifactPreviewSheet.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/ArtifactPreviewSheet.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/ArtifactPreviewSheet.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile ArtifactPreviewSheet.swift

SwiftCompile normal arm64 Compiling\ Components.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/Components.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/Components.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile Components.swift

SwiftCompile normal arm64 Compiling\ QuotaView.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/QuotaView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/QuotaView.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile QuotaView.swift

SwiftCompile normal arm64 Compiling\ PairingConnectionView.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/PairingConnectionView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/PairingConnectionView.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile PairingConnectionView.swift

SwiftCompile normal arm64 Compiling\ GateCardView.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/GateCardView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/GateCardView.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile GateCardView.swift

SwiftDriverJobDiscovery normal arm64 Compiling PigeonRootView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftDriverJobDiscovery normal arm64 Compiling MissionChatView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftDriverJobDiscovery normal arm64 Emitting module for PigeonKit (in target 'PigeonKit' from project 'PigeonKit')

SwiftDriver\ Compilation\ Requirements PigeonKit normal arm64 com.apple.xcode.tools.swift.compiler (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-Swift-Compilation-Requirements -- /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/swiftc -parse-as-library -module-name PigeonKit -Onone @<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.SwiftFileList -DSWIFT_PACKAGE -DDEBUG -DSWIFT_MODULE_RESOURCE_BUNDLE_UNAVAILABLE -DXcode -plugin-path /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/lib/swift/host/plugins/testing -enable-experimental-feature DebugDescriptionMacro -sdk /Applications/Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/SDKs/MacOSX27.3.sdk -target arm64-apple-macos14.0 -g -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -Xfrontend -serialize-debugging-options -enable-testing -index-store-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Index.noindex/DataStore -Xcc -D_LIBCPP_HARDENING_MODE\=_LIBCPP_HARDENING_MODE_DEBUG -swift-version 5 -I <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug -Isystem /Applications/Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/usr/lib -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug -F /Applications/Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/Library/Frameworks -c -j10 -enable-batch-mode -incremental -Xcc -ivfsstatcache -Xcc <HOME>/Library/Developer/Xcode/DerivedData/SDKStatCaches.noindex/macosx27.3-26C57-9839732bbbaeb55941afa31d70fd75ba60bbb079a850423d2fe444141f48ebf6.sdkstatcache -output-file-map <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit-OutputFileMap.json -save-temps -no-color-diagnostics -explicit-module-build -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/SwiftExplicitPrecompiledModules -clang-scanner-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -sdk-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/SDKExplicitPrecompiledModules -emit-dependencies -emit-module -emit-module-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.swiftmodule -serialize-diagnostics -dependency-scan-serialize-diagnostics-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit-dependency-scan.dia -validate-clang-modules-once -clang-build-session-file <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex/Session.modulevalidation -Xcc -fmodules-prune-interval\=86400 -Xcc -fmodules-prune-after\=345600 -package-name pigeonkit -emit-const-values -const-gather-protocols-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit_const_extract_protocols.json -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/include -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/DerivedSources-normal/arm64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/DerivedSources/arm64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/DerivedSources -Xcc -DSWIFT_PACKAGE -Xcc -DDEBUG\=1 -emit-objc-header -emit-objc-header-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit-Swift.h -working-directory <REPO>/apple/PigeonApp/PigeonApp.xcodeproj -experimental-emit-module-separately -disable-cmo

Copy <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonKit.swiftmodule/Project/arm64-apple-macos.swiftsourceinfo <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.swiftsourceinfo (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/Packages/PigeonKit
    builtin-copy -exclude .DS_Store -exclude CVS -exclude .svn -exclude .git -exclude .hg -resolve-src-symlinks -rename <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.swiftsourceinfo <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonKit.swiftmodule/Project/arm64-apple-macos.swiftsourceinfo

Copy <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonKit.swiftmodule/arm64-apple-macos.swiftmodule <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.swiftmodule (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/Packages/PigeonKit
    builtin-copy -exclude .DS_Store -exclude CVS -exclude .svn -exclude .git -exclude .hg -resolve-src-symlinks -rename <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.swiftmodule <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonKit.swiftmodule/arm64-apple-macos.swiftmodule

Copy <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonKit.swiftmodule/arm64-apple-macos.abi.json <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.abi.json (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/Packages/PigeonKit
    builtin-copy -exclude .DS_Store -exclude CVS -exclude .svn -exclude .git -exclude .hg -resolve-src-symlinks -rename <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.abi.json <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonKit.swiftmodule/arm64-apple-macos.abi.json

SwiftDriver PigeonApp normal arm64 com.apple.xcode.tools.swift.compiler (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    builtin-SwiftDriver -- /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/swiftc -module-name PigeonApp -Onone @<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp.SwiftFileList -DDEBUG -enable-bare-slash-regex -enable-experimental-feature DebugDescriptionMacro -sdk /Applications/Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/SDKs/MacOSX27.3.sdk -target arm64-apple-macos14.0 -g -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -Xfrontend -serialize-debugging-options -enable-testing -index-store-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Index.noindex/DataStore -Xcc -D_LIBCPP_HARDENING_MODE\=_LIBCPP_HARDENING_MODE_DEBUG -swift-version 5 -I <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PackageFrameworks -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug -emit-localized-strings -emit-localized-strings-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64 -c -j10 -enable-batch-mode -incremental -Xcc -ivfsstatcache -Xcc <HOME>/Library/Developer/Xcode/DerivedData/SDKStatCaches.noindex/macosx27.3-26C57-9839732bbbaeb55941afa31d70fd75ba60bbb079a850423d2fe444141f48ebf6.sdkstatcache -output-file-map <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp-OutputFileMap.json -save-temps -no-color-diagnostics -explicit-module-build -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/SwiftExplicitPrecompiledModules -clang-scanner-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -sdk-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/SDKExplicitPrecompiledModules -emit-dependencies -emit-module -emit-module-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp.swiftmodule -serialize-diagnostics -dependency-scan-serialize-diagnostics-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp-dependency-scan.dia -validate-clang-modules-once -clang-build-session-file <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex/Session.modulevalidation -Xcc -fmodules-prune-interval\=86400 -Xcc -fmodules-prune-after\=345600 -emit-const-values -const-gather-protocols-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp_const_extract_protocols.json -Xcc -iquote -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/PigeonApp-generated-files.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/PigeonApp-own-target-headers.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/PigeonApp-all-non-framework-target-headers.hmap -Xcc -ivfsoverlay -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp-78c1f386e61e5f8fde60462a452910b7-VFS/all-product-headers.yaml -Xcc -iquote -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/PigeonApp-project-headers.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/include -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/DerivedSources-normal/arm64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/DerivedSources/arm64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/DerivedSources -Xcc -DDEBUG\=1 -emit-objc-header -emit-objc-header-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp-Swift.h -working-directory <REPO>/apple/PigeonApp -experimental-emit-module-separately -disable-cmo

SwiftDriverJobDiscovery normal arm64 Compiling QuotaView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftEmitModule normal arm64 Emitting\ module\ for\ PigeonApp (in target 'PigeonApp' from project 'PigeonApp')

SwiftCompile normal arm64 (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    

SwiftCompile normal arm64 Compiling\ PigeonApp.swift <REPO>/apple/PigeonApp/Shared/PigeonApp.swift (in target 'PigeonApp' from project 'PigeonApp')

SwiftCompile normal arm64 <REPO>/apple/PigeonApp/Shared/PigeonApp.swift (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    builtin-SwiftPerFileCompile PigeonApp.swift

SwiftCompile normal arm64 Compiling\ PigeonAPNsBridge.swift <REPO>/apple/PigeonApp/Shared/PigeonAPNsBridge.swift (in target 'PigeonApp' from project 'PigeonApp')

SwiftCompile normal arm64 <REPO>/apple/PigeonApp/Shared/PigeonAPNsBridge.swift (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    builtin-SwiftPerFileCompile PigeonAPNsBridge.swift

SwiftDriverJobDiscovery normal arm64 Compiling Components.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftDriverJobDiscovery normal arm64 Compiling PairingConnectionView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftDriverJobDiscovery normal arm64 Emitting module for PigeonApp (in target 'PigeonApp' from project 'PigeonApp')

SwiftDriver\ Compilation\ Requirements PigeonApp normal arm64 com.apple.xcode.tools.swift.compiler (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    builtin-Swift-Compilation-Requirements -- /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/swiftc -module-name PigeonApp -Onone @<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp.SwiftFileList -DDEBUG -enable-bare-slash-regex -enable-experimental-feature DebugDescriptionMacro -sdk /Applications/Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/SDKs/MacOSX27.3.sdk -target arm64-apple-macos14.0 -g -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -Xfrontend -serialize-debugging-options -enable-testing -index-store-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Index.noindex/DataStore -Xcc -D_LIBCPP_HARDENING_MODE\=_LIBCPP_HARDENING_MODE_DEBUG -swift-version 5 -I <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PackageFrameworks -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug -emit-localized-strings -emit-localized-strings-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64 -c -j10 -enable-batch-mode -incremental -Xcc -ivfsstatcache -Xcc <HOME>/Library/Developer/Xcode/DerivedData/SDKStatCaches.noindex/macosx27.3-26C57-9839732bbbaeb55941afa31d70fd75ba60bbb079a850423d2fe444141f48ebf6.sdkstatcache -output-file-map <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp-OutputFileMap.json -save-temps -no-color-diagnostics -explicit-module-build -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/SwiftExplicitPrecompiledModules -clang-scanner-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -sdk-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/SDKExplicitPrecompiledModules -emit-dependencies -emit-module -emit-module-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp.swiftmodule -serialize-diagnostics -dependency-scan-serialize-diagnostics-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp-dependency-scan.dia -validate-clang-modules-once -clang-build-session-file <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex/Session.modulevalidation -Xcc -fmodules-prune-interval\=86400 -Xcc -fmodules-prune-after\=345600 -emit-const-values -const-gather-protocols-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp_const_extract_protocols.json -Xcc -iquote -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/PigeonApp-generated-files.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/PigeonApp-own-target-headers.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/PigeonApp-all-non-framework-target-headers.hmap -Xcc -ivfsoverlay -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp-78c1f386e61e5f8fde60462a452910b7-VFS/all-product-headers.yaml -Xcc -iquote -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/PigeonApp-project-headers.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/include -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/DerivedSources-normal/arm64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/DerivedSources/arm64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/DerivedSources -Xcc -DDEBUG\=1 -emit-objc-header -emit-objc-header-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp-Swift.h -working-directory <REPO>/apple/PigeonApp -experimental-emit-module-separately -disable-cmo

Copy <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonApp.swiftmodule/Project/arm64-apple-macos.swiftsourceinfo <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp.swiftsourceinfo (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    builtin-copy -exclude .DS_Store -exclude CVS -exclude .svn -exclude .git -exclude .hg -resolve-src-symlinks -rename <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp.swiftsourceinfo <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonApp.swiftmodule/Project/arm64-apple-macos.swiftsourceinfo

Copy <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonApp.swiftmodule/arm64-apple-macos.abi.json <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp.abi.json (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    builtin-copy -exclude .DS_Store -exclude CVS -exclude .svn -exclude .git -exclude .hg -resolve-src-symlinks -rename <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp.abi.json <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonApp.swiftmodule/arm64-apple-macos.abi.json

SwiftDriverJobDiscovery normal arm64 Compiling PigeonApp.swift (in target 'PigeonApp' from project 'PigeonApp')

SwiftDriverJobDiscovery normal arm64 Compiling PigeonAPNsBridge.swift (in target 'PigeonApp' from project 'PigeonApp')

SwiftDriver\ Compilation PigeonApp normal arm64 com.apple.xcode.tools.swift.compiler (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    builtin-Swift-Compilation -- /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/swiftc -module-name PigeonApp -Onone @<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp.SwiftFileList -DDEBUG -enable-bare-slash-regex -enable-experimental-feature DebugDescriptionMacro -sdk /Applications/Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/SDKs/MacOSX27.3.sdk -target arm64-apple-macos14.0 -g -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -Xfrontend -serialize-debugging-options -enable-testing -index-store-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Index.noindex/DataStore -Xcc -D_LIBCPP_HARDENING_MODE\=_LIBCPP_HARDENING_MODE_DEBUG -swift-version 5 -I <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PackageFrameworks -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug -emit-localized-strings -emit-localized-strings-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64 -c -j10 -enable-batch-mode -incremental -Xcc -ivfsstatcache -Xcc <HOME>/Library/Developer/Xcode/DerivedData/SDKStatCaches.noindex/macosx27.3-26C57-9839732bbbaeb55941afa31d70fd75ba60bbb079a850423d2fe444141f48ebf6.sdkstatcache -output-file-map <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp-OutputFileMap.json -save-temps -no-color-diagnostics -explicit-module-build -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/SwiftExplicitPrecompiledModules -clang-scanner-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -sdk-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/SDKExplicitPrecompiledModules -emit-dependencies -emit-module -emit-module-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp.swiftmodule -serialize-diagnostics -dependency-scan-serialize-diagnostics-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp-dependency-scan.dia -validate-clang-modules-once -clang-build-session-file <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex/Session.modulevalidation -Xcc -fmodules-prune-interval\=86400 -Xcc -fmodules-prune-after\=345600 -emit-const-values -const-gather-protocols-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp_const_extract_protocols.json -Xcc -iquote -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/PigeonApp-generated-files.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/PigeonApp-own-target-headers.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/PigeonApp-all-non-framework-target-headers.hmap -Xcc -ivfsoverlay -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp-78c1f386e61e5f8fde60462a452910b7-VFS/all-product-headers.yaml -Xcc -iquote -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/PigeonApp-project-headers.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/include -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/DerivedSources-normal/arm64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/DerivedSources/arm64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/DerivedSources -Xcc -DDEBUG\=1 -emit-objc-header -emit-objc-header-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp-Swift.h -working-directory <REPO>/apple/PigeonApp -experimental-emit-module-separately -disable-cmo

SwiftDriverJobDiscovery normal arm64 Compiling ArtifactPreviewSheet.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftDriverJobDiscovery normal arm64 Compiling GateCardView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftDriver\ Compilation PigeonKit normal arm64 com.apple.xcode.tools.swift.compiler (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-Swift-Compilation -- /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/swiftc -parse-as-library -module-name PigeonKit -Onone @<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.SwiftFileList -DSWIFT_PACKAGE -DDEBUG -DSWIFT_MODULE_RESOURCE_BUNDLE_UNAVAILABLE -DXcode -plugin-path /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/lib/swift/host/plugins/testing -enable-experimental-feature DebugDescriptionMacro -sdk /Applications/Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/SDKs/MacOSX27.3.sdk -target arm64-apple-macos14.0 -g -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -Xfrontend -serialize-debugging-options -enable-testing -index-store-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Index.noindex/DataStore -Xcc -D_LIBCPP_HARDENING_MODE\=_LIBCPP_HARDENING_MODE_DEBUG -swift-version 5 -I <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug -Isystem /Applications/Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/usr/lib -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug -F /Applications/Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/Library/Frameworks -c -j10 -enable-batch-mode -incremental -Xcc -ivfsstatcache -Xcc <HOME>/Library/Developer/Xcode/DerivedData/SDKStatCaches.noindex/macosx27.3-26C57-9839732bbbaeb55941afa31d70fd75ba60bbb079a850423d2fe444141f48ebf6.sdkstatcache -output-file-map <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit-OutputFileMap.json -save-temps -no-color-diagnostics -explicit-module-build -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/SwiftExplicitPrecompiledModules -clang-scanner-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -sdk-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/SDKExplicitPrecompiledModules -emit-dependencies -emit-module -emit-module-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.swiftmodule -serialize-diagnostics -dependency-scan-serialize-diagnostics-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit-dependency-scan.dia -validate-clang-modules-once -clang-build-session-file <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex/Session.modulevalidation -Xcc -fmodules-prune-interval\=86400 -Xcc -fmodules-prune-after\=345600 -package-name pigeonkit -emit-const-values -const-gather-protocols-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit_const_extract_protocols.json -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/include -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/DerivedSources-normal/arm64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/DerivedSources/arm64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/DerivedSources -Xcc -DSWIFT_PACKAGE -Xcc -DDEBUG\=1 -emit-objc-header -emit-objc-header-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit-Swift.h -working-directory <REPO>/apple/PigeonApp/PigeonApp.xcodeproj -experimental-emit-module-separately -disable-cmo

Ld <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonKit.o normal (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/Packages/PigeonKit
    /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/clang -Xlinker -reproducible -target arm64-apple-macos14.0 -r -isysroot /Applications/Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/SDKs/MacOSX27.3.sdk -O0 -Xlinker -no_warn_duplicate_libraries -F<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/EagerLinkingTBDs/Debug -F<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug -iframework /Applications/Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/Library/Frameworks -filelist <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.LinkFileList -nostdlib -Xlinker -object_path_lto -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit_lto.o -Xlinker -no_deduplicate -Xlinker -dependency_info -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit_dependency_info.dat -fobjc-link-runtime -L/Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/lib/swift/macosx -L/usr/lib/swift -Xlinker -add_ast_path -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.swiftmodule -o <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonKit.o

ExtractAppIntentsMetadata (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/Packages/PigeonKit
    /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/appintentsmetadataprocessor --toolchain-dir /var/run/com.apple.security.cryptexd/mnt/com.apple.MobileAsset.MetalToolchain-v27.3.47.0.Ma7Kim/Metal.xctoolchain --module-name PigeonKit --sdk-root /Applications/Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/SDKs/MacOSX27.3.sdk --xcode-version 27C47 --platform-family macOS --deployment-target 14.0 --bundle-identifier pigeonkit.PigeonKit --output <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonKit.appintents --target-triple arm64-apple-macos14.0 --binary-file <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonKit.o --dependency-file <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit_dependency_info.dat --stringsdata-file <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/ExtractedAppShortcutsMetadata.stringsdata --source-file-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.SwiftFileList --metadata-file-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/PigeonKit.DependencyMetadataFileList --static-metadata-file-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/PigeonKit.DependencyStaticMetadataFileList --swift-const-vals-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.SwiftConstValuesFileList --force --compile-time-extraction --deployment-aware-processing --no-app-shortcuts-localization
2026-12-25 15:54:20.521 appintentsmetadataprocessor[19278:6153067] Starting App Intents metadata extraction
2026-12-25 15:54:20.565 appintentsmetadataprocessor[19278:6153067] Extracted no relevant App Intents symbols, skipping writing output

Ld <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonApp.app/Contents/MacOS/PigeonApp.debug.dylib normal (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/clang -Xlinker -reproducible -target arm64-apple-macos14.0 -dynamiclib -isysroot /Applications/Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/SDKs/MacOSX27.3.sdk -O0 -Xlinker -no_warn_duplicate_libraries -L<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/EagerLinkingTBDs/Debug -L<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug -F<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/EagerLinkingTBDs/Debug -F<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PackageFrameworks -F<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug -filelist <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp.LinkFileList -install_name @rpath/PigeonApp.debug.dylib -Xlinker -rpath -Xlinker /usr/lib/swift -Xlinker -rpath -Xlinker @loader_path -Xlinker -rpath -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PackageFrameworks -Xlinker -rpath -Xlinker @executable_path/Frameworks -Xlinker -rpath -Xlinker @loader_path/Frameworks -Xlinker -object_path_lto -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp_lto.o -rdynamic -Xlinker -no_deduplicate -Xlinker -dependency_info -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp_dependency_info.dat -fobjc-link-runtime -L/Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/lib/swift/macosx -L/usr/lib/swift -Xlinker -add_ast_path -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp.swiftmodule -Xlinker -alias -Xlinker _main -Xlinker ___debug_main_executable_dylib_entry_point -o <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonApp.app/Contents/MacOS/PigeonApp.debug.dylib

ConstructStubExecutorLinkFileList <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/PigeonApp-ExecutorLinkFileList-normal-arm64.txt (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    construct-stub-executor-link-file-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonApp.app/Contents/MacOS/PigeonApp.debug.dylib /Applications/Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/usr/lib/libPreviewsJITStubExecutor_no_swift_entry_point.a /Applications/Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/usr/lib/libPreviewsJITStubExecutor.a --output <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/PigeonApp-ExecutorLinkFileList-normal-arm64.txt
note: Using stub executor library with Swift entry point. (in target 'PigeonApp' from project 'PigeonApp')

Ld <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonApp.app/Contents/MacOS/PigeonApp normal (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/clang -Xlinker -reproducible -target arm64-apple-macos14.0 -isysroot /Applications/Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/SDKs/MacOSX27.3.sdk -O0 -Xlinker -no_warn_duplicate_libraries -L<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug -F<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PackageFrameworks -F<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug -Xlinker -rpath -Xlinker @executable_path -Xlinker -rpath -Xlinker @loader_path -Xlinker -rpath -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PackageFrameworks -Xlinker -rpath -Xlinker @executable_path/Frameworks -Xlinker -rpath -Xlinker @loader_path/Frameworks -rdynamic -Xlinker -no_deduplicate -e ___debug_blank_executor_main -Xlinker -sectcreate -Xlinker __TEXT -Xlinker __debug_dylib -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/PigeonApp-DebugDylibPath-normal-arm64.txt -Xlinker -sectcreate -Xlinker __TEXT -Xlinker __debug_instlnm -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/PigeonApp-DebugDylibInstallName-normal-arm64.txt -Xlinker -filelist -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/PigeonApp-ExecutorLinkFileList-normal-arm64.txt <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonApp.app/Contents/MacOS/PigeonApp.debug.dylib -o <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonApp.app/Contents/MacOS/PigeonApp

CopySwiftLibs <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonApp.app (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    builtin-swiftStdLibTool --copy --verbose --scan-executable <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonApp.app/Contents/MacOS/PigeonApp.debug.dylib --scan-folder <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonApp.app/Contents/Frameworks --scan-folder <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonApp.app/Contents/PlugIns --scan-folder <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonApp.app/Contents/Library/SystemExtensions --scan-folder <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonApp.app/Contents/Extensions --platform macosx --toolchain /var/run/com.apple.security.cryptexd/mnt/com.apple.MobileAsset.MetalToolchain-v27.3.47.0.Ma7Kim/Metal.xctoolchain --toolchain /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain --destination <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonApp.app/Contents/Frameworks --strip-bitcode --strip-bitcode-tool /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/bitcode_strip --emit-dependency-info <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/SwiftStdLibToolInputDependencies.dep --filter-for-swift-os --back-deploy-swift-span
Ignoring --strip-bitcode because --sign was not passed

ExtractAppIntentsMetadata (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/appintentsmetadataprocessor --toolchain-dir /var/run/com.apple.security.cryptexd/mnt/com.apple.MobileAsset.MetalToolchain-v27.3.47.0.Ma7Kim/Metal.xctoolchain --module-name PigeonApp --sdk-root /Applications/Xcode.app/Contents/Developer/Platforms/MacOSX.platform/Developer/SDKs/MacOSX27.3.sdk --xcode-version 27C47 --platform-family macOS --deployment-target 14.0 --bundle-identifier com.example.pigeon.app --output <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonApp.app/Contents/Resources --target-triple arm64-apple-macos14.0 --binary-file <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug/PigeonApp.app/Contents/MacOS/PigeonApp --dependency-file <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp_dependency_info.dat --stringsdata-file <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/ExtractedAppShortcutsMetadata.stringsdata --source-file-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp.SwiftFileList --metadata-file-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/PigeonApp.DependencyMetadataFileList --static-metadata-file-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/PigeonApp.DependencyStaticMetadataFileList --swift-const-vals-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug/PigeonApp.build/Objects-normal/arm64/PigeonApp.SwiftConstValuesFileList --compile-time-extraction --deployment-aware-processing --no-app-shortcuts-localization
2026-12-25 15:54:20.776 appintentsmetadataprocessor[19283:6153100] Starting App Intents metadata extraction
2026-12-25 15:54:20.777 appintentsmetadataprocessor[19283:6153100] warning: Metadata extraction skipped, no AppIntents.framework dependency found

PruneExplicitPrecompiledModules <HOME>/Library/Developer/Xcode/DerivedData/SDKExplicitPrecompiledModules

PruneExplicitPrecompiledModules <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/ExplicitPrecompiledModules

PruneExplicitPrecompiledModules <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/SwiftExplicitPrecompiledModules

** BUILD SUCCEEDED **

```

### 2.4 `xcodebuild -project apple/PigeonApp/PigeonApp.xcodeproj -scheme PigeonApp -destination 'generic/platform=iOS Simulator' CODE_SIGNING_ALLOWED=NO build`（exit 0）

```text
Command line invocation:
    /Applications/Xcode.app/Contents/Developer/usr/bin/xcodebuild -project apple/PigeonApp/PigeonApp.xcodeproj -scheme PigeonApp -destination "generic/platform=iOS Simulator" CODE_SIGNING_ALLOWED=NO build

Build settings from command line:
    CODE_SIGNING_ALLOWED = NO

Resolve Package Graph


Resolved source packages:
  PigeonKit: <REPO>/apple/Packages/PigeonKit @ local

2026-12-25 15:54:22.621 xcodebuild[19298:6153139] [MT] IDESchemeActionsInvocationRecord: Device <DVTiOSDeviceSimulatorPlaceholder: 0x782e22e080 (Any iOS Simulator Device | undefined_arch)> is missing operatingSystemVersion, operatingSystemVersionWithBuildNumber.
ComputePackagePrebuildTargetDependencyGraph

Prepare packages

CreateBuildRequest

SendProjectDescription

CreateBuildOperation

ComputeTargetDependencyGraph
note: Building targets in dependency order
note: Target dependency graph (3 targets)
    Target 'PigeonApp' in project 'PigeonApp'
        ➜ Explicit dependency on target 'PigeonKit-product' in project 'PigeonKit'
    Target 'PigeonKit-product' in project 'PigeonKit'
        ➜ Explicit dependency on target 'PigeonKit' in project 'PigeonKit'
    Target 'PigeonKit' in project 'PigeonKit' (no dependencies)

GatherProvisioningInputs

CreateBuildDescription

ClangStatCache /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/clang-stat-cache /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk <HOME>/Library/Developer/Xcode/DerivedData/SDKStatCaches.noindex/iphonesimulator27.3-24C60-9839732bbbaeb55941afa31d70fd75ba7039310f09529eea304b1d109e615e34.sdkstatcache
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/clang-stat-cache /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk -o <HOME>/Library/Developer/Xcode/DerivedData/SDKStatCaches.noindex/iphonesimulator27.3-24C60-9839732bbbaeb55941afa31d70fd75ba7039310f09529eea304b1d109e615e34.sdkstatcache

SwiftDriver PigeonKit normal x86_64 com.apple.xcode.tools.swift.compiler (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftDriver -- /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/swiftc -parse-as-library -module-name PigeonKit -Onone @<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit.SwiftFileList -DSWIFT_PACKAGE -DDEBUG -DSWIFT_MODULE_RESOURCE_BUNDLE_UNAVAILABLE -DXcode -plugin-path /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/lib/swift/host/plugins/testing -enable-experimental-feature DebugDescriptionMacro -sdk /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk -target x86_64-apple-ios17.0-simulator -g -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -Xfrontend -serialize-debugging-options -enable-testing -index-store-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Index.noindex/DataStore -Xcc -D_LIBCPP_HARDENING_MODE\=_LIBCPP_HARDENING_MODE_DEBUG -swift-version 5 -I <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -Isystem /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/usr/lib -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -F /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/Library/Frameworks -F /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk/Developer/Library/Frameworks -c -j10 -enable-batch-mode -incremental -Xcc -ivfsstatcache -Xcc <HOME>/Library/Developer/Xcode/DerivedData/SDKStatCaches.noindex/iphonesimulator27.3-24C60-9839732bbbaeb55941afa31d70fd75ba7039310f09529eea304b1d109e615e34.sdkstatcache -output-file-map <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit-OutputFileMap.json -save-temps -no-color-diagnostics -explicit-module-build -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/SwiftExplicitPrecompiledModules -clang-scanner-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -sdk-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/SDKExplicitPrecompiledModules -emit-dependencies -emit-module -emit-module-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit.swiftmodule -serialize-diagnostics -dependency-scan-serialize-diagnostics-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit-dependency-scan.dia -validate-clang-modules-once -clang-build-session-file <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex/Session.modulevalidation -Xcc -fmodules-prune-interval\=86400 -Xcc -fmodules-prune-after\=345600 -package-name pigeonkit -emit-const-values -const-gather-protocols-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit_const_extract_protocols.json -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/include -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/DerivedSources-normal/x86_64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/DerivedSources/x86_64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/DerivedSources -Xcc -DSWIFT_PACKAGE -Xcc -DDEBUG\=1 -emit-objc-header -emit-objc-header-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit-Swift.h -working-directory <REPO>/apple/PigeonApp/PigeonApp.xcodeproj -experimental-emit-module-separately -disable-cmo

SwiftDriver PigeonKit normal arm64 com.apple.xcode.tools.swift.compiler (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftDriver -- /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/swiftc -parse-as-library -module-name PigeonKit -Onone @<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.SwiftFileList -DSWIFT_PACKAGE -DDEBUG -DSWIFT_MODULE_RESOURCE_BUNDLE_UNAVAILABLE -DXcode -plugin-path /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/lib/swift/host/plugins/testing -enable-experimental-feature DebugDescriptionMacro -sdk /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk -target arm64-apple-ios17.0-simulator -g -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -Xfrontend -serialize-debugging-options -enable-testing -index-store-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Index.noindex/DataStore -Xcc -D_LIBCPP_HARDENING_MODE\=_LIBCPP_HARDENING_MODE_DEBUG -swift-version 5 -I <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -Isystem /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/usr/lib -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -F /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/Library/Frameworks -F /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk/Developer/Library/Frameworks -c -j10 -enable-batch-mode -incremental -Xcc -ivfsstatcache -Xcc <HOME>/Library/Developer/Xcode/DerivedData/SDKStatCaches.noindex/iphonesimulator27.3-24C60-9839732bbbaeb55941afa31d70fd75ba7039310f09529eea304b1d109e615e34.sdkstatcache -output-file-map <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit-OutputFileMap.json -save-temps -no-color-diagnostics -explicit-module-build -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/SwiftExplicitPrecompiledModules -clang-scanner-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -sdk-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/SDKExplicitPrecompiledModules -emit-dependencies -emit-module -emit-module-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.swiftmodule -serialize-diagnostics -dependency-scan-serialize-diagnostics-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit-dependency-scan.dia -validate-clang-modules-once -clang-build-session-file <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex/Session.modulevalidation -Xcc -fmodules-prune-interval\=86400 -Xcc -fmodules-prune-after\=345600 -package-name pigeonkit -emit-const-values -const-gather-protocols-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit_const_extract_protocols.json -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/include -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/DerivedSources-normal/arm64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/DerivedSources/arm64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/DerivedSources -Xcc -DSWIFT_PACKAGE -Xcc -DDEBUG\=1 -emit-objc-header -emit-objc-header-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit-Swift.h -working-directory <REPO>/apple/PigeonApp/PigeonApp.xcodeproj -experimental-emit-module-separately -disable-cmo

SwiftCompile normal x86_64 Compiling\ JSONValue.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/Models/JSONValue.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/Models/JSONValue.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile JSONValue.swift

SwiftCompile normal x86_64 Compiling\ TokenStore.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/Storage/TokenStore.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/Storage/TokenStore.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile TokenStore.swift

SwiftCompile normal x86_64 Compiling\ PigeonStore.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/State/PigeonStore.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/State/PigeonStore.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile PigeonStore.swift

SwiftCompile normal x86_64 Compiling\ PigeonReducer.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/State/PigeonReducer.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/State/PigeonReducer.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile PigeonReducer.swift

SwiftEmitModule normal x86_64 Emitting\ module\ for\ PigeonKit (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    

SwiftEmitModule normal arm64 Emitting\ module\ for\ PigeonKit (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    

SwiftCompile normal arm64 Compiling\ MissionChatView.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/MissionChatView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/MissionChatView.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile MissionChatView.swift

SwiftCompile normal arm64 Compiling\ JSONValue.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/Models/JSONValue.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/Models/JSONValue.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile JSONValue.swift

SwiftCompile normal arm64 Compiling\ PigeonHTTPClient.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/Transport/PigeonHTTPClient.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/Transport/PigeonHTTPClient.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile PigeonHTTPClient.swift

SwiftCompile normal arm64 Compiling\ MissionListView.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/MissionListView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/MissionListView.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile MissionListView.swift

SwiftCompile normal arm64 Compiling\ PigeonReducer.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/State/PigeonReducer.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/State/PigeonReducer.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile PigeonReducer.swift

SwiftDriverJobDiscovery normal x86_64 Compiling TokenStore.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 Compiling\ PigeonWSClient.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/Transport/PigeonWSClient.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/Transport/PigeonWSClient.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile PigeonWSClient.swift

SwiftDriverJobDiscovery normal arm64 Compiling JSONValue.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 Compiling\ PigeonRootView.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/PigeonRootView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/PigeonRootView.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile PigeonRootView.swift

SwiftDriverJobDiscovery normal x86_64 Compiling JSONValue.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 Compiling\ PigeonStore.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/State/PigeonStore.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/State/PigeonStore.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile PigeonStore.swift

SwiftDriverJobDiscovery normal x86_64 Compiling PigeonReducer.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 Compiling\ TokenStore.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/Storage/TokenStore.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/Storage/TokenStore.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile TokenStore.swift

SwiftDriverJobDiscovery normal x86_64 Compiling PigeonWSClient.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 Compiling\ MissionListView.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/MissionListView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/MissionListView.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile MissionListView.swift

SwiftDriverJobDiscovery normal arm64 Compiling PigeonHTTPClient.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 Compiling\ PigeonWSClient.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/Transport/PigeonWSClient.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/Transport/PigeonWSClient.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile PigeonWSClient.swift

SwiftDriverJobDiscovery normal arm64 Compiling PigeonReducer.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 Compiling\ PigeonHTTPClient.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/Transport/PigeonHTTPClient.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/Transport/PigeonHTTPClient.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile PigeonHTTPClient.swift

SwiftDriverJobDiscovery normal arm64 Compiling MissionListView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 Compiling\ PigeonRootView.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/PigeonRootView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/PigeonRootView.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile PigeonRootView.swift

SwiftDriverJobDiscovery normal arm64 Compiling TokenStore.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 Compiling\ MissionChatView.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/MissionChatView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/MissionChatView.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile MissionChatView.swift

SwiftDriverJobDiscovery normal x86_64 Compiling PigeonStore.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 Compiling\ PairingConnectionView.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/PairingConnectionView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/PairingConnectionView.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile PairingConnectionView.swift

SwiftDriverJobDiscovery normal x86_64 Compiling PigeonRootView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 Compiling\ QuotaView.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/QuotaView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/QuotaView.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile QuotaView.swift

SwiftDriverJobDiscovery normal arm64 Compiling PigeonWSClient.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 Compiling\ Components.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/Components.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/Components.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile Components.swift

SwiftCompile normal x86_64 Compiling\ ArtifactPreviewSheet.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/ArtifactPreviewSheet.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/ArtifactPreviewSheet.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile ArtifactPreviewSheet.swift

SwiftDriverJobDiscovery normal arm64 Emitting module for PigeonKit (in target 'PigeonKit' from project 'PigeonKit')

SwiftDriver\ Compilation\ Requirements PigeonKit normal arm64 com.apple.xcode.tools.swift.compiler (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-Swift-Compilation-Requirements -- /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/swiftc -parse-as-library -module-name PigeonKit -Onone @<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.SwiftFileList -DSWIFT_PACKAGE -DDEBUG -DSWIFT_MODULE_RESOURCE_BUNDLE_UNAVAILABLE -DXcode -plugin-path /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/lib/swift/host/plugins/testing -enable-experimental-feature DebugDescriptionMacro -sdk /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk -target arm64-apple-ios17.0-simulator -g -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -Xfrontend -serialize-debugging-options -enable-testing -index-store-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Index.noindex/DataStore -Xcc -D_LIBCPP_HARDENING_MODE\=_LIBCPP_HARDENING_MODE_DEBUG -swift-version 5 -I <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -Isystem /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/usr/lib -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -F /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/Library/Frameworks -F /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk/Developer/Library/Frameworks -c -j10 -enable-batch-mode -incremental -Xcc -ivfsstatcache -Xcc <HOME>/Library/Developer/Xcode/DerivedData/SDKStatCaches.noindex/iphonesimulator27.3-24C60-9839732bbbaeb55941afa31d70fd75ba7039310f09529eea304b1d109e615e34.sdkstatcache -output-file-map <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit-OutputFileMap.json -save-temps -no-color-diagnostics -explicit-module-build -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/SwiftExplicitPrecompiledModules -clang-scanner-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -sdk-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/SDKExplicitPrecompiledModules -emit-dependencies -emit-module -emit-module-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.swiftmodule -serialize-diagnostics -dependency-scan-serialize-diagnostics-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit-dependency-scan.dia -validate-clang-modules-once -clang-build-session-file <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex/Session.modulevalidation -Xcc -fmodules-prune-interval\=86400 -Xcc -fmodules-prune-after\=345600 -package-name pigeonkit -emit-const-values -const-gather-protocols-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit_const_extract_protocols.json -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/include -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/DerivedSources-normal/arm64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/DerivedSources/arm64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/DerivedSources -Xcc -DSWIFT_PACKAGE -Xcc -DDEBUG\=1 -emit-objc-header -emit-objc-header-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit-Swift.h -working-directory <REPO>/apple/PigeonApp/PigeonApp.xcodeproj -experimental-emit-module-separately -disable-cmo

SwiftDriverJobDiscovery normal arm64 Compiling MissionChatView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 Compiling\ GateCardView.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/GateCardView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/GateCardView.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile GateCardView.swift

Copy <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonKit.swiftmodule/Project/arm64-apple-ios-simulator.swiftsourceinfo <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.swiftsourceinfo (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/Packages/PigeonKit
    builtin-copy -exclude .DS_Store -exclude CVS -exclude .svn -exclude .git -exclude .hg -resolve-src-symlinks -rename <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.swiftsourceinfo <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonKit.swiftmodule/Project/arm64-apple-ios-simulator.swiftsourceinfo

SwiftDriverJobDiscovery normal arm64 Compiling PigeonStore.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 Compiling\ ArtifactPreviewSheet.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/ArtifactPreviewSheet.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/ArtifactPreviewSheet.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile ArtifactPreviewSheet.swift

SwiftDriverJobDiscovery normal x86_64 Emitting module for PigeonKit (in target 'PigeonKit' from project 'PigeonKit')

SwiftDriver\ Compilation\ Requirements PigeonKit normal x86_64 com.apple.xcode.tools.swift.compiler (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-Swift-Compilation-Requirements -- /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/swiftc -parse-as-library -module-name PigeonKit -Onone @<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit.SwiftFileList -DSWIFT_PACKAGE -DDEBUG -DSWIFT_MODULE_RESOURCE_BUNDLE_UNAVAILABLE -DXcode -plugin-path /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/lib/swift/host/plugins/testing -enable-experimental-feature DebugDescriptionMacro -sdk /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk -target x86_64-apple-ios17.0-simulator -g -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -Xfrontend -serialize-debugging-options -enable-testing -index-store-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Index.noindex/DataStore -Xcc -D_LIBCPP_HARDENING_MODE\=_LIBCPP_HARDENING_MODE_DEBUG -swift-version 5 -I <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -Isystem /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/usr/lib -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -F /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/Library/Frameworks -F /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk/Developer/Library/Frameworks -c -j10 -enable-batch-mode -incremental -Xcc -ivfsstatcache -Xcc <HOME>/Library/Developer/Xcode/DerivedData/SDKStatCaches.noindex/iphonesimulator27.3-24C60-9839732bbbaeb55941afa31d70fd75ba7039310f09529eea304b1d109e615e34.sdkstatcache -output-file-map <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit-OutputFileMap.json -save-temps -no-color-diagnostics -explicit-module-build -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/SwiftExplicitPrecompiledModules -clang-scanner-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -sdk-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/SDKExplicitPrecompiledModules -emit-dependencies -emit-module -emit-module-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit.swiftmodule -serialize-diagnostics -dependency-scan-serialize-diagnostics-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit-dependency-scan.dia -validate-clang-modules-once -clang-build-session-file <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex/Session.modulevalidation -Xcc -fmodules-prune-interval\=86400 -Xcc -fmodules-prune-after\=345600 -package-name pigeonkit -emit-const-values -const-gather-protocols-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit_const_extract_protocols.json -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/include -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/DerivedSources-normal/x86_64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/DerivedSources/x86_64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/DerivedSources -Xcc -DSWIFT_PACKAGE -Xcc -DDEBUG\=1 -emit-objc-header -emit-objc-header-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit-Swift.h -working-directory <REPO>/apple/PigeonApp/PigeonApp.xcodeproj -experimental-emit-module-separately -disable-cmo

SwiftDriverJobDiscovery normal x86_64 Compiling PigeonHTTPClient.swift (in target 'PigeonKit' from project 'PigeonKit')

Copy <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonKit.swiftmodule/arm64-apple-ios-simulator.swiftmodule <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.swiftmodule (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/Packages/PigeonKit
    builtin-copy -exclude .DS_Store -exclude CVS -exclude .svn -exclude .git -exclude .hg -resolve-src-symlinks -rename <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.swiftmodule <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonKit.swiftmodule/arm64-apple-ios-simulator.swiftmodule

Copy <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonKit.swiftmodule/arm64-apple-ios-simulator.abi.json <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.abi.json (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/Packages/PigeonKit
    builtin-copy -exclude .DS_Store -exclude CVS -exclude .svn -exclude .git -exclude .hg -resolve-src-symlinks -rename <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.abi.json <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonKit.swiftmodule/arm64-apple-ios-simulator.abi.json

Copy <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonKit.swiftmodule/x86_64-apple-ios-simulator.swiftmodule <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit.swiftmodule (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/Packages/PigeonKit
    builtin-copy -exclude .DS_Store -exclude CVS -exclude .svn -exclude .git -exclude .hg -resolve-src-symlinks -rename <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit.swiftmodule <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonKit.swiftmodule/x86_64-apple-ios-simulator.swiftmodule

Copy <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonKit.swiftmodule/x86_64-apple-ios-simulator.abi.json <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit.abi.json (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/Packages/PigeonKit
    builtin-copy -exclude .DS_Store -exclude CVS -exclude .svn -exclude .git -exclude .hg -resolve-src-symlinks -rename <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit.abi.json <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonKit.swiftmodule/x86_64-apple-ios-simulator.abi.json

Copy <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonKit.swiftmodule/Project/x86_64-apple-ios-simulator.swiftsourceinfo <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit.swiftsourceinfo (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/Packages/PigeonKit
    builtin-copy -exclude .DS_Store -exclude CVS -exclude .svn -exclude .git -exclude .hg -resolve-src-symlinks -rename <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit.swiftsourceinfo <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonKit.swiftmodule/Project/x86_64-apple-ios-simulator.swiftsourceinfo

SwiftCompile normal arm64 Compiling\ QuotaView.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/QuotaView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/QuotaView.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile QuotaView.swift

SwiftDriverJobDiscovery normal x86_64 Compiling QuotaView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 Compiling\ Components.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/Components.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/Components.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile Components.swift

SwiftDriver PigeonApp normal arm64 com.apple.xcode.tools.swift.compiler (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    builtin-SwiftDriver -- /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/swiftc -module-name PigeonApp -Onone @<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp.SwiftFileList -DDEBUG -enable-bare-slash-regex -enable-experimental-feature DebugDescriptionMacro -sdk /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk -target arm64-apple-ios17.0-simulator -g -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -Xfrontend -serialize-debugging-options -enable-testing -index-store-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Index.noindex/DataStore -Xcc -D_LIBCPP_HARDENING_MODE\=_LIBCPP_HARDENING_MODE_DEBUG -swift-version 5 -I <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PackageFrameworks -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -emit-localized-strings -emit-localized-strings-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64 -c -j10 -enable-batch-mode -incremental -Xcc -ivfsstatcache -Xcc <HOME>/Library/Developer/Xcode/DerivedData/SDKStatCaches.noindex/iphonesimulator27.3-24C60-9839732bbbaeb55941afa31d70fd75ba7039310f09529eea304b1d109e615e34.sdkstatcache -output-file-map <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp-OutputFileMap.json -save-temps -no-color-diagnostics -explicit-module-build -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/SwiftExplicitPrecompiledModules -clang-scanner-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -sdk-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/SDKExplicitPrecompiledModules -emit-dependencies -emit-module -emit-module-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp.swiftmodule -serialize-diagnostics -dependency-scan-serialize-diagnostics-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp-dependency-scan.dia -validate-clang-modules-once -clang-build-session-file <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex/Session.modulevalidation -Xcc -fmodules-prune-interval\=86400 -Xcc -fmodules-prune-after\=345600 -emit-const-values -const-gather-protocols-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp_const_extract_protocols.json -Xcc -iquote -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-generated-files.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-own-target-headers.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-all-non-framework-target-headers.hmap -Xcc -ivfsoverlay -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp-78c1f386e61e5f8fde60462a452910b7-VFS-iphonesimulator/all-product-headers.yaml -Xcc -iquote -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-project-headers.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/include -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/DerivedSources-normal/arm64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/DerivedSources/arm64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/DerivedSources -Xcc -DDEBUG\=1 -emit-objc-header -emit-objc-header-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp-Swift.h -working-directory <REPO>/apple/PigeonApp -experimental-emit-module-separately -disable-cmo

SwiftDriverJobDiscovery normal arm64 Compiling PigeonRootView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftDriver PigeonApp normal x86_64 com.apple.xcode.tools.swift.compiler (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    builtin-SwiftDriver -- /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/swiftc -module-name PigeonApp -Onone @<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp.SwiftFileList -DDEBUG -enable-bare-slash-regex -enable-experimental-feature DebugDescriptionMacro -sdk /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk -target x86_64-apple-ios17.0-simulator -g -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -Xfrontend -serialize-debugging-options -enable-testing -index-store-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Index.noindex/DataStore -Xcc -D_LIBCPP_HARDENING_MODE\=_LIBCPP_HARDENING_MODE_DEBUG -swift-version 5 -I <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PackageFrameworks -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -emit-localized-strings -emit-localized-strings-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64 -c -j10 -enable-batch-mode -incremental -Xcc -ivfsstatcache -Xcc <HOME>/Library/Developer/Xcode/DerivedData/SDKStatCaches.noindex/iphonesimulator27.3-24C60-9839732bbbaeb55941afa31d70fd75ba7039310f09529eea304b1d109e615e34.sdkstatcache -output-file-map <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp-OutputFileMap.json -save-temps -no-color-diagnostics -explicit-module-build -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/SwiftExplicitPrecompiledModules -clang-scanner-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -sdk-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/SDKExplicitPrecompiledModules -emit-dependencies -emit-module -emit-module-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp.swiftmodule -serialize-diagnostics -dependency-scan-serialize-diagnostics-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp-dependency-scan.dia -validate-clang-modules-once -clang-build-session-file <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex/Session.modulevalidation -Xcc -fmodules-prune-interval\=86400 -Xcc -fmodules-prune-after\=345600 -emit-const-values -const-gather-protocols-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp_const_extract_protocols.json -Xcc -iquote -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-generated-files.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-own-target-headers.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-all-non-framework-target-headers.hmap -Xcc -ivfsoverlay -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp-78c1f386e61e5f8fde60462a452910b7-VFS-iphonesimulator/all-product-headers.yaml -Xcc -iquote -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-project-headers.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/include -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/DerivedSources-normal/x86_64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/DerivedSources/x86_64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/DerivedSources -Xcc -DDEBUG\=1 -emit-objc-header -emit-objc-header-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp-Swift.h -working-directory <REPO>/apple/PigeonApp -experimental-emit-module-separately -disable-cmo

SwiftDriverJobDiscovery normal x86_64 Compiling Components.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 Compiling\ GateCardView.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/GateCardView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/GateCardView.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile GateCardView.swift

SwiftDriverJobDiscovery normal x86_64 Compiling MissionListView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 Compiling\ PairingConnectionView.swift <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/PairingConnectionView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 <REPO>/apple/Packages/PigeonKit/Sources/PigeonKit/UI/PairingConnectionView.swift (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-SwiftPerFileCompile PairingConnectionView.swift

SwiftEmitModule normal arm64 Emitting\ module\ for\ PigeonApp (in target 'PigeonApp' from project 'PigeonApp')

SwiftCompile normal arm64 (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    

SwiftEmitModule normal x86_64 Emitting\ module\ for\ PigeonApp (in target 'PigeonApp' from project 'PigeonApp')

SwiftCompile normal x86_64 (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    

SwiftDriverJobDiscovery normal x86_64 Compiling PairingConnectionView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal x86_64 Compiling\ PigeonAPNsBridge.swift <REPO>/apple/PigeonApp/Shared/PigeonAPNsBridge.swift (in target 'PigeonApp' from project 'PigeonApp')

SwiftCompile normal x86_64 <REPO>/apple/PigeonApp/Shared/PigeonAPNsBridge.swift (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    builtin-SwiftPerFileCompile PigeonAPNsBridge.swift

SwiftDriverJobDiscovery normal arm64 Compiling QuotaView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftDriverJobDiscovery normal arm64 Compiling Components.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftCompile normal arm64 Compiling\ PigeonApp.swift <REPO>/apple/PigeonApp/Shared/PigeonApp.swift (in target 'PigeonApp' from project 'PigeonApp')

SwiftCompile normal arm64 <REPO>/apple/PigeonApp/Shared/PigeonApp.swift (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    builtin-SwiftPerFileCompile PigeonApp.swift

SwiftCompile normal x86_64 Compiling\ PigeonApp.swift <REPO>/apple/PigeonApp/Shared/PigeonApp.swift (in target 'PigeonApp' from project 'PigeonApp')

SwiftCompile normal x86_64 <REPO>/apple/PigeonApp/Shared/PigeonApp.swift (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    builtin-SwiftPerFileCompile PigeonApp.swift

SwiftDriverJobDiscovery normal arm64 Emitting module for PigeonApp (in target 'PigeonApp' from project 'PigeonApp')

SwiftDriver\ Compilation\ Requirements PigeonApp normal arm64 com.apple.xcode.tools.swift.compiler (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    builtin-Swift-Compilation-Requirements -- /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/swiftc -module-name PigeonApp -Onone @<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp.SwiftFileList -DDEBUG -enable-bare-slash-regex -enable-experimental-feature DebugDescriptionMacro -sdk /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk -target arm64-apple-ios17.0-simulator -g -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -Xfrontend -serialize-debugging-options -enable-testing -index-store-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Index.noindex/DataStore -Xcc -D_LIBCPP_HARDENING_MODE\=_LIBCPP_HARDENING_MODE_DEBUG -swift-version 5 -I <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PackageFrameworks -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -emit-localized-strings -emit-localized-strings-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64 -c -j10 -enable-batch-mode -incremental -Xcc -ivfsstatcache -Xcc <HOME>/Library/Developer/Xcode/DerivedData/SDKStatCaches.noindex/iphonesimulator27.3-24C60-9839732bbbaeb55941afa31d70fd75ba7039310f09529eea304b1d109e615e34.sdkstatcache -output-file-map <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp-OutputFileMap.json -save-temps -no-color-diagnostics -explicit-module-build -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/SwiftExplicitPrecompiledModules -clang-scanner-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -sdk-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/SDKExplicitPrecompiledModules -emit-dependencies -emit-module -emit-module-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp.swiftmodule -serialize-diagnostics -dependency-scan-serialize-diagnostics-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp-dependency-scan.dia -validate-clang-modules-once -clang-build-session-file <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex/Session.modulevalidation -Xcc -fmodules-prune-interval\=86400 -Xcc -fmodules-prune-after\=345600 -emit-const-values -const-gather-protocols-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp_const_extract_protocols.json -Xcc -iquote -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-generated-files.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-own-target-headers.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-all-non-framework-target-headers.hmap -Xcc -ivfsoverlay -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp-78c1f386e61e5f8fde60462a452910b7-VFS-iphonesimulator/all-product-headers.yaml -Xcc -iquote -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-project-headers.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/include -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/DerivedSources-normal/arm64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/DerivedSources/arm64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/DerivedSources -Xcc -DDEBUG\=1 -emit-objc-header -emit-objc-header-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp-Swift.h -working-directory <REPO>/apple/PigeonApp -experimental-emit-module-separately -disable-cmo

SwiftCompile normal arm64 Compiling\ PigeonAPNsBridge.swift <REPO>/apple/PigeonApp/Shared/PigeonAPNsBridge.swift (in target 'PigeonApp' from project 'PigeonApp')

SwiftCompile normal arm64 <REPO>/apple/PigeonApp/Shared/PigeonAPNsBridge.swift (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    builtin-SwiftPerFileCompile PigeonAPNsBridge.swift

Copy <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonApp.swiftmodule/Project/arm64-apple-ios-simulator.swiftsourceinfo <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp.swiftsourceinfo (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    builtin-copy -exclude .DS_Store -exclude CVS -exclude .svn -exclude .git -exclude .hg -resolve-src-symlinks -rename <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp.swiftsourceinfo <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonApp.swiftmodule/Project/arm64-apple-ios-simulator.swiftsourceinfo

SwiftDriverJobDiscovery normal x86_64 Compiling MissionChatView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftDriverJobDiscovery normal x86_64 Emitting module for PigeonApp (in target 'PigeonApp' from project 'PigeonApp')

SwiftDriver\ Compilation\ Requirements PigeonApp normal x86_64 com.apple.xcode.tools.swift.compiler (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    builtin-Swift-Compilation-Requirements -- /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/swiftc -module-name PigeonApp -Onone @<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp.SwiftFileList -DDEBUG -enable-bare-slash-regex -enable-experimental-feature DebugDescriptionMacro -sdk /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk -target x86_64-apple-ios17.0-simulator -g -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -Xfrontend -serialize-debugging-options -enable-testing -index-store-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Index.noindex/DataStore -Xcc -D_LIBCPP_HARDENING_MODE\=_LIBCPP_HARDENING_MODE_DEBUG -swift-version 5 -I <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PackageFrameworks -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -emit-localized-strings -emit-localized-strings-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64 -c -j10 -enable-batch-mode -incremental -Xcc -ivfsstatcache -Xcc <HOME>/Library/Developer/Xcode/DerivedData/SDKStatCaches.noindex/iphonesimulator27.3-24C60-9839732bbbaeb55941afa31d70fd75ba7039310f09529eea304b1d109e615e34.sdkstatcache -output-file-map <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp-OutputFileMap.json -save-temps -no-color-diagnostics -explicit-module-build -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/SwiftExplicitPrecompiledModules -clang-scanner-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -sdk-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/SDKExplicitPrecompiledModules -emit-dependencies -emit-module -emit-module-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp.swiftmodule -serialize-diagnostics -dependency-scan-serialize-diagnostics-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp-dependency-scan.dia -validate-clang-modules-once -clang-build-session-file <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex/Session.modulevalidation -Xcc -fmodules-prune-interval\=86400 -Xcc -fmodules-prune-after\=345600 -emit-const-values -const-gather-protocols-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp_const_extract_protocols.json -Xcc -iquote -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-generated-files.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-own-target-headers.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-all-non-framework-target-headers.hmap -Xcc -ivfsoverlay -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp-78c1f386e61e5f8fde60462a452910b7-VFS-iphonesimulator/all-product-headers.yaml -Xcc -iquote -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-project-headers.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/include -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/DerivedSources-normal/x86_64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/DerivedSources/x86_64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/DerivedSources -Xcc -DDEBUG\=1 -emit-objc-header -emit-objc-header-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp-Swift.h -working-directory <REPO>/apple/PigeonApp -experimental-emit-module-separately -disable-cmo

Copy <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonApp.swiftmodule/arm64-apple-ios-simulator.abi.json <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp.abi.json (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    builtin-copy -exclude .DS_Store -exclude CVS -exclude .svn -exclude .git -exclude .hg -resolve-src-symlinks -rename <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp.abi.json <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonApp.swiftmodule/arm64-apple-ios-simulator.abi.json

Copy <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonApp.swiftmodule/x86_64-apple-ios-simulator.abi.json <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp.abi.json (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    builtin-copy -exclude .DS_Store -exclude CVS -exclude .svn -exclude .git -exclude .hg -resolve-src-symlinks -rename <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp.abi.json <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonApp.swiftmodule/x86_64-apple-ios-simulator.abi.json

Copy <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonApp.swiftmodule/Project/x86_64-apple-ios-simulator.swiftsourceinfo <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp.swiftsourceinfo (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    builtin-copy -exclude .DS_Store -exclude CVS -exclude .svn -exclude .git -exclude .hg -resolve-src-symlinks -rename <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp.swiftsourceinfo <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonApp.swiftmodule/Project/x86_64-apple-ios-simulator.swiftsourceinfo

SwiftDriverJobDiscovery normal x86_64 Compiling PigeonAPNsBridge.swift (in target 'PigeonApp' from project 'PigeonApp')

SwiftDriverJobDiscovery normal arm64 Compiling PigeonApp.swift (in target 'PigeonApp' from project 'PigeonApp')

SwiftDriverJobDiscovery normal x86_64 Compiling ArtifactPreviewSheet.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftDriverJobDiscovery normal x86_64 Compiling PigeonApp.swift (in target 'PigeonApp' from project 'PigeonApp')

SwiftDriver\ Compilation PigeonApp normal x86_64 com.apple.xcode.tools.swift.compiler (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    builtin-Swift-Compilation -- /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/swiftc -module-name PigeonApp -Onone @<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp.SwiftFileList -DDEBUG -enable-bare-slash-regex -enable-experimental-feature DebugDescriptionMacro -sdk /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk -target x86_64-apple-ios17.0-simulator -g -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -Xfrontend -serialize-debugging-options -enable-testing -index-store-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Index.noindex/DataStore -Xcc -D_LIBCPP_HARDENING_MODE\=_LIBCPP_HARDENING_MODE_DEBUG -swift-version 5 -I <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PackageFrameworks -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -emit-localized-strings -emit-localized-strings-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64 -c -j10 -enable-batch-mode -incremental -Xcc -ivfsstatcache -Xcc <HOME>/Library/Developer/Xcode/DerivedData/SDKStatCaches.noindex/iphonesimulator27.3-24C60-9839732bbbaeb55941afa31d70fd75ba7039310f09529eea304b1d109e615e34.sdkstatcache -output-file-map <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp-OutputFileMap.json -save-temps -no-color-diagnostics -explicit-module-build -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/SwiftExplicitPrecompiledModules -clang-scanner-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -sdk-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/SDKExplicitPrecompiledModules -emit-dependencies -emit-module -emit-module-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp.swiftmodule -serialize-diagnostics -dependency-scan-serialize-diagnostics-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp-dependency-scan.dia -validate-clang-modules-once -clang-build-session-file <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex/Session.modulevalidation -Xcc -fmodules-prune-interval\=86400 -Xcc -fmodules-prune-after\=345600 -emit-const-values -const-gather-protocols-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp_const_extract_protocols.json -Xcc -iquote -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-generated-files.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-own-target-headers.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-all-non-framework-target-headers.hmap -Xcc -ivfsoverlay -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp-78c1f386e61e5f8fde60462a452910b7-VFS-iphonesimulator/all-product-headers.yaml -Xcc -iquote -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-project-headers.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/include -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/DerivedSources-normal/x86_64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/DerivedSources/x86_64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/DerivedSources -Xcc -DDEBUG\=1 -emit-objc-header -emit-objc-header-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp-Swift.h -working-directory <REPO>/apple/PigeonApp -experimental-emit-module-separately -disable-cmo

SwiftDriverJobDiscovery normal arm64 Compiling PigeonAPNsBridge.swift (in target 'PigeonApp' from project 'PigeonApp')

SwiftDriver\ Compilation PigeonApp normal arm64 com.apple.xcode.tools.swift.compiler (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    builtin-Swift-Compilation -- /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/swiftc -module-name PigeonApp -Onone @<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp.SwiftFileList -DDEBUG -enable-bare-slash-regex -enable-experimental-feature DebugDescriptionMacro -sdk /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk -target arm64-apple-ios17.0-simulator -g -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -Xfrontend -serialize-debugging-options -enable-testing -index-store-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Index.noindex/DataStore -Xcc -D_LIBCPP_HARDENING_MODE\=_LIBCPP_HARDENING_MODE_DEBUG -swift-version 5 -I <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PackageFrameworks -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -emit-localized-strings -emit-localized-strings-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64 -c -j10 -enable-batch-mode -incremental -Xcc -ivfsstatcache -Xcc <HOME>/Library/Developer/Xcode/DerivedData/SDKStatCaches.noindex/iphonesimulator27.3-24C60-9839732bbbaeb55941afa31d70fd75ba7039310f09529eea304b1d109e615e34.sdkstatcache -output-file-map <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp-OutputFileMap.json -save-temps -no-color-diagnostics -explicit-module-build -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/SwiftExplicitPrecompiledModules -clang-scanner-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -sdk-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/SDKExplicitPrecompiledModules -emit-dependencies -emit-module -emit-module-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp.swiftmodule -serialize-diagnostics -dependency-scan-serialize-diagnostics-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp-dependency-scan.dia -validate-clang-modules-once -clang-build-session-file <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex/Session.modulevalidation -Xcc -fmodules-prune-interval\=86400 -Xcc -fmodules-prune-after\=345600 -emit-const-values -const-gather-protocols-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp_const_extract_protocols.json -Xcc -iquote -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-generated-files.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-own-target-headers.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-all-non-framework-target-headers.hmap -Xcc -ivfsoverlay -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp-78c1f386e61e5f8fde60462a452910b7-VFS-iphonesimulator/all-product-headers.yaml -Xcc -iquote -Xcc <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-project-headers.hmap -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/include -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/DerivedSources-normal/arm64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/DerivedSources/arm64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/DerivedSources -Xcc -DDEBUG\=1 -emit-objc-header -emit-objc-header-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp-Swift.h -working-directory <REPO>/apple/PigeonApp -experimental-emit-module-separately -disable-cmo

SwiftDriverJobDiscovery normal arm64 Compiling ArtifactPreviewSheet.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftDriverJobDiscovery normal x86_64 Compiling GateCardView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftDriver\ Compilation PigeonKit normal x86_64 com.apple.xcode.tools.swift.compiler (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-Swift-Compilation -- /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/swiftc -parse-as-library -module-name PigeonKit -Onone @<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit.SwiftFileList -DSWIFT_PACKAGE -DDEBUG -DSWIFT_MODULE_RESOURCE_BUNDLE_UNAVAILABLE -DXcode -plugin-path /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/lib/swift/host/plugins/testing -enable-experimental-feature DebugDescriptionMacro -sdk /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk -target x86_64-apple-ios17.0-simulator -g -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -Xfrontend -serialize-debugging-options -enable-testing -index-store-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Index.noindex/DataStore -Xcc -D_LIBCPP_HARDENING_MODE\=_LIBCPP_HARDENING_MODE_DEBUG -swift-version 5 -I <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -Isystem /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/usr/lib -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -F /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/Library/Frameworks -F /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk/Developer/Library/Frameworks -c -j10 -enable-batch-mode -incremental -Xcc -ivfsstatcache -Xcc <HOME>/Library/Developer/Xcode/DerivedData/SDKStatCaches.noindex/iphonesimulator27.3-24C60-9839732bbbaeb55941afa31d70fd75ba7039310f09529eea304b1d109e615e34.sdkstatcache -output-file-map <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit-OutputFileMap.json -save-temps -no-color-diagnostics -explicit-module-build -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/SwiftExplicitPrecompiledModules -clang-scanner-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -sdk-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/SDKExplicitPrecompiledModules -emit-dependencies -emit-module -emit-module-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit.swiftmodule -serialize-diagnostics -dependency-scan-serialize-diagnostics-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit-dependency-scan.dia -validate-clang-modules-once -clang-build-session-file <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex/Session.modulevalidation -Xcc -fmodules-prune-interval\=86400 -Xcc -fmodules-prune-after\=345600 -package-name pigeonkit -emit-const-values -const-gather-protocols-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit_const_extract_protocols.json -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/include -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/DerivedSources-normal/x86_64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/DerivedSources/x86_64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/DerivedSources -Xcc -DSWIFT_PACKAGE -Xcc -DDEBUG\=1 -emit-objc-header -emit-objc-header-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit-Swift.h -working-directory <REPO>/apple/PigeonApp/PigeonApp.xcodeproj -experimental-emit-module-separately -disable-cmo

Ld <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/Binary/PigeonKit.o normal x86_64 (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/Packages/PigeonKit
    /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/clang -Xlinker -reproducible -target x86_64-apple-ios17.0-simulator -r -isysroot /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk -O0 -Xlinker -no_warn_duplicate_libraries -F<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/EagerLinkingTBDs/Debug-iphonesimulator -F<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -iframework /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/Library/Frameworks -iframework /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk/Developer/Library/Frameworks -filelist <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit.LinkFileList -nostdlib -Xlinker -object_path_lto -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit_lto.o -Xlinker -no_deduplicate -Xlinker -objc_abi_version -Xlinker 2 -Xlinker -dependency_info -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit_dependency_info.dat -fobjc-link-runtime -L/Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/lib/swift/iphonesimulator -L/usr/lib/swift -Xlinker -add_ast_path -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit.swiftmodule -o <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/Binary/PigeonKit.o

SwiftDriverJobDiscovery normal arm64 Compiling PairingConnectionView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftDriverJobDiscovery normal arm64 Compiling GateCardView.swift (in target 'PigeonKit' from project 'PigeonKit')

SwiftDriver\ Compilation PigeonKit normal arm64 com.apple.xcode.tools.swift.compiler (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/PigeonApp/PigeonApp.xcodeproj
    builtin-Swift-Compilation -- /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/swiftc -parse-as-library -module-name PigeonKit -Onone @<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.SwiftFileList -DSWIFT_PACKAGE -DDEBUG -DSWIFT_MODULE_RESOURCE_BUNDLE_UNAVAILABLE -DXcode -plugin-path /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/lib/swift/host/plugins/testing -enable-experimental-feature DebugDescriptionMacro -sdk /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk -target arm64-apple-ios17.0-simulator -g -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -Xfrontend -serialize-debugging-options -enable-testing -index-store-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Index.noindex/DataStore -Xcc -D_LIBCPP_HARDENING_MODE\=_LIBCPP_HARDENING_MODE_DEBUG -swift-version 5 -I <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -Isystem /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/usr/lib -F <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -F /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/Library/Frameworks -F /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk/Developer/Library/Frameworks -c -j10 -enable-batch-mode -incremental -Xcc -ivfsstatcache -Xcc <HOME>/Library/Developer/Xcode/DerivedData/SDKStatCaches.noindex/iphonesimulator27.3-24C60-9839732bbbaeb55941afa31d70fd75ba7039310f09529eea304b1d109e615e34.sdkstatcache -output-file-map <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit-OutputFileMap.json -save-temps -no-color-diagnostics -explicit-module-build -module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/SwiftExplicitPrecompiledModules -clang-scanner-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex -sdk-module-cache-path <HOME>/Library/Developer/Xcode/DerivedData/SDKExplicitPrecompiledModules -emit-dependencies -emit-module -emit-module-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.swiftmodule -serialize-diagnostics -dependency-scan-serialize-diagnostics-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit-dependency-scan.dia -validate-clang-modules-once -clang-build-session-file <HOME>/Library/Developer/Xcode/DerivedData/ModuleCache.noindex/Session.modulevalidation -Xcc -fmodules-prune-interval\=86400 -Xcc -fmodules-prune-after\=345600 -package-name pigeonkit -emit-const-values -const-gather-protocols-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit_const_extract_protocols.json -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/include -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/DerivedSources-normal/arm64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/DerivedSources/arm64 -Xcc -I<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/DerivedSources -Xcc -DSWIFT_PACKAGE -Xcc -DDEBUG\=1 -emit-objc-header -emit-objc-header-path <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit-Swift.h -working-directory <REPO>/apple/PigeonApp/PigeonApp.xcodeproj -experimental-emit-module-separately -disable-cmo

Ld <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/Binary/PigeonKit.o normal arm64 (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/Packages/PigeonKit
    /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/clang -Xlinker -reproducible -target arm64-apple-ios17.0-simulator -r -isysroot /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk -O0 -Xlinker -no_warn_duplicate_libraries -F<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/EagerLinkingTBDs/Debug-iphonesimulator -F<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -iframework /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/Library/Frameworks -iframework /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk/Developer/Library/Frameworks -filelist <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.LinkFileList -nostdlib -Xlinker -object_path_lto -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit_lto.o -Xlinker -no_deduplicate -Xlinker -objc_abi_version -Xlinker 2 -Xlinker -dependency_info -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit_dependency_info.dat -fobjc-link-runtime -L/Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/lib/swift/iphonesimulator -L/usr/lib/swift -Xlinker -add_ast_path -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.swiftmodule -o <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/Binary/PigeonKit.o

CreateUniversalBinary <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonKit.o normal arm64\ x86_64 (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/Packages/PigeonKit
    /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/lipo -create <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/Binary/PigeonKit.o <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/Binary/PigeonKit.o -output <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonKit.o

ExtractAppIntentsMetadata (in target 'PigeonKit' from project 'PigeonKit')
    cd <REPO>/apple/Packages/PigeonKit
    /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/appintentsmetadataprocessor --toolchain-dir /var/run/com.apple.security.cryptexd/mnt/com.apple.MobileAsset.MetalToolchain-v27.3.47.0.Ma7Kim/Metal.xctoolchain --module-name PigeonKit --sdk-root /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk --xcode-version 27C47 --platform-family iOS --deployment-target 17.0 --bundle-identifier pigeonkit.PigeonKit --output <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonKit.appintents --target-triple arm64-apple-ios17.0-simulator --target-triple x86_64-apple-ios17.0-simulator --binary-file <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonKit.o --dependency-file <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit_dependency_info.dat --dependency-file <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit_dependency_info.dat --stringsdata-file <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/ExtractedAppShortcutsMetadata.stringsdata --stringsdata-file <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/ExtractedAppShortcutsMetadata.stringsdata --source-file-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.SwiftFileList --source-file-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit.SwiftFileList --metadata-file-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/PigeonKit.DependencyMetadataFileList --static-metadata-file-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/PigeonKit.DependencyStaticMetadataFileList --swift-const-vals-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/arm64/PigeonKit.SwiftConstValuesFileList --swift-const-vals-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonKit.build/Debug-iphonesimulator/PigeonKit-t.build/Objects-normal/x86_64/PigeonKit.SwiftConstValuesFileList --force --compile-time-extraction --deployment-aware-processing --no-app-shortcuts-localization
2026-12-25 15:54:25.078 appintentsmetadataprocessor[19361:6153490] Starting App Intents metadata extraction
2026-12-25 15:54:25.130 appintentsmetadataprocessor[19361:6153490] Extracted no relevant App Intents symbols, skipping writing output

Ld <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/Binary/PigeonApp.debug.dylib normal x86_64 (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/clang -Xlinker -reproducible -target x86_64-apple-ios17.0-simulator -dynamiclib -isysroot /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk -O0 -Xlinker -no_warn_duplicate_libraries -L<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/EagerLinkingTBDs/Debug-iphonesimulator -L<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -F<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/EagerLinkingTBDs/Debug-iphonesimulator -F<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PackageFrameworks -F<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -filelist <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp.LinkFileList -install_name @rpath/PigeonApp.debug.dylib -Xlinker -rpath -Xlinker /usr/lib/swift -Xlinker -rpath -Xlinker @loader_path -Xlinker -rpath -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PackageFrameworks -Xlinker -rpath -Xlinker @executable_path/Frameworks -Xlinker -rpath -Xlinker @loader_path/Frameworks -Xlinker -dead_strip -Xlinker -object_path_lto -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp_lto.o -rdynamic -Xlinker -no_deduplicate -Xlinker -objc_abi_version -Xlinker 2 -Xlinker -dependency_info -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp_dependency_info.dat -fobjc-link-runtime -L/Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/lib/swift/iphonesimulator -L/usr/lib/swift -Xlinker -add_ast_path -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp.swiftmodule -Xlinker -alias -Xlinker _main -Xlinker ___debug_main_executable_dylib_entry_point -o <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/Binary/PigeonApp.debug.dylib

Ld <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/Binary/PigeonApp.debug.dylib normal arm64 (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/clang -Xlinker -reproducible -target arm64-apple-ios17.0-simulator -dynamiclib -isysroot /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk -O0 -Xlinker -no_warn_duplicate_libraries -L<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/EagerLinkingTBDs/Debug-iphonesimulator -L<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -F<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/EagerLinkingTBDs/Debug-iphonesimulator -F<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PackageFrameworks -F<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -filelist <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp.LinkFileList -install_name @rpath/PigeonApp.debug.dylib -Xlinker -rpath -Xlinker /usr/lib/swift -Xlinker -rpath -Xlinker @loader_path -Xlinker -rpath -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PackageFrameworks -Xlinker -rpath -Xlinker @executable_path/Frameworks -Xlinker -rpath -Xlinker @loader_path/Frameworks -Xlinker -dead_strip -Xlinker -object_path_lto -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp_lto.o -rdynamic -Xlinker -no_deduplicate -Xlinker -objc_abi_version -Xlinker 2 -Xlinker -dependency_info -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp_dependency_info.dat -fobjc-link-runtime -L/Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/lib/swift/iphonesimulator -L/usr/lib/swift -Xlinker -add_ast_path -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp.swiftmodule -Xlinker -alias -Xlinker _main -Xlinker ___debug_main_executable_dylib_entry_point -o <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/Binary/PigeonApp.debug.dylib

ConstructStubExecutorLinkFileList <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-ExecutorLinkFileList-normal-x86_64.txt (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    construct-stub-executor-link-file-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/Binary/PigeonApp.debug.dylib /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/usr/lib/libPreviewsJITStubExecutor_no_swift_entry_point.a /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/usr/lib/libPreviewsJITStubExecutor.a --output <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-ExecutorLinkFileList-normal-x86_64.txt
note: Using stub executor library with Swift entry point. (in target 'PigeonApp' from project 'PigeonApp')

CreateUniversalBinary <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonApp.app/PigeonApp.debug.dylib normal arm64\ x86_64 (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/lipo -create <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/Binary/PigeonApp.debug.dylib <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/Binary/PigeonApp.debug.dylib -output <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonApp.app/PigeonApp.debug.dylib

ConstructStubExecutorLinkFileList <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-ExecutorLinkFileList-normal-arm64.txt (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    construct-stub-executor-link-file-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/Binary/PigeonApp.debug.dylib /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/usr/lib/libPreviewsJITStubExecutor_no_swift_entry_point.a /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/usr/lib/libPreviewsJITStubExecutor.a --output <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-ExecutorLinkFileList-normal-arm64.txt
note: Using stub executor library with Swift entry point. (in target 'PigeonApp' from project 'PigeonApp')

Ld <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/Binary/PigeonApp normal x86_64 (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/clang -Xlinker -reproducible -target x86_64-apple-ios17.0-simulator -isysroot /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk -O0 -Xlinker -no_warn_duplicate_libraries -L<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -F<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PackageFrameworks -F<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -Xlinker -rpath -Xlinker @executable_path -Xlinker -rpath -Xlinker @loader_path -Xlinker -rpath -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PackageFrameworks -Xlinker -rpath -Xlinker @executable_path/Frameworks -Xlinker -rpath -Xlinker @loader_path/Frameworks -rdynamic -Xlinker -no_deduplicate -Xlinker -objc_abi_version -Xlinker 2 -e ___debug_blank_executor_main -Xlinker -sectcreate -Xlinker __TEXT -Xlinker __debug_dylib -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-DebugDylibPath-normal-x86_64.txt -Xlinker -sectcreate -Xlinker __TEXT -Xlinker __debug_instlnm -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-DebugDylibInstallName-normal-x86_64.txt -Xlinker -filelist -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-ExecutorLinkFileList-normal-x86_64.txt <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/Binary/PigeonApp.debug.dylib -o <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/Binary/PigeonApp

Ld <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/Binary/PigeonApp normal arm64 (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/clang -Xlinker -reproducible -target arm64-apple-ios17.0-simulator -isysroot /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk -O0 -Xlinker -no_warn_duplicate_libraries -L<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -F<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PackageFrameworks -F<HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator -Xlinker -rpath -Xlinker @executable_path -Xlinker -rpath -Xlinker @loader_path -Xlinker -rpath -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PackageFrameworks -Xlinker -rpath -Xlinker @executable_path/Frameworks -Xlinker -rpath -Xlinker @loader_path/Frameworks -rdynamic -Xlinker -no_deduplicate -Xlinker -objc_abi_version -Xlinker 2 -e ___debug_blank_executor_main -Xlinker -sectcreate -Xlinker __TEXT -Xlinker __debug_dylib -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-DebugDylibPath-normal-arm64.txt -Xlinker -sectcreate -Xlinker __TEXT -Xlinker __debug_instlnm -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-DebugDylibInstallName-normal-arm64.txt -Xlinker -filelist -Xlinker <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp-ExecutorLinkFileList-normal-arm64.txt <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/Binary/PigeonApp.debug.dylib -o <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/Binary/PigeonApp

CreateUniversalBinary <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonApp.app/PigeonApp normal arm64\ x86_64 (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/lipo -create <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/Binary/PigeonApp <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/Binary/PigeonApp -output <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonApp.app/PigeonApp

ExtractAppIntentsMetadata (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/appintentsmetadataprocessor --toolchain-dir /var/run/com.apple.security.cryptexd/mnt/com.apple.MobileAsset.MetalToolchain-v27.3.47.0.Ma7Kim/Metal.xctoolchain --module-name PigeonApp --sdk-root /Applications/Xcode.app/Contents/Developer/Platforms/iPhoneSimulator.platform/Developer/SDKs/iPhoneSimulator27.3.sdk --xcode-version 27C47 --platform-family iOS --deployment-target 17.0 --bundle-identifier com.example.pigeon.app --output <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonApp.app --target-triple arm64-apple-ios17.0-simulator --target-triple x86_64-apple-ios17.0-simulator --binary-file <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonApp.app/PigeonApp --dependency-file <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp_dependency_info.dat --dependency-file <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp_dependency_info.dat --stringsdata-file <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/ExtractedAppShortcutsMetadata.stringsdata --stringsdata-file <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/ExtractedAppShortcutsMetadata.stringsdata --source-file-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp.SwiftFileList --source-file-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp.SwiftFileList --metadata-file-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp.DependencyMetadataFileList --static-metadata-file-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/PigeonApp.DependencyStaticMetadataFileList --swift-const-vals-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/arm64/PigeonApp.SwiftConstValuesFileList --swift-const-vals-list <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/Objects-normal/x86_64/PigeonApp.SwiftConstValuesFileList --compile-time-extraction --deployment-aware-processing --no-app-shortcuts-localization
2026-12-25 15:54:25.381 appintentsmetadataprocessor[19372:6153546] Starting App Intents metadata extraction
2026-12-25 15:54:25.382 appintentsmetadataprocessor[19372:6153546] warning: Metadata extraction skipped, no AppIntents.framework dependency found

CopySwiftLibs <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonApp.app (in target 'PigeonApp' from project 'PigeonApp')
    cd <REPO>/apple/PigeonApp
    builtin-swiftStdLibTool --copy --verbose --scan-executable <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonApp.app/PigeonApp.debug.dylib --scan-folder <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonApp.app/Frameworks --scan-folder <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonApp.app/PlugIns --scan-folder <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonApp.app/SystemExtensions --scan-folder <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonApp.app/Extensions --platform iphonesimulator --toolchain /var/run/com.apple.security.cryptexd/mnt/com.apple.MobileAsset.MetalToolchain-v27.3.47.0.Ma7Kim/Metal.xctoolchain --toolchain /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain --destination <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Products/Debug-iphonesimulator/PigeonApp.app/Frameworks --strip-bitcode --strip-bitcode-tool /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/bitcode_strip --emit-dependency-info <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/PigeonApp.build/Debug-iphonesimulator/PigeonApp.build/SwiftStdLibToolInputDependencies.dep --filter-for-swift-os --back-deploy-swift-span
Ignoring --strip-bitcode because --sign was not passed

PruneExplicitPrecompiledModules <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/ExplicitPrecompiledModules

PruneExplicitPrecompiledModules <HOME>/Library/Developer/Xcode/DerivedData/PigeonApp-ctphwkxpgdpyspfjuqqrcplsprsb/Build/Intermediates.noindex/SwiftExplicitPrecompiledModules

PruneExplicitPrecompiledModules <HOME>/Library/Developer/Xcode/DerivedData/SDKExplicitPrecompiledModules

** BUILD SUCCEEDED **

```

### 2.5 `git branch --show-current && git status --short && git log -3 --oneline`（exit 0）

`git status --short` 无输出（干净工作区）；原始输出：

```text
develop
1f3253b feat(wave3a): add SwiftUI dual-end PigeonKit and mission message history
8e275a0 docs(wave2): add sanitized acceptance handoff report
2446f3e feat(wave2): add dual-end sync API, pairing and native quota providers
```

说明：上面第 5 条命令的 `git log -3` 顶部为实现 commit `1f3253b`（随后本回执由
docs-only 提交收录；最终 `git log -1` 以实际仓库为准）。

## 3. 精确文件清单（42 个，全部在 Wave 3a 白名单内）

```text
M	.gitignore
A	apple/Config/Base.xcconfig
A	apple/Packages/PigeonKit/Package.swift
A	apple/Packages/PigeonKit/Sources/PigeonKit/Models/JSONValue.swift
A	apple/Packages/PigeonKit/Sources/PigeonKit/Models/MessageSemantics.swift
A	apple/Packages/PigeonKit/Sources/PigeonKit/Models/PigeonModels.swift
A	apple/Packages/PigeonKit/Sources/PigeonKit/Models/PigeonWSFrame.swift
A	apple/Packages/PigeonKit/Sources/PigeonKit/State/PigeonReducer.swift
A	apple/Packages/PigeonKit/Sources/PigeonKit/State/PigeonStore.swift
A	apple/Packages/PigeonKit/Sources/PigeonKit/State/QuotaPresentation.swift
A	apple/Packages/PigeonKit/Sources/PigeonKit/Storage/ConnectionProfileStore.swift
A	apple/Packages/PigeonKit/Sources/PigeonKit/Storage/TokenStore.swift
A	apple/Packages/PigeonKit/Sources/PigeonKit/Transport/PigeonHTTPClient.swift
A	apple/Packages/PigeonKit/Sources/PigeonKit/Transport/PigeonWSClient.swift
A	apple/Packages/PigeonKit/Sources/PigeonKit/UI/ArtifactPreviewSheet.swift
A	apple/Packages/PigeonKit/Sources/PigeonKit/UI/Components.swift
A	apple/Packages/PigeonKit/Sources/PigeonKit/UI/GateCardView.swift
A	apple/Packages/PigeonKit/Sources/PigeonKit/UI/MissionChatView.swift
A	apple/Packages/PigeonKit/Sources/PigeonKit/UI/MissionListView.swift
A	apple/Packages/PigeonKit/Sources/PigeonKit/UI/PairingConnectionView.swift
A	apple/Packages/PigeonKit/Sources/PigeonKit/UI/PigeonRootView.swift
A	apple/Packages/PigeonKit/Sources/PigeonKit/UI/QuotaView.swift
A	apple/Packages/PigeonKit/Tests/PigeonKitTests/IntegrationHarness.swift
A	apple/Packages/PigeonKit/Tests/PigeonKitTests/PigeonIntegrationTests.swift
A	apple/Packages/PigeonKit/Tests/PigeonKitTests/PigeonReducerTests.swift
A	apple/Packages/PigeonKit/Tests/PigeonKitTests/PigeonStoreTests.swift
A	apple/Packages/PigeonKit/Tests/PigeonKitTests/ProtocolContractTests.swift
A	apple/Packages/PigeonKit/Tests/PigeonKitTests/TestSupport.swift
A	apple/PigeonApp/PigeonApp.xcodeproj/project.pbxproj
A	apple/PigeonApp/PigeonApp.xcodeproj/project.xcworkspace/contents.xcworkspacedata
A	apple/PigeonApp/PigeonApp.xcodeproj/xcshareddata/xcschemes/PigeonApp.xcscheme
A	apple/PigeonApp/Shared/Assets.xcassets/AccentColor.colorset/Contents.json
A	apple/PigeonApp/Shared/Assets.xcassets/Contents.json
A	apple/PigeonApp/Shared/Info.plist
A	apple/PigeonApp/Shared/PigeonAPNsBridge.swift
A	apple/PigeonApp/Shared/PigeonApp.swift
A	docs/templates/tailscale-serve-and-signing.md
M	internal/api/api_test.go
M	internal/api/server.go
M	internal/archguard/archguard_test.go
M	internal/core/sync.go
M	internal/protocol/sync.go
```

- 暂存用显式文件路径清单（`/tmp/wave3a-stage.txt` 逐条 `git add -- <path>`），未使用
  `git add -A` / `git add .`；仅在 `develop` 本地提交，未 `git push`。
- 新增 `apple/Config/LocalSigning.xcconfig` 不入库（`.gitignore` 追加忽略）；`.gitignore`
  仅追加了要求的 4 行（`apple/Config/LocalSigning.xcconfig`、`.build/`、`DerivedData/`、
  `*.xcuserstate`）。
- `apple/Packages/PigeonKit/.build/` 与 Xcode DerivedData 构建产物均被忽略，不在清单内。

## 4. 实现摘要

### 4.1 Go 极小只读补丁

- `internal/protocol/sync.go`：新增 `MessageList`（`v`、`stream_id`、`mission_id`、`limit`、
  `high_water`、`has_more`、`messages`），消息仍复用现有 `MessageView` 冻结形状。
- `internal/core/sync.go`：新增 `Hub.ListMissionMessages(ctx, missionID, limit)`；新窗口为
  「最新 limit 条、按时间正序」。`limit` 1..500，调用方省略/0 时默认 100；mission 不存在
  返回 `NOT_FOUND`（404）；校验 `limit` 越界为 `INVALID_ARGUMENT`。`high_water` 与消息在
  同一读事务中取，方便客户端继续按 cursor 订阅 WS。`limit == 500` 边界用完整 DAO 列表精确
  计算 `has_more`，其余用 limit+1 探测。
- 读口只读：不追加 event、不改 rev、不触碰 `internal/store`（直接复用现有
  `store.ListMessagesByMissionLimit`）。
- 脱敏：`report.artifact` 的请求体会记录本机 staging 路径；消息读出时统一剥离
  `staged_path` 字段，避免把宿主路径经 HTTP 暴露给配对设备（并在 API 测试中验证）。
- `internal/api/server.go`：新增 `GET /v0/missions/{id}/messages?limit=100`，路由包裹在
  `s.authed(...)` 内；`limit` 非数字、<1、>500 返回 400 `INVALID_ARGUMENT`；mission 不存在
  由 core 映射为 404。
- `internal/api/api_test.go`：新增 `TestMissionMessagesReadOnlyAuthPaginationAndNotFound`
  覆盖无令牌/错令牌 401、默认 100、limit=3 尾部窗口、limit=500 全量、`has_more` 语义、
  时序稳定、空数组、400、404、405 只读、读取不推进 high_water、artifact body 不含
  `staged_path`。
- `internal/archguard/archguard_test.go`：
  - `/v0/missions/{id}/messages` 加入路由字面量守卫与 `s.authed(...)` 精确检查，路由总数
    阈值 8→9。
  - `TestWave2RedactionGuard` 扩展扫描 `apple/` 与 `docs/evidence/wave3a/`，新增
    `.swift/.xcconfig/.pbxproj/.xcscheme/.plist/.strings/.entitlements` 等扫描扩展名；跳过
    `.build/`、`DerivedData/`、`.swiftpm/`、`xcuserdata/` 构建产物。
  - 额外拒绝硬编码 10 位 Apple Team ID、非空 `DEVELOPMENT_TEAM = <10位ID>`、个人邮箱、
    硬件型号与本机用户名绝对路径（原有用户名/邮箱/硬件/金额规则继续生效；Swift 闭包
    shorthand 已改成显式闭包参数，避免被金额正则误报）。
  - 新增 `TestWave3aAppleBoundaries`：零外部 SPM 包（`Package.swift` 无 `.package(`）、
    `Base.xcconfig` 的 `DEVELOPMENT_TEAM` 为空 + `#include? "LocalSigning.xcconfig"` +
    中性默认 Bundle ID、`.gitignore` 4 个忽略项、`apple/` 下没有 `aps-environment` /
    `remote-notification` 等 Wave 3b Push 禁区。

### 4.2 `PigeonKit` 同源核心包（零第三方依赖）

目录 `apple/Packages/PigeonKit`（`Package.swift` 只声明 `PigeonKit` 库与本地测试 target，
`dependencies: []`；平台 macOS 14 / iOS 17；仅 Foundation/SwiftUI/Security/Combine 等系统框架）：

- **Models**：`PigeonSnapshot`、`SnapshotControl`、`MissionSnapshot`、`SessionSnapshot`、
  `GateSnapshot`（`mission_id` 可缺省的 GateView 反序列化）、`EventView`、`EventsBatch`、
  `ArtifactPreview`（`sha256` → `digest`、`preview_sha256` → `previewSHA256`）、
  `MessageView`/`MessageList`（新增读口）、设备/配对/命令/额度全套 Codable 模型；
  `JSONValue` 通用安全 JSON；WS 三帧 `hello / events / heartbeat` + `.unknown` 前向兼容；
  `question / plan / scope_change / risk` 四种 Gate 卡型与 `Card` 通用卡；
  report 的 artifact/progress/ready/done、dispatch 消息体与 `MessagePresentation` 文本回退。
- **Transport**：`PigeonHTTPClient` 覆盖 snapshot / events / messages / artifact preview /
  quotas / commands / stop / pair complete；所有认证请求带 `Authorization: Bearer`；
  `URLSessionConfiguration.ephemeral` + 空 `connectionProxyDictionary` + 禁 cookie/缓存
  （直连回环/私网，不继承系统代理）；非 2xx 统一解析 protocol `Error` 信封，**任何 401
  抛 `.unauthorized`**，`CommandResponse` 为非 ok 时映射为 `commandFailed(code,message,retryable)`。
  `PigeonWSClient` 用 `URLSessionWebSocketTask` 订阅 `/v0/events/ws?after=<cursor>`，
  `AsyncThrowingStream` 产出类型化帧，`cancel()` 可取消当前 socket/reader。
- **Storage**：`TokenStore` 协议 + `KeychainTokenStore`（`kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly`
  与 `kSecAttrSynchronizable = false`，显式禁用 iCloud 同步，不使用 UserDefaults/日志）+
  `InMemoryTokenStore`（测试用）；`ConnectionProfileStore` 只存非敏感 server URL 与设备
  显示元数据（`UserDefaultsProfileStore`/`InMemoryProfileStore`），**不接受 Token**。
- **State**：`PigeonState` + 纯函数 `PigeonReducer`：snapshot 应用、消息历史合并去重、
  按 `(seq)` 排序后按 `appliedSeqs` 精确去重、乱序 batch 按 seq 归并、`stream_id` 改变全部
  丢弃并报 `streamReset`、`gate.created/changed/consumed/expired` 更新权威 gate、
  `control.stopped/rearmed` 更新控制位、`message.appended` 带完整 message 时直接入流，
  report 类事件触发 `refreshMissionIDs`、gate 事件触发 snapshot 重读并保持 cursor 不变
  （`refreshSnapshotKeepingCursor` 不推进事件 cursor）。直接复用服务端回执（post 的 rev、
  gate view、control view、stop response）作为权威结果，不在客户端重算审批状态机。
- **PigeonStore（@MainActor ObservableObject）**：严格启动顺序
  `GET /v0/snapshot` → 每个群 `GET /v0/missions/{id}/messages?limit=100` →
  `GET /v0/events/ws?after=<cursor>`；断线后（退避）先
  `GET /v0/events?after=<cursor>` 分页补读、必要时刷新 messages/snapshot，再重连 WS；
  `scenePhase == .active` 时 `resumeFromForeground()` 执行同样 cursor 补读+重连；WS hello/事件
  的 `stream_id` 不同或 reducer 报 `streamReset` 会丢弃状态并重走全量 snapshot/messages；
  收到 401 立刻 `tokenStore.clear()`、取消 WS/同步任务、清空 state/额度/设备、进入 `.revoked`
  并回到配对引导；`canWrite` 为「online 且未 stopped」，离线/停机下 post/decide/create/rearm
  全部在发送前拒绝且没有离线队列；`stop` 由 `/v0/stop` 独立入口提交；
  额度 `refreshQuotas` 独立非阻塞调用，失败只影响额度页。
- **UI（共享 SwiftUI）**：`PigeonRootView` 决定平台壳（macOS `NavigationSplitView` 双栏，
  iOS `TabView` + `NavigationStack`，iOS 群行用 `NavigationLink(value:)`）；`PairingConnectionView`
  （server URL + 一次性配对码 → POST pair/complete，显示已配对设备名与解除本地连接）；
  `MissionListView`/`NewMissionSheet`（按 workspace_key 大主题分区，待拍板计数、已急停徽标、
  新建群 create_mission）；`MissionChatView`（顶部常驻状态条：席位状态灯 + connection light +
  红色 `Kill` 二次确认；离线横幅「离线 · 最后同步 HH:mm:ss」；全局停机横幅含当前 epoch 与
  「确认恢复 rearm」；消息流含普通消息与内嵌 `GateCardView`：问题、单选选项、回复输入、
  批准/拒绝、已结门最终结论且按钮禁用；`ArtifactCardView` → `ArtifactPreviewSheet`：
  SHA-256、截断提示、`Text` 纯文本只读预览，无 WebView/HTML/Markdown 执行；底部统一
  composer → POST /v0/commands action=post，离线/停机禁用；`QuotaView` 按席位百分比进度条、
  30s 动态重置倒计时、来源，`unconfigured` 诚实显示「暂未接入」）；
  `Components.swift` 的 `StoppedBanner`、`OfflineBanner`、状态徽标等。
- **APNs 与安全边界**：`apple/PigeonApp/Shared/PigeonAPNsBridge.swift` 仅为 Wave 3b 的
  device-token 回调桩（对象内存保存 hex、无注册、无 entitlement、无 `.p8`/推送发送）；
  `Info.plist` 不含 `aps-environment` / `remote-notification`。

### 4.3 同源 macOS + iOS Xcode 工程

- `apple/PigeonApp/PigeonApp.xcodeproj`：objectVersion 56；单个 Multiplatform
  `PigeonApp` application target（`SUPPORTED_PLATFORMS = "iphoneos iphonesimulator macosx"`，
  `SDKROOT = auto`，`TARGETED_DEVICE_FAMILY` = "1,2"），本地 Swift Package
  `../Packages/PigeonKit`（`XCLocalSwiftPackageReference` + `PigeonKit` 产品依赖），
  共享 scheme `PigeonApp`（Build/Launch/Profile/Archive 双端通用）。
- `Shared/PigeonApp.swift`（`@main`，`@StateObject PigeonStore.live()`）、
  `Shared/PigeonAPNsBridge.swift`、`Shared/Info.plist`（CFBundleId=$(PRODUCT_BUNDLE_IDENTIFIER)，
  ATS 只允许本地网络 + localhost/127.0.0.1 例外，无 Push entitlement）、
  `Shared/Assets.xcassets`（AccentColor）。
- `apple/Config/Base.xcconfig`：
  `DEVELOPMENT_TEAM =` 留空、`CODE_SIGN_STYLE = Automatic`、
  `PRODUCT_BUNDLE_IDENTIFIER = com.example.pigeon.app`、`#include? "LocalSigning.xcconfig"`。
  真实 Team/Bundle 只允许放在被忽略的 `LocalSigning.xcconfig`；未写入任何真实 Team。
- `docs/templates/tailscale-serve-and-signing.md`：脱敏联调指南（`tailscale serve --bg`、
  如何核对并禁用 funnel、hub 只绑 127.0.0.1、配对→联调→撤销步骤、Xcode 付费 Team
  自动签名与本地 LocalSigning 覆盖、iOS 真机注意、编译验收命令与收尾）。

## 5. 测试与验收覆盖摘要

- Go：`go vet ./...` 静默通过；`go test -race -count=1 ./...` 全部 8 个有测试的包 ok
  （`internal/api`、`archguard`、`core`、`mcp`、`protocol`、`quota`、`store`、`uds`）。
- Swift：26 tests / 0 failures，来自 `ProtocolContractTests`（10）、`PigeonReducerTests`（9）、
  `PigeonStoreTests`（6）、`PigeonIntegrationTests`（1）。
  纯单测覆盖：所有 Gate 卡型（question/plan/scope_change/risk）与全部消息体/WS 帧协议解码、
  reducer seq 去重/乱序/stream_id 重置/控制位/回执驱动、离线禁用写、401 清态、
  unconfigured 额度诚实文本、Keychain query 的 `ThisDeviceOnly` + `Synchronizable=false`。
- **Swift ↔ 真实 Go 跨语言 E2E**：`PigeonIntegrationTests.testSwiftPigeonKitAgainstRealPigeondAcrossUDSAndHTTP`
  在测试内 `go build ./cmd/pigeond`，启动真实 `pigeond serve --http-addr 127.0.0.1:0`（读日志
  发现端口），使用真实 `PigeonHTTPClient` + `PigeonWSClient` + `PigeonStore` 完成：
  `admin pair` → `pair/complete` → `create_mission` → `post` → `GET /v0/missions/{id}/messages`
  → UDS `create-run` + `attach-observe` → 真实 `pigeond mcp` stdio JSON-RPC `report` 产物
  → Swift `loadArtifactPreview(maxBytes:32)` 截断预览 → `ask_human`（wait_ms 0）→
  `gate.created`/gate.card → Swift `decide approve`（expected_rev 门 rev）→ WS `gate.changed`
  被归并（cursor 前进 + gate=approved + reply/option 正确）→ `/v0/stop` →
  WS `control.stopped`+epoch 递增 → admin `revoke-device` → 客户端 401 自动清 Token/清 state/
  断 WS/进 `.revoked`。同时验证消息读口移除 `staged_path`。
- Xcode：macOS 与 generic iOS Simulator 两次 `xcodebuild ... CODE_SIGNING_ALLOWED=NO build`
  均 `** BUILD SUCCEEDED **`（exit 0）；仅 AppIntents 无依赖的 metadata 跳过提示与
  macOS 多 destination 选择提示，非错误。`swift test` 已包含运行期跨语言端到端。

## 6. 未执行项、限制与风险

1. **未执行真实 Tailscale Serve / funnel 开关 / 系统设置修改**：按任务红线没有触碰本机
   Tailscale；只交付 `docs/templates/tailscale-serve-and-signing.md` 的操作指南。真实
   tailnet 的 HTTPS 证书、跨设备网络、iOS 本地网络权限提示未实测。
2. **未做真实 Xcode 付费 Team 自动签名 / 真机安装**：按红线没有触碰 Xcode 全局账号与
   Developer Team 配置，未选择真实 Team；`xcodebuild` 全程 `CODE_SIGNING_ALLOWED=NO`。
   `Base.xcconfig` 的 Team 留空，真机签名步骤见指南（本地 `LocalSigning.xcconfig` 不入库）。
3. **未做 APNs**：无 `.p8`、无推送发送、无 `aps-environment` / Push Notifications capability；
   `PigeonAPNsBridge` 仅为 Wave 3b 回调桩。Wave 3b 才接入。
4. **未做 GUI 点击 / 模拟器启动 / 截图验收**：SwiftUI 共享视图由 macOS 与 iOS Simulator
   `xcodebuild` 编译通过，`PigeonStore`/reducer/真实服务器流程由 Swift 测试覆盖；但没有启动
   App 窗口做人工交互回归（任务只要求编译验收）。建议下一步装到真机跑一遍配对→审批→急停链。
5. **Keychain 真实读写未在测试中落盘**：测试校验 `KeychainTokenStore` 的 query
   （`ThisDeviceOnly`、`Synchronizable=false`）与 `InMemoryTokenStore` 行为，避免污染开发机
   Keychain；真实 `SecItemAdd` 路径只编译未在实际设备验收。
6. **只读历史仅最新窗口**：`GET /v0/missions/{id}/messages` 返回最新 `limit` 条并给
   `has_more`，本波次没有更早历史的 cursor/加载更多 UI；大群更早消息需后续追加。
   `limit == 500` 的 `has_more` 判定多查一次完整 DAO 列表（只读、极小规模；记录为性能注意点）。
7. **语言模式**：`Package.swift` 使用 swift-tools-version 5.9、Swift 5 language mode 以兼容
   当前 Xcode 27.3 的 `swift test` 与 Xcode target；未开启 Swift 6 strict concurrency 检查。
8. **无 `go.mod` 变更**；Go 依赖集合未增长（archguard 机械校验通过）。

## 7. 脱敏与守卫复核

- `TestWave2RedactionGuard` 扫描范围已覆盖 `apple/`（含 `Sources`/`Tests`/`.xcodeproj` scheme、
  `.pbxproj`、`.xcconfig`、`Info.plist`、Assets JSON）与 `docs/evidence/wave3a/`；本报告
  本身在写入后已重新跑过该守卫（`go test ./internal/archguard` 通过；为验证 docs-only
  提交前状态再跑了一次）。
- 已确认本报告/Build 输出不含本机用户名绝对路径、真实姓名、个人邮箱、真实 10 位 Team ID、
  具体金额、设备硬件型号或设备标识；xcodebuild 原始输出中的路径与设备 id 已用 `<REPO>` /
  `<HOME>` / `<DEVICE-ID>` 占位符替换（其余原始行保持）。
- 未修改 `docs/architecture-baseline-v1.md`（§3.2 第 0 条红线与 6 条不变量尊重）；复核未
  改 `docs/phase0/`、`docs/evidence/wave1/`、`docs/evidence/wave2/`、`docs/templates/mcp-wiring.md`。

## 8. 复核入口（脱敏）

```sh
cd ~/Workspaces/Pigeon
git rev-parse HEAD                    # 期望顶层为收录取证后的 docs-only commit
git log -3 --oneline
git show --stat 1f3253b
go vet ./... && go test -race -count=1 ./...
(cd apple/Packages/PigeonKit && swift test)
xcodebuild -project apple/PigeonApp/PigeonApp.xcodeproj -scheme PigeonApp   -destination 'platform=macOS' CODE_SIGNING_ALLOWED=NO build
xcodebuild -project apple/PigeonApp/PigeonApp.xcodeproj -scheme PigeonApp   -destination 'generic/platform=iOS Simulator' CODE_SIGNING_ALLOWED=NO build
```
