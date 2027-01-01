import Foundation
@testable import PigeonKit

/// Deterministic 25-message mission payload (~200 KB UTF-8) used by the
/// Markdown switch performance tests. The newest 12 messages carry eleven long
/// stage reports (one ~58.7 KB, one ~36.0 KB, nine more above 5 KB) and one
/// short status message; the remaining 13 messages are short chat/progress/
/// card/dispatch rows.
///
/// This file intentionally depends only on pre-existing PigeonKit APIs
/// (`MessageView`, `MessagePresentation`, `MarkdownDocument`, `MarkdownBlock`,
/// `MarkdownListItem`, `MarkdownCodeForwarding`) so the same fixture can be
/// copied unchanged into a baseline checkout for before/after measurement.
/// Policy-aware expectations live in `MarkdownPerformanceTests.swift`.
enum MarkdownPayloadFixture {
    static let messageCount = 25
    static let newestWindowSize = 12
    static let longReportMessageNumbers: [Int] = Array(15...25)
    static let longReportMessageCount = 11
    static let bigReportBytes = 58_700
    static let secondReportBytes = 36_000

    /// Byte targets (UTF-8) for messages 15...25. They sum to 194,000 bytes;
    /// the short messages bring the rendered total to roughly 200 KB.
    private static let longReportByteTargets: [Int] = [
        58_700, 12_000, 11_000, 36_000, 12_500, 10_000,
        10_500, 11_200, 9_800, 11_100, 11_200,
    ]
    private static let longReportTopics: [String] = [
        "范围与交付", "数据核对", "接口评审", "端到端演练", "质量检查", "风险登记",
        "交接准备", "文档整理", "回归验证", "发布检查", "构建验证",
    ]

    private enum LongReportLayout {
        case tableFirst
        case codeFirst
    }

    // MARK: Public fixture surface

    /// All 25 messages in chronological order (oldest first, newest last).
    /// Message numbers are one-based: `messages[index]` is message `index + 1`.
    static func makeMessages() -> [MessageView] {
        cachedMessages
    }

    /// One-based message number encoded in the deterministic fixture id.
    static func messageNumber(for message: MessageView) -> Int? {
        let prefix = "msg_fixture_"
        guard message.id.hasPrefix(prefix) else { return nil }
        return Int(message.id.dropFirst(prefix.count))
    }

    /// Report number for one of the eleven long reports, otherwise nil.
    static func reportNumber(for message: MessageView) -> Int? {
        guard let number = messageNumber(for: message),
              longReportMessageNumbers.contains(number) else {
            return nil
        }
        return number
    }

    /// Marker placed inside the hidden tail of each long report. Collapsed
    /// previews and parsed preview documents must never contain it.
    static func tailMarker(forReportNumber number: Int) -> String {
        "尾部结束标记（报告 \(number)）：全文到此结束，编号 \(number)-tail。"
    }

    /// Walks a parsed document exactly like the SwiftUI Markdown renderer
    /// collects inline text chunks: headings, paragraphs, table cells, list
    /// item text, quote content and recursively rendered `markdown`/`md`
    /// fences. Code blocks that are not rendered as Markdown produce no inline
    /// chunk, and neither do dispatch proposals, dividers or plain code.
    static func inlineChunks(in document: MarkdownDocument, markdownDepth: Int = 0) -> [String] {
        inlineChunks(in: document.blocks, markdownDepth: markdownDepth)
    }

    static func inlineChunks(inText text: String, markdownDepth: Int = 0) -> [String] {
        inlineChunks(in: MarkdownDocument.parse(text), markdownDepth: markdownDepth)
    }

    static func inlineChunks(in blocks: [MarkdownBlock], markdownDepth: Int = 0) -> [String] {
        var chunks: [String] = []
        for block in blocks {
            switch block {
            case .heading(_, let text):
                chunks.append(text)
            case .paragraph(let text):
                chunks.append(text)
            case .codeBlock(let language, let code):
                if MarkdownCodeForwarding.isRenderableMarkdown(
                    language: language,
                    code: code,
                    markdownDepth: markdownDepth
                ) {
                    let nested = MarkdownDocument.parse(code)
                    chunks.append(
                        contentsOf: inlineChunks(
                            in: nested,
                            markdownDepth: markdownDepth + 1
                        )
                    )
                }
            case .dispatchProposal:
                break
            case .table(let header, _, let rows):
                chunks.append(contentsOf: header)
                for row in rows {
                    for index in header.indices {
                        chunks.append(index < row.count ? row[index] : "")
                    }
                }
            case .quote(let inner):
                chunks.append(
                    contentsOf: inlineChunks(in: inner, markdownDepth: markdownDepth)
                )
            case .list(let items):
                chunks.append(
                    contentsOf: inlineChunks(in: items, markdownDepth: markdownDepth)
                )
            case .divider:
                break
            }
        }
        return chunks
    }

    private static func inlineChunks(
        in items: [MarkdownListItem],
        markdownDepth: Int
    ) -> [String] {
        var chunks: [String] = []
        for item in items {
            chunks.append(item.text)
            chunks.append(
                contentsOf: inlineChunks(in: item.blocks, markdownDepth: markdownDepth)
            )
            chunks.append(
                contentsOf: inlineChunks(in: item.children, markdownDepth: markdownDepth)
            )
        }
        return chunks
    }

    // MARK: Message construction

    private static let cachedMessages: [MessageView] = buildMessages()

    private static func buildMessages() -> [MessageView] {
        var messages: [MessageView] = []
        for number in 1...14 {
            messages.append(makeShortMessage(number: number))
        }
        for number in 15...25 {
            let target = longReportByteTargets[number - 15]
            let topic = longReportTopics[number - 15]
            let layout: LongReportLayout = number == 25 ? .codeFirst : .tableFirst
            let report = makeLongReport(
                number: number,
                topic: topic,
                targetBytes: target,
                layout: layout
            )
            let kind: String
            let body: JSONValue
            if number == 22 {
                kind = PigeonMessageKind.reportUnknown
                body = .object([
                    "kind": .string("report"),
                    "text": .string(report),
                ])
            } else {
                kind = PigeonMessageKind.reportDone
                body = .object([
                    "kind": .string("done"),
                    "outcome": .string(report),
                    "artifact_ids": .array([]),
                ])
            }
            messages.append(
                makeMessage(
                    number: number,
                    kind: kind,
                    body: body,
                    authorID: "actor-executor"
                )
            )
        }
        return messages
    }

    private static func makeMessage(
        number: Int,
        kind: String,
        body: JSONValue,
        authorID: String,
        entityRef: String? = nil
    ) -> MessageView {
        let suffix = number < 10 ? "0\(number)" : "\(number)"
        return MessageView(
            id: "msg_fixture_\(suffix)",
            missionID: "mis_fixture",
            runID: nil,
            sessionID: nil,
            turnID: nil,
            authorID: authorID,
            kind: kind,
            body: body,
            entityRef: entityRef,
            replyTo: nil,
            opID: nil,
            createdAt: "2027-01-01T09:\(suffix):00Z"
        )
    }

    private static func makeShortMessage(number: Int) -> MessageView {
        switch number {
        case 1:
            return makeMessage(
                number: 1,
                kind: PigeonMessageKind.chatHuman,
                body: .object([
                    "text": .string(
                        "开始新一轮整理。请先确认这一轮的范围、交付物与复核方式，并把需要保留的证据记录逐条列清楚；如果发现口径有变化，请在本轮内同步说明，避免后续交接出现偏差。确认完成后我们就按阶段推进，每个阶段都会单独留下可展开的报告与摘要，方便在时间线里对照。本轮报告会按阶段编号，如果你希望调整顺序或合并某些阶段，也可以现在直接提出，我们会先对齐再继续；有任何补充要求也可以在开始前一起说明。"
                    ),
                ]),
                authorID: "device:workstation"
            )
        case 2:
            return makeMessage(
                number: 2,
                kind: PigeonMessageKind.reportProgress,
                body: .object([
                    "kind": .string("progress"),
                    "phase": .string("reading"),
                    "text": .string(
                        "正在读取工作区结构、最近一轮记录与已有的复核清单，先定位关键路径，再确认本轮需要补充的证据与交接材料。当前读取顺利，稍后会给出第一版摘要与风险提示。读取阶段只做只读检查，不会改动工作区内容；如需提前查看摘要，可以在进度结束后直接展开报告预览，确认关键结论后再决定是否展开全文。这一阶段预计很快完成，之后会进入正式整理，有需要提前确认的事项也可以现在提出。"
                    ),
                ]),
                authorID: "actor-executor"
            )
        case 3:
            return makeMessage(
                number: 3,
                kind: PigeonMessageKind.reportProgress,
                body: .object([
                    "kind": .string("progress"),
                    "phase": .string("running"),
                    "text": .string(
                        "已定位关键路径，正在复现问题并整理差异记录。当前进度与预期一致，尚未发现阻塞项；如果后续出现范围变化，会在进度里单独标注，并同步更新复核清单。复现步骤与差异记录都会写入后续报告的表格中，便于对照每一轮的输入与输出；如遇到无法复现的条目，也会在复核要点里注明处理方式。目前没有需要额外确认的事项，会按计划继续推进。"
                    ),
                ]),
                authorID: "actor-executor"
            )
        case 4:
            return makeMessage(
                number: 4,
                kind: PigeonMessageKind.commandDispatch,
                body: .object([
                    "run_id": .string("run_fixture"),
                    "operation_id": .string("op_fixture_04"),
                    "slot": .string("executor"),
                    "objective_ref": .string("objective:review"),
                ]),
                authorID: "device:workstation"
            )
        case 5:
            return makeMessage(
                number: 5,
                kind: PigeonMessageKind.chatHuman,
                body: .object([
                    "text": .string(
                        "不要改动既有接口，先给出风险清单。清单里请按影响范围和触发条件分组，并注明每一项的复核方式与建议动作，方便后续逐条确认，也方便交接时直接复用。风险清单确认后再进入实现阶段，避免在没有对齐范围的情况下产生额外改动；如果某项风险的缓解方式需要取舍，也请把备选方案一并列出，这样后续复核时可以直接按条目核对，不需要再补背景说明。"
                    ),
                ]),
                authorID: "device:workstation"
            )
        case 6:
            return makeMessage(
                number: 6,
                kind: PigeonMessageKind.gateCard,
                body: .object([
                    "gate_id": .string("gate_fixture"),
                    "kind": .string("plan"),
                    "state": .string("pending_human"),
                    "rev": .number(1),
                    "blocked": .bool(true),
                    "subject": .string("本轮范围确认"),
                    "expires_at": .string("2027-01-01T10:00:00Z"),
                    "question": .string("是否按计划继续下一阶段？"),
                    "options": .array([.string("yes"), .string("no")]),
                    "proposal_ref": .string("art_fixture"),
                    "reason": .string("范围确认"),
                    "decision": .string(""),
                    "reply_text": .string(""),
                    "selected_option": .string(""),
                ]),
                authorID: "actor-executor",
                entityRef: "gate_fixture"
            )
        case 7:
            return makeMessage(
                number: 7,
                kind: PigeonMessageKind.reportReady,
                body: .object([
                    "kind": .string("ready"),
                    "pack_digest": .string(String(repeating: "a", count: 64)),
                    "scope_ref": .string("scope:wrap"),
                    "next_ref": .string("next:review"),
                ]),
                authorID: "actor-executor"
            )
        case 8:
            return makeMessage(
                number: 8,
                kind: PigeonMessageKind.reportArtifact,
                body: .object([
                    "kind": .string("artifact"),
                    "digest": .string(String(repeating: "b", count: 64)),
                    "media_type": .string("text/markdown"),
                    "size": .number(4_096),
                ]),
                authorID: "actor-executor",
                entityRef: "art_fixture"
            )
        case 9:
            return makeMessage(
                number: 9,
                kind: PigeonMessageKind.chatHuman,
                body: .object([
                    "text": .string(
                        "请把结论写成可复核的 Markdown 报告，标题、段落、表格、列表与代码块都保留。表格需要包含状态与复核要点，报告末尾附上交接说明与后续跟进事项，方便逐项核对。各阶段报告请保持相同的版式，方便折叠预览时快速扫读标题、表格与要点；如果某一节内容较多，也请把关键结论放在开头。版式统一后，后续按阶段对照会更快。"
                    ),
                ]),
                authorID: "device:workstation"
            )
        case 10:
            return makeMessage(
                number: 10,
                kind: PigeonMessageKind.reportProgress,
                body: .object([
                    "kind": .string("progress"),
                    "phase": .string("drafting"),
                    "text": .string(
                        "正在整理报告草稿与证据记录，会把每一项结论对应到表格中的状态与复核要点，并保留代码块作为复核示例。草稿完成后会先自查一遍交叉引用，再交给下一轮验证。报告中的表格列保持固定顺序：维度、当前状态、下一步、复核要点与记录，便于横向对比；如有新增列，会在摘要里说明原因。自查结果也会同步记录在进度里。"
                    ),
                ]),
                authorID: "actor-executor"
            )
        case 11:
            return makeMessage(
                number: 11,
                kind: PigeonMessageKind.chatHuman,
                body: .object([
                    "text": .string(
                        "表格里保留状态列，方便快速扫读；每个阶段的下一步动作和复核要点也请一并列出，避免展开后才看到关键信息。条目命名尽量统一，方便后续按编号核对。如果某个条目的状态发生变化，请在下一节里说明变化原因与影响范围；对于已经完成的条目，也可以补充一条简短的复核记录。统一命名后，交接时可以直接按编号逐项确认。"
                    ),
                ]),
                authorID: "device:workstation"
            )
        case 12:
            return makeMessage(
                number: 12,
                kind: PigeonMessageKind.reportProgress,
                body: .object([
                    "kind": .string("progress"),
                    "phase": .string("verifying"),
                    "text": .string(
                        "正在复核交叉引用与数据一致性，重点核对表格状态、复核记录编号与各节结论是否一一对应。目前已核对大部分条目，剩余事项会在完成后统一更新。复核完成后会在进度消息里标注完成情况，并把结果写入汇总报告；如果发现需要调整的条目，也会在对应的报告里补充说明。整体进度保持正常，预计很快进入汇总。"
                    ),
                ]),
                authorID: "actor-executor"
            )
        case 13:
            return makeMessage(
                number: 13,
                kind: PigeonMessageKind.chatHuman,
                body: .object([
                    "text": .string(
                        "收到，进入最终汇总阶段。下面的报告按阶段顺序排列，均带折叠预览；需要查看全文时再逐条展开即可。汇总完成后请把交接清单单独再发一份。如果某份报告特别长，可以只看折叠预览里的摘要，再决定是否展开查看细节；预览与全文的切换不会影响复制与转派内容，复制时仍然使用完整原文。有需要特别标注的条目，请在汇总时提醒一下。"
                    ),
                ]),
                authorID: "device:workstation"
            )
        default:
            return makeMessage(
                number: 14,
                kind: PigeonMessageKind.reportUnknown,
                body: .object([
                    "kind": .string("report"),
                    "text": .string(
                        "汇总说明：接下来 11 条为阶段报告，均已提供折叠预览；预览只包含开头的摘要，需要完整记录时再展开查看全文。每条报告末尾都带有尾部结束标记，便于核对全文是否完整加载。预览与全文的切换不会影响复制与转派内容，复制时仍然使用完整原文；如果预览里看不到某个细节，展开后即可查看对应章节。报告按阶段编号排列，方便逐条对照。"
                    ),
                ]),
                authorID: "actor-executor"
            )
        }
    }

    // MARK: Long report generation

    private static func makeLongReport(
        number: Int,
        topic: String,
        targetBytes: Int,
        layout: LongReportLayout
    ) -> String {
        let header = reportHeader(number: number, topic: topic)
        let roleTable = roleTableBlock(number: number, topic: topic)
        let leadList = leadListBlock(number: number, topic: topic)
        let closing = closingSection(number: number, topic: topic)

        var sections: [String]
        switch layout {
        case .tableFirst:
            sections = [header, roleTable, leadList]
        case .codeFirst:
            sections = [
                header,
                codeFirstIntro(number: number),
                openingCodeBlock(number: number),
                roleTable,
                leadList,
            ]
        }
        var currentBytes = joinedByteCount(sections)
        let closingBytes = closing.utf8.count
        var sectionIndex = 1
        while true {
            let detail = detailSection(number: number, topic: topic, index: sectionIndex)
            let detailBytes = detail.utf8.count
            // Keep room for the separator before the closing section and a
            // small filler paragraph so the byte target is met exactly.
            if currentBytes + 2 + detailBytes + 2 + closingBytes + 16 > targetBytes {
                break
            }
            sections.append(detail)
            currentBytes += 2 + detailBytes
            sectionIndex += 1
        }

        let fillerBudget = targetBytes - currentBytes - 2 - closingBytes - 2
        if fillerBudget >= 8 {
            sections.append(fillerText(remainingBytes: fillerBudget, number: number))
        }
        sections.append(closing)
        return sections.joined(separator: "\n\n")
    }

    private static func joinedByteCount(_ sections: [String]) -> Int {
        let contentBytes = sections.reduce(0) { total, section in
            total + section.utf8.count
        }
        return contentBytes + max(0, sections.count - 1) * 2
    }

    private static func reportHeader(number: Int, topic: String) -> String {
        """
        # 阶段报告 \(number)：\(topic)

        本报告汇总\(topic)的当前进展与复核结论，所有记录均来自本轮可追溯的工作日志，包含 **关键结论**、`复核要点` 与 [记录入口](https://example.com/reports/\(number))。
        """
    }

    private static func codeFirstIntro(number: Int) -> String {
        "本轮对构建链路做了端到端验证（报告 \(number)），下面先附上完整脚本与输出摘录，再按表格汇总各阶段状态与复核要点，供后续复核使用。"
    }

    private static func openingCodeBlock(number: Int) -> String {
        var lines = ["```bash", "#!/bin/bash", "set -euo pipefail"]
        for step in 1...24 {
            let padded = step < 10 ? "0\(step)" : "\(step)"
            lines.append(
                "# 步骤 \(padded)：核对构建产物清单与摘要记录，确认报告 \(number) 的每一项输出都可复核、可追溯"
            )
            lines.append("echo \"step \(padded) report-\(number) ok\"")
        }
        lines.append("```")
        return lines.joined(separator: "\n")
    }

    private static func roleTableBlock(number: Int, topic: String) -> String {
        let labels = ["范围", "进度", "风险", "质量", "交接", "资源", "备注"]
        let states = [
            "已完成范围界定",
            "已完成阶段推进",
            "已登记主要风险",
            "已执行质量检查",
            "已整理交接说明",
            "已盘点所需资源",
            "已记录补充说明",
        ]
        let nextSteps = [
            "补齐交接清单",
            "跟进剩余事项",
            "复核缓解措施",
            "补齐验证证据",
            "确认接收方反馈",
            "预留缓冲时间",
            "保持跟踪",
        ]
        let reviewPoints = [
            "核对边界与例外",
            "核对时间线",
            "核对触发条件",
            "核对样例结果",
            "核对遗留事项",
            "核对占用情况",
            "核对口径一致",
        ]

        var lines = [
            "| 维度·\(number) | \(topic)现状 | 下一步·\(number) | 复核·\(number) | 记录·\(number) |",
            "| :--- | :--- | :--- | :--- | :--- |",
        ]
        for index in labels.indices {
            let recordNumber = index + 1 < 10 ? "0\(index + 1)" : "\(index + 1)"
            lines.append(
                "| \(labels[index])·\(number) | \(states[index])（报告 \(number)） | \(nextSteps[index])（报告 \(number)） | \(reviewPoints[index])（\(number)） | 记录 \(number)-\(recordNumber) |"
            )
        }
        return lines.joined(separator: "\n")
    }

    private static func leadListBlock(number: Int, topic: String) -> String {
        let items = [
            "- 要点一：**\(topic)** 的核心结论已复核（报告 \(number)），详见表格中的状态与下一步。",
            "- 要点二：剩余事项按优先级排列，先处理阻塞项（报告 \(number)）。",
            "- 要点三：交接材料与复核记录保持一一对应（报告 \(number)）。",
            "- 要点四：如遇口径变化，以本报告末尾的说明为准（报告 \(number)）。",
        ]
        return items.joined(separator: "\n")
    }

    private static let detailTopics: [String] = [
        "输入核对",
        "状态确认",
        "异常路径",
        "数据一致性",
        "交接材料",
        "回归样例",
    ]

    private static func detailSection(number: Int, topic: String, index: Int) -> String {
        let task = "条目 \(number)-\(index)"
        let detailTopic = detailTopics[(index - 1) % detailTopics.count]
        return """
        ## 第 \(index) 节：\(detailTopic)

        本节围绕**\(topic)**的第 \(index) 个复核主题展开，记录 `报告 \(number)` 中与\(detailTopic)相关的结论、证据与后续动作。复核过程中未发现超出范围的新增事项，所有差异均已在表格中登记并注明处理方式，供后续交接与回归核对使用。

        | 项目 | 状态 | 说明 |
        | :--- | :--- | :--- |
        | \(task)-01 | 已完成 | 核对\(detailTopic)的输入与输出记录，确认与报告 \(number) 保持一致。 |
        | \(task)-02 | 已完成 | 检查边界样例与异常路径，保留可复核的复核记录 \(index)。 |
        | \(task)-03 | 进行中 | 补充交接说明与后续跟进事项，等待下一轮确认。 |

        - 复核动作：逐项核对\(detailTopic)记录并标注差异（报告 \(number) 第 \(index) 节）。
        - 复核结论：当前结论与表格状态一致，未发现遗漏项。
        - 后续跟进：将剩余事项纳入下一轮检查清单。

        ```bash
        # 报告 \(number) 第 \(index) 节复核脚本（示例）
        set -euo pipefail
        # 核对记录目录与摘要清单
        ls -1 build/output/report-\(number)
        echo "复核第 \(index) 节完成"
        ```

        > 提示：本节记录与报告 \(number) 的主表保持一致；如口径调整，请同步更新表格与复核清单。
        """
    }

    private static func closingSection(number: Int, topic: String) -> String {
        """
        ## 收尾与交接

        本报告关于\(topic)的记录到此结束。交接时请优先核对主表状态、复核要点与遗留事项，确认无误后再进入下一阶段；如需回溯细节，可按各节编号查阅对应的复核记录。

        - 交接对象：本轮复核记录与后续跟进清单。
        - 复核入口：报告 \(number) 的主表与各节记录。
        - \(tailMarker(forReportNumber: number))
        """
    }

    /// Prose filler sized to an exact UTF-8 byte count so the generated report
    /// matches its target size deterministically. It lives after the preview
    /// window and is never part of a collapsed preview.
    private static func fillerText(remainingBytes: Int, number: Int) -> String {
        guard remainingBytes > 0 else { return "" }
        let sentence = "复核补充（报告 \(number)）：本轮对范围、进度、风险、质量与交接逐项核对，记录保持可追溯。"
        let unitBytes = sentence.utf8.count
        var result = ""
        var used = 0
        while used + unitBytes <= remainingBytes {
            result += sentence
            used += unitBytes
        }
        var partial = ""
        var partialBytes = 0
        for character in sentence {
            let characterBytes = String(character).utf8.count
            if used + partialBytes + characterBytes > remainingBytes { break }
            partial.append(character)
            partialBytes += characterBytes
        }
        result += partial
        used += partialBytes
        var leftover = remainingBytes - used
        while leftover > 0 {
            result += " "
            leftover -= 1
        }
        return result
    }
}
