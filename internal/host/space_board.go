package host

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// ErrSpaceBoardConflict is returned by SaveSpaceSessionBoard when baseHash
// does not match the current on-disk BOARD.md hash.
var ErrSpaceBoardConflict = errors.New("BOARD.md 已被其他人或团队成员更新（版本冲突），请先加载最新内容或确认强制覆盖")

const defaultSpaceSessionBoard = `# 会话任务板

## 目标与范围
<!-- 说明本会话的核心目标、范围与约束 -->

## 任务与进度
<!-- 格式：- [状态] T1 | 负责人 | 任务标题 | 进展或交付物 -->
<!-- 状态：[ ] 待开始 · [/] 进行中 · [!] 阻塞 · [?] 评审中 · [x] 已完成 -->

## 待审批与拍板
<!-- 格式：- [状态] D1 | 审批事项 | 选项与推荐 | 审批结论 -->
<!-- 状态：[?] 待审批 · [x] 已批准 · [-] 已驳回 -->

## 问题与待复核
<!-- 格式：- [状态] V1 | 负责人/提出者 | 问题或待复核点 | 复核结论 -->
<!-- 状态：[!] 待处理 · [?] 待复核 · [x] 已复核 -->

## 验收与收尾清单
<!-- 格式：- [状态] A1 | 验收项 | 交付物或验证方式 -->
<!-- 状态：[ ] 待验收 · [x] 已验收 -->
`

var (
	boardCheckboxRe = regexp.MustCompile(`^[-*]\s+\[([^\]]?)\]\s+(.*)$`)
	boardIDRe       = regexp.MustCompile(`^([A-Za-z]+)-?(\d+)$`)
)

func emptySpaceBoardData() SpaceBoardData {
	return SpaceBoardData{
		Title:      "会话任务板",
		Tasks:      []SpaceBoardTask{},
		Decisions:  []SpaceBoardDecision{},
		Issues:     []SpaceBoardIssue{},
		Acceptance: []SpaceBoardAcceptance{},
	}
}

func computeSpaceBoardSummary(data SpaceBoardData) SpaceBoardSummary {
	var s SpaceBoardSummary
	s.TotalTasks = len(data.Tasks)
	for _, t := range data.Tasks {
		switch t.Status {
		case "done":
			s.DoneTasks++
		case "in_progress":
			s.InProgressTasks++
		case "blocked":
			s.BlockedTasks++
		}
	}
	for _, d := range data.Decisions {
		if d.Status == "pending" {
			s.PendingDecisions++
		}
	}
	for _, iss := range data.Issues {
		if iss.Status != "verified" {
			s.OpenIssues++
		}
	}
	s.TotalAcceptance = len(data.Acceptance)
	for _, a := range data.Acceptance {
		if a.Checked {
			s.DoneAcceptance++
		}
	}
	s.NeedsHuman = s.PendingDecisions + s.OpenIssues + s.BlockedTasks
	return s
}

func normalizeBoardTaskStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", " ", "todo", "pending", "open", "waiting", "待开始":
		return "todo"
	case "/", "in_progress", "in-progress", "doing", "running", "wip", "进行中":
		return "in_progress"
	case "!", "blocked", "stuck", "error", "阻塞":
		return "blocked"
	case "?", "review", "needs_review", "needs_verify", "评审中", "待复核", "待审":
		return "review"
	case "x", "done", "completed", "finished", "已完成":
		return "done"
	default:
		return "todo"
	}
}

func boardTaskMark(status string) string {
	switch normalizeBoardTaskStatus(status) {
	case "in_progress":
		return "/"
	case "blocked":
		return "!"
	case "review":
		return "?"
	case "done":
		return "x"
	default:
		return " "
	}
}

func normalizeBoardDecisionStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", " ", "?", "pending", "open", "waiting", "待审批", "待拍板":
		return "pending"
	case "x", "approved", "approve", "resolved", "done", "accept", "accepted", "已批准":
		return "approved"
	case "-", "!", "rejected", "reject", "declined", "denied", "已驳回":
		return "rejected"
	default:
		return "pending"
	}
}

func boardDecisionMark(status string) string {
	switch normalizeBoardDecisionStatus(status) {
	case "approved":
		return "x"
	case "rejected":
		return "-"
	default:
		return "?"
	}
}

func normalizeBoardIssueStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", " ", "!", "open", "todo", "pending", "待处理":
		return "open"
	case "?", "needs_verify", "verify", "review", "待复核", "待验证":
		return "needs_verify"
	case "x", "verified", "resolved", "closed", "done", "已复核", "已解决":
		return "verified"
	default:
		return "open"
	}
}

func boardIssueMark(status string) string {
	switch normalizeBoardIssueStatus(status) {
	case "needs_verify":
		return "?"
	case "verified":
		return "x"
	default:
		return "!"
	}
}

// classifyBoardSection matches ONLY canonical headings and explicit short
// aliases so custom user sections like "## 验收标准说明" stay untouched in Extra.
func classifyBoardSection(heading string) string {
	switch strings.ToLower(strings.TrimSpace(heading)) {
	case "目标与范围", "目标", "goal", "goal & scope", "scope":
		return "goal"
	case "任务与进度", "任务", "tasks", "tasks & progress":
		return "tasks"
	case "待审批与拍板", "待审批", "审批与拍板", "decisions", "decisions & approvals", "approvals":
		return "decisions"
	case "问题与待复核", "问题", "issues", "issues & verification":
		return "issues"
	case "验收与收尾清单", "验收清单", "验收与收尾", "acceptance", "acceptance & closeout":
		return "acceptance"
	default:
		return "extra"
	}
}

func escapeBoardField(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `|`, `\|`)
	return s
}

func splitBoardFields(s string) []string {
	var parts []string
	var buf strings.Builder
	escaped := false
	for _, r := range s {
		if escaped {
			if r == '|' || r == '\\' {
				buf.WriteRune(r)
			} else {
				buf.WriteRune('\\')
				buf.WriteRune(r)
			}
			escaped = false
			continue
		}
		if r == '\\' {
			escaped = true
			continue
		}
		if r == '|' {
			parts = append(parts, strings.TrimSpace(buf.String()))
			buf.Reset()
			continue
		}
		buf.WriteRune(r)
	}
	if escaped {
		buf.WriteRune('\\')
	}
	parts = append(parts, strings.TrimSpace(buf.String()))
	return parts
}

func cleanBoardPlaceholder(s string) string {
	s = strings.TrimSpace(s)
	if s == "-" || s == "—" || s == "（无）" {
		return ""
	}
	return s
}

type fenceTracker struct {
	inFence   bool
	fenceChar byte
	fenceLen  int
}

func (f *fenceTracker) observe(line string) {
	trim := strings.TrimSpace(line)
	if len(trim) < 3 {
		return
	}
	ch := trim[0]
	if ch != '`' && ch != '~' {
		return
	}
	n := 0
	for n < len(trim) && trim[n] == ch {
		n++
	}
	if n < 3 {
		return
	}
	rest := strings.TrimSpace(trim[n:])
	if !f.inFence {
		// Backtick info strings cannot contain backticks per CommonMark.
		if ch == '`' && strings.ContainsRune(rest, '`') {
			return
		}
		f.inFence = true
		f.fenceChar = ch
		f.fenceLen = n
		return
	}
	if ch == f.fenceChar && n >= f.fenceLen && rest == "" {
		f.inFence = false
		f.fenceChar = 0
		f.fenceLen = 0
	}
}

type htmlCommentTracker struct {
	inComment bool
}

func (c *htmlCommentTracker) observe(line string) {
	s := line
	for len(s) > 0 {
		if c.inComment {
			idx := strings.Index(s, "-->")
			if idx < 0 {
				return
			}
			c.inComment = false
			s = s[idx+3:]
		} else {
			idx := strings.Index(s, "<!--")
			if idx < 0 {
				return
			}
			c.inComment = true
			s = s[idx+4:]
		}
	}
}

// boardBlockState tracks mutually-exclusive opaque Markdown blocks (fenced code
// blocks and multiline HTML comments) so headings and list entries inside them
// are never misparsed, and unclosed blocks are safely closed on render.
type boardBlockState struct {
	fence   fenceTracker
	comment htmlCommentTracker
}

func (s *boardBlockState) isOpaque() bool {
	return s.fence.inFence || s.comment.inComment
}

func (s *boardBlockState) observe(line string) {
	if s.fence.inFence {
		s.fence.observe(line)
		return
	}
	if s.comment.inComment {
		s.comment.observe(line)
		return
	}
	s.fence.observe(line)
	if !s.fence.inFence {
		s.comment.observe(line)
	}
}

func (s *boardBlockState) closingLines() []string {
	var out []string
	if s.fence.inFence {
		out = append(out, strings.Repeat(string(s.fence.fenceChar), s.fence.fenceLen))
	}
	if s.comment.inComment {
		out = append(out, "-->")
	}
	return out
}

var defaultBoardTemplateComments = map[string]bool{
	"<!-- 说明本会话的核心目标、范围与约束 -->":                                  true,
	"<!-- 格式：- [状态] T1 | 负责人 | 任务标题 | 进展或交付物 -->":                true,
	"<!-- 状态：[ ] 待开始 · [/] 进行中 · [!] 阻塞 · [?] 待复核 · [x] 已完成 -->": true,
	"<!-- 状态：[ ] 待开始 · [/] 进行中 · [!] 阻塞 · [?] 评审中 · [x] 已完成 -->": true,
	"<!-- 格式：- [状态] D1 | 审批事项 | 选项与推荐 | 审批结论 -->":                true,
	"<!-- 状态：[?] 待审批 · [x] 已批准 · [-] 已驳回 -->":                    true,
	"<!-- 格式：- [状态] V1 | 负责人/提出者 | 问题或待复核点 | 复核结论 -->":           true,
	"<!-- 状态：[!] 待处理 · [?] 待复核 · [x] 已复核 -->":                    true,
	"<!-- 格式：- [状态] A1 | 验收项 | 交付物或验证方式 -->":                     true,
	"<!-- 状态：[ ] 待验收 · [x] 已验收 -->":                              true,
}

func isStructuredBoardKind(kind string) bool {
	switch kind {
	case "tasks", "decisions", "issues", "acceptance":
		return true
	default:
		return false
	}
}

func isBoardEntryLine(line string) bool {
	if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
		return false
	}
	trim := strings.TrimSpace(line)
	return boardCheckboxRe.MatchString(trim) || strings.HasPrefix(trim, "- ") || strings.HasPrefix(trim, "* ")
}

// stripTemplateComments removes only built-in placeholder comments emitted by
// defaultSpaceSessionBoard / renderSpaceBoardMarkdown, preserving all user-written
// HTML comments and any trailing text on comment lines.
func stripTemplateComments(lines []string, skipEntryLines bool) []string {
	out := make([]string, 0, len(lines))
	var state boardBlockState
	for _, line := range lines {
		wasOpaque := state.isOpaque()
		if !wasOpaque && defaultBoardTemplateComments[strings.TrimSpace(line)] {
			continue
		}
		if wasOpaque || !skipEntryLines || !isBoardEntryLine(line) {
			state.observe(line)
		}
		out = append(out, line)
	}
	return out
}

// sanitizeGoalMarkdown ensures unindented "## " headings inside Goal/prose
// blocks (outside fenced code blocks and multiline HTML comments) cannot break
// top-level section parsing, and closes any unclosed code fence or HTML comment
// so subsequent sections are never swallowed.
func sanitizeGoalMarkdown(goal string) string {
	norm := strings.TrimSpace(strings.ReplaceAll(goal, "\r\n", "\n"))
	if norm == "" {
		return ""
	}
	lines := strings.Split(norm, "\n")
	var state boardBlockState
	for i, line := range lines {
		wasOpaque := state.isOpaque()
		if !wasOpaque && strings.HasPrefix(line, "## ") {
			lines[i] = "#" + line
			continue
		}
		state.observe(line)
	}
	lines = append(lines, state.closingLines()...)
	return strings.Join(lines, "\n")
}

type rawBoardEntry struct {
	mark    string
	head    string
	rawLine string
	detail  string
}

func formatRawBoardEntry(e rawBoardEntry) string {
	var b strings.Builder
	b.WriteString(strings.TrimRight(e.rawLine, " \t") + "\n")
	writeIndentedBoardDetail(&b, e.detail)
	return strings.TrimRight(b.String(), "\n")
}

// parseBoardEntries parses list entries inside a structured section while
// preserving any leading free-form prose before the first list item and
// respecting fenced code blocks and multiline HTML comments.
func parseBoardEntries(lines []string) (leadingProse string, entries []rawBoardEntry) {
	clean := stripTemplateComments(lines, true)
	var proseLines []string
	var cur *rawBoardEntry
	var detailLines []string
	var state boardBlockState

	flush := func() {
		if cur == nil {
			return
		}
		for len(detailLines) > 0 && strings.TrimSpace(detailLines[len(detailLines)-1]) == "" {
			detailLines = detailLines[:len(detailLines)-1]
		}
		cur.detail = strings.Join(detailLines, "\n")
		entries = append(entries, *cur)
		cur = nil
		detailLines = nil
	}

	for _, line := range clean {
		wasOpaque := state.isOpaque()
		if !wasOpaque && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			if m := boardCheckboxRe.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
				flush()
				cur = &rawBoardEntry{
					mark:    m[1],
					head:    strings.TrimSpace(m[2]),
					rawLine: line,
				}
				continue
			}
			trim := strings.TrimSpace(line)
			if strings.HasPrefix(trim, "- ") || strings.HasPrefix(trim, "* ") {
				flush()
				cur = &rawBoardEntry{
					mark:    " ",
					head:    strings.TrimSpace(trim[2:]),
					rawLine: line,
				}
				continue
			}
		}
		state.observe(line)

		if cur == nil {
			proseLines = append(proseLines, line)
			continue
		}

		if strings.HasPrefix(line, "  ") {
			detailLines = append(detailLines, line[2:])
		} else if strings.HasPrefix(line, "\t") {
			detailLines = append(detailLines, line[1:])
		} else if strings.TrimSpace(line) == "" {
			if len(detailLines) > 0 {
				detailLines = append(detailLines, "")
			}
		} else {
			detailLines = append(detailLines, line)
		}
	}
	flush()
	leadingProse = strings.TrimSpace(strings.Join(proseLines, "\n"))
	return leadingProse, entries
}

// resolveSectionEntryIDs assigns explicit IDs first, then generates
// collision-free IDs via nextBoardItemID for unnumbered entries.
func resolveSectionEntryIDs(entries []rawBoardEntry, prefix string) (ids []string, fieldSets [][]string) {
	ids = make([]string, len(entries))
	fieldSets = make([][]string, len(entries))
	used := make([]string, 0, len(entries))

	for i, e := range entries {
		fields := splitBoardFields(e.head)
		if len(fields) > 0 && boardIDRe.MatchString(fields[0]) {
			ids[i] = fields[0]
			fieldSets[i] = fields[1:]
			used = append(used, fields[0])
		} else {
			fieldSets[i] = fields
		}
	}
	for i := range entries {
		if ids[i] == "" {
			id := nextBoardItemID(used, prefix)
			ids[i] = id
			used = append(used, id)
		}
	}
	return ids, fieldSets
}

func appendSectionNote(notes map[string]string, kind, prose string) map[string]string {
	prose = strings.TrimSpace(prose)
	if prose == "" {
		return notes
	}
	if notes == nil {
		notes = map[string]string{}
	}
	if prev := strings.TrimSpace(notes[kind]); prev != "" {
		notes[kind] = prev + "\n\n" + prose
	} else {
		notes[kind] = prose
	}
	return notes
}

// parseSpaceBoardMarkdown parses a session BOARD.md into structured sections while
// preserving preamble, section prose, fenced code blocks, indented headings, and
// custom sections without loss.
func parseSpaceBoardMarkdown(md string) SpaceBoardData {
	data := emptySpaceBoardData()
	norm := strings.ReplaceAll(md, "\r\n", "\n")
	lines := strings.Split(norm, "\n")

	type secBlock struct {
		heading string
		kind    string
		lines   []string
	}
	var blocks []secBlock
	var cur *secBlock
	var preambleLines []string
	var state boardBlockState
	seenTitle := false

	for _, line := range lines {
		wasOpaque := state.isOpaque()

		if !wasOpaque && cur == nil && !seenTitle && strings.HasPrefix(line, "# ") {
			if title := strings.TrimSpace(strings.TrimPrefix(line, "# ")); title != "" {
				data.Title = title
			}
			seenTitle = true
			continue
		}
		if !wasOpaque && strings.HasPrefix(line, "## ") {
			if cur != nil {
				blocks = append(blocks, *cur)
			}
			h := strings.TrimSpace(strings.TrimPrefix(line, "## "))
			cur = &secBlock{
				heading: h,
				kind:    classifyBoardSection(h),
			}
			continue
		}
		if wasOpaque || cur == nil || !isStructuredBoardKind(cur.kind) || !isBoardEntryLine(line) {
			state.observe(line)
		}
		if cur != nil {
			cur.lines = append(cur.lines, line)
		} else {
			preambleLines = append(preambleLines, line)
		}
	}
	if cur != nil {
		blocks = append(blocks, *cur)
	}

	if preamble := strings.TrimSpace(strings.Join(stripTemplateComments(preambleLines, false), "\n")); preamble != "" {
		data.Preamble = preamble
	}

	var extraParts []string
	for _, blk := range blocks {
		switch blk.kind {
		case "goal":
			goalLines := stripTemplateComments(blk.lines, false)
			goal := strings.TrimSpace(strings.Join(goalLines, "\n"))
			if goal != "" {
				if data.Goal != "" {
					data.Goal += "\n\n" + goal
				} else {
					data.Goal = goal
				}
			}
		case "tasks":
			prose, entries := parseBoardEntries(blk.lines)
			data.SectionNotes = appendSectionNote(data.SectionNotes, "tasks", prose)
			ids, fieldSets := resolveSectionEntryIDs(entries, "T")
			for i, e := range entries {
				rest := fieldSets[i]
				var owner, title, note string
				switch len(rest) {
				case 0:
					data.SectionNotes = appendSectionNote(data.SectionNotes, "tasks", formatRawBoardEntry(e))
					continue
				case 1:
					title = rest[0]
				case 2:
					owner = cleanBoardPlaceholder(rest[0])
					title = rest[1]
				default:
					owner = cleanBoardPlaceholder(rest[0])
					title = rest[1]
					note = cleanBoardPlaceholder(strings.Join(rest[2:], " | "))
				}
				if strings.TrimSpace(title) == "" {
					data.SectionNotes = appendSectionNote(data.SectionNotes, "tasks", formatRawBoardEntry(e))
					continue
				}
				data.Tasks = append(data.Tasks, SpaceBoardTask{
					ID:     ids[i],
					Title:  title,
					Owner:  owner,
					Status: normalizeBoardTaskStatus(e.mark),
					Note:   note,
					Detail: e.detail,
				})
			}
		case "decisions":
			prose, entries := parseBoardEntries(blk.lines)
			data.SectionNotes = appendSectionNote(data.SectionNotes, "decisions", prose)
			ids, fieldSets := resolveSectionEntryIDs(entries, "D")
			for i, e := range entries {
				rest := fieldSets[i]
				var title, summary, resolution string
				switch len(rest) {
				case 0:
					data.SectionNotes = appendSectionNote(data.SectionNotes, "decisions", formatRawBoardEntry(e))
					continue
				case 1:
					title = rest[0]
				case 2:
					title = rest[0]
					summary = cleanBoardPlaceholder(rest[1])
				default:
					title = rest[0]
					summary = cleanBoardPlaceholder(rest[1])
					resolution = cleanBoardPlaceholder(strings.Join(rest[2:], " | "))
				}
				if strings.TrimSpace(title) == "" {
					data.SectionNotes = appendSectionNote(data.SectionNotes, "decisions", formatRawBoardEntry(e))
					continue
				}
				data.Decisions = append(data.Decisions, SpaceBoardDecision{
					ID:         ids[i],
					Title:      title,
					Status:     normalizeBoardDecisionStatus(e.mark),
					Summary:    summary,
					Detail:     e.detail,
					Resolution: resolution,
				})
			}
		case "issues":
			prose, entries := parseBoardEntries(blk.lines)
			data.SectionNotes = appendSectionNote(data.SectionNotes, "issues", prose)
			ids, fieldSets := resolveSectionEntryIDs(entries, "V")
			for i, e := range entries {
				rest := fieldSets[i]
				var owner, title, verification string
				switch len(rest) {
				case 0:
					data.SectionNotes = appendSectionNote(data.SectionNotes, "issues", formatRawBoardEntry(e))
					continue
				case 1:
					title = rest[0]
				case 2:
					owner = cleanBoardPlaceholder(rest[0])
					title = rest[1]
				default:
					owner = cleanBoardPlaceholder(rest[0])
					title = rest[1]
					verification = cleanBoardPlaceholder(strings.Join(rest[2:], " | "))
				}
				if strings.TrimSpace(title) == "" {
					data.SectionNotes = appendSectionNote(data.SectionNotes, "issues", formatRawBoardEntry(e))
					continue
				}
				data.Issues = append(data.Issues, SpaceBoardIssue{
					ID:           ids[i],
					Title:        title,
					Status:       normalizeBoardIssueStatus(e.mark),
					Owner:        owner,
					Detail:       e.detail,
					Verification: verification,
				})
			}
		case "acceptance":
			prose, entries := parseBoardEntries(blk.lines)
			data.SectionNotes = appendSectionNote(data.SectionNotes, "acceptance", prose)
			ids, fieldSets := resolveSectionEntryIDs(entries, "A")
			for i, e := range entries {
				rest := fieldSets[i]
				var title, note string
				switch len(rest) {
				case 0:
					data.SectionNotes = appendSectionNote(data.SectionNotes, "acceptance", formatRawBoardEntry(e))
					continue
				case 1:
					title = rest[0]
				default:
					title = rest[0]
					note = cleanBoardPlaceholder(strings.Join(rest[1:], " | "))
				}
				if strings.TrimSpace(title) == "" {
					data.SectionNotes = appendSectionNote(data.SectionNotes, "acceptance", formatRawBoardEntry(e))
					continue
				}
				checked := strings.EqualFold(strings.TrimSpace(e.mark), "x")
				data.Acceptance = append(data.Acceptance, SpaceBoardAcceptance{
					ID:      ids[i],
					Title:   title,
					Checked: checked,
					Note:    note,
					Detail:  e.detail,
				})
			}
		default:
			body := strings.TrimSpace(strings.Join(blk.lines, "\n"))
			if body != "" {
				extraParts = append(extraParts, fmt.Sprintf("## %s\n%s", blk.heading, body))
			} else {
				extraParts = append(extraParts, fmt.Sprintf("## %s", blk.heading))
			}
		}
	}
	data.Extra = strings.Join(extraParts, "\n\n")
	return data
}

func writeIndentedBoardDetail(b *strings.Builder, detail string) {
	detail = strings.TrimSpace(strings.ReplaceAll(detail, "\r\n", "\n"))
	if detail == "" {
		return
	}
	var state boardBlockState
	for _, line := range strings.Split(detail, "\n") {
		state.observe(line)
		if strings.TrimSpace(line) == "" {
			b.WriteString("\n")
		} else {
			b.WriteString("  " + line + "\n")
		}
	}
	for _, closer := range state.closingLines() {
		b.WriteString("  " + closer + "\n")
	}
}

func writeSectionNote(b *strings.Builder, notes map[string]string, kind string) bool {
	if notes == nil {
		return false
	}
	note := strings.TrimSpace(notes[kind])
	if note == "" {
		return false
	}
	b.WriteString(sanitizeGoalMarkdown(note) + "\n")
	return true
}

// renderSpaceBoardMarkdown renders structured board data back to clean,
// human-readable canonical Markdown while preserving preamble, section notes,
// indented multi-line details, and custom sections.
func renderSpaceBoardMarkdown(data SpaceBoardData) string {
	var b strings.Builder
	title := strings.TrimSpace(data.Title)
	if title == "" {
		title = "会话任务板"
	}
	b.WriteString("# " + title + "\n\n")

	if preamble := sanitizeGoalMarkdown(data.Preamble); preamble != "" {
		b.WriteString(preamble + "\n\n")
	}

	b.WriteString("## 目标与范围\n")
	if goal := sanitizeGoalMarkdown(data.Goal); goal != "" {
		b.WriteString(goal + "\n\n")
	} else {
		b.WriteString("<!-- 说明本会话的核心目标、范围与约束 -->\n\n")
	}

	b.WriteString("## 任务与进度\n")
	hasTaskNote := writeSectionNote(&b, data.SectionNotes, "tasks")
	if len(data.Tasks) == 0 {
		if hasTaskNote {
			b.WriteString("\n")
		} else {
			b.WriteString("<!-- 格式：- [状态] T1 | 负责人 | 任务标题 | 进展或交付物 -->\n")
			b.WriteString("<!-- 状态：[ ] 待开始 · [/] 进行中 · [!] 阻塞 · [?] 评审中 · [x] 已完成 -->\n\n")
		}
	} else {
		if hasTaskNote {
			b.WriteString("\n")
		}
		for _, t := range data.Tasks {
			owner := escapeBoardField(t.Owner)
			if owner == "" {
				owner = "-"
			}
			line := fmt.Sprintf("- [%s] %s | %s | %s", boardTaskMark(t.Status), escapeBoardField(t.ID), owner, escapeBoardField(t.Title))
			if note := escapeBoardField(t.Note); note != "" {
				line += " | " + note
			}
			b.WriteString(line + "\n")
			writeIndentedBoardDetail(&b, t.Detail)
		}
		b.WriteString("\n")
	}

	b.WriteString("## 待审批与拍板\n")
	hasDecisionNote := writeSectionNote(&b, data.SectionNotes, "decisions")
	if len(data.Decisions) == 0 {
		if hasDecisionNote {
			b.WriteString("\n")
		} else {
			b.WriteString("<!-- 格式：- [状态] D1 | 审批事项 | 选项与推荐 | 审批结论 -->\n")
			b.WriteString("<!-- 状态：[?] 待审批 · [x] 已批准 · [-] 已驳回 -->\n\n")
		}
	} else {
		if hasDecisionNote {
			b.WriteString("\n")
		}
		for _, d := range data.Decisions {
			line := fmt.Sprintf("- [%s] %s | %s", boardDecisionMark(d.Status), escapeBoardField(d.ID), escapeBoardField(d.Title))
			summary := escapeBoardField(d.Summary)
			resolution := escapeBoardField(d.Resolution)
			if resolution != "" {
				if summary == "" {
					summary = "-"
				}
				line += " | " + summary + " | " + resolution
			} else if summary != "" {
				line += " | " + summary
			}
			b.WriteString(line + "\n")
			writeIndentedBoardDetail(&b, d.Detail)
		}
		b.WriteString("\n")
	}

	b.WriteString("## 问题与待复核\n")
	hasIssueNote := writeSectionNote(&b, data.SectionNotes, "issues")
	if len(data.Issues) == 0 {
		if hasIssueNote {
			b.WriteString("\n")
		} else {
			b.WriteString("<!-- 格式：- [状态] V1 | 负责人/提出者 | 问题或待复核点 | 复核结论 -->\n")
			b.WriteString("<!-- 状态：[!] 待处理 · [?] 待复核 · [x] 已复核 -->\n\n")
		}
	} else {
		if hasIssueNote {
			b.WriteString("\n")
		}
		for _, iss := range data.Issues {
			owner := escapeBoardField(iss.Owner)
			if owner == "" {
				owner = "-"
			}
			line := fmt.Sprintf("- [%s] %s | %s | %s", boardIssueMark(iss.Status), escapeBoardField(iss.ID), owner, escapeBoardField(iss.Title))
			if v := escapeBoardField(iss.Verification); v != "" {
				line += " | " + v
			}
			b.WriteString(line + "\n")
			writeIndentedBoardDetail(&b, iss.Detail)
		}
		b.WriteString("\n")
	}

	b.WriteString("## 验收与收尾清单\n")
	hasAccNote := writeSectionNote(&b, data.SectionNotes, "acceptance")
	if len(data.Acceptance) == 0 {
		if !hasAccNote {
			b.WriteString("<!-- 格式：- [状态] A1 | 验收项 | 交付物或验证方式 -->\n")
			b.WriteString("<!-- 状态：[ ] 待验收 · [x] 已验收 -->\n")
		}
	} else {
		if hasAccNote {
			b.WriteString("\n")
		}
		for _, a := range data.Acceptance {
			mark := " "
			if a.Checked {
				mark = "x"
			}
			line := fmt.Sprintf("- [%s] %s | %s", mark, escapeBoardField(a.ID), escapeBoardField(a.Title))
			if note := escapeBoardField(a.Note); note != "" {
				line += " | " + note
			}
			b.WriteString(line + "\n")
			writeIndentedBoardDetail(&b, a.Detail)
		}
	}

	if extra := strings.TrimSpace(data.Extra); extra != "" {
		b.WriteString("\n" + extra + "\n")
	}
	return b.String()
}

func nextBoardItemID(existing []string, prefix string) string {
	maxN := 0
	for _, id := range existing {
		if m := boardIDRe.FindStringSubmatch(strings.TrimSpace(id)); m != nil {
			if strings.EqualFold(m[1], prefix) {
				if n, err := strconv.Atoi(m[2]); err == nil && n > maxN {
					maxN = n
				}
			}
		}
	}
	return fmt.Sprintf("%s%d", prefix, maxN+1)
}

// validateBotSpaceBoardPatch enforces host-level guardrails so Bots cannot
// self-approve human decisions, check off human acceptance items, or mutate,
// reopen, or delete items already resolved/checked by the human.
func validateBotSpaceBoardPatch(cur SpaceBoardData, patch SpaceBoardPatch) error {
	for _, dp := range patch.Decisions {
		id := strings.TrimSpace(dp.ID)
		var existing *SpaceBoardDecision
		if id != "" {
			for i := range cur.Decisions {
				if strings.EqualFold(cur.Decisions[i].ID, id) {
					existing = &cur.Decisions[i]
					break
				}
			}
		}
		if existing != nil && existing.Status != "pending" {
			return fmt.Errorf("决策项 %s 已由人类批复，Bot 不可修改、重开或删除；如需调整请新建待审批事项", existing.ID)
		}
		if dp.Remove {
			continue
		}
		if dp.Status != nil && normalizeBoardDecisionStatus(*dp.Status) != "pending" {
			return errors.New("审批项的批准/驳回仅限人类在任务板中操作，Bot 仅可新增或更新待审批（pending）事项")
		}
	}
	for _, ap := range patch.Acceptance {
		id := strings.TrimSpace(ap.ID)
		var existing *SpaceBoardAcceptance
		if id != "" {
			for i := range cur.Acceptance {
				if strings.EqualFold(cur.Acceptance[i].ID, id) {
					existing = &cur.Acceptance[i]
					break
				}
			}
		}
		if existing != nil && existing.Checked {
			return fmt.Errorf("验收项 %s 已由人类签收，Bot 不可修改、取消勾选或删除；如需补充请新建验收项", existing.ID)
		}
		if ap.Remove {
			continue
		}
		if ap.Checked != nil && *ap.Checked {
			return errors.New("验收清单的勾选签收仅限人类操作，Bot 仅可新增验收项或补充交付物与验证证据")
		}
	}
	return nil
}

func applySpaceBoardPatch(data SpaceBoardData, patch SpaceBoardPatch, defaultOwner string) SpaceBoardData {
	if patch.Goal != nil {
		data.Goal = sanitizeGoalMarkdown(*patch.Goal)
	}

	// Tasks
	for _, tp := range patch.Tasks {
		id := strings.TrimSpace(tp.ID)
		idx := -1
		if id != "" {
			for i := range data.Tasks {
				if strings.EqualFold(data.Tasks[i].ID, id) {
					idx = i
					break
				}
			}
		}
		if tp.Remove {
			if idx >= 0 {
				data.Tasks = append(data.Tasks[:idx], data.Tasks[idx+1:]...)
			}
			continue
		}
		if idx >= 0 {
			cur := &data.Tasks[idx]
			if tp.Title != nil && strings.TrimSpace(*tp.Title) != "" {
				cur.Title = strings.TrimSpace(*tp.Title)
			}
			if tp.Owner != nil {
				cur.Owner = strings.TrimSpace(*tp.Owner)
			}
			if tp.Status != nil {
				cur.Status = normalizeBoardTaskStatus(*tp.Status)
			}
			if tp.Note != nil {
				cur.Note = strings.TrimSpace(*tp.Note)
			}
			if tp.Detail != nil {
				cur.Detail = strings.TrimSpace(*tp.Detail)
			}
			continue
		}
		title := ""
		if tp.Title != nil {
			title = strings.TrimSpace(*tp.Title)
		}
		if title == "" {
			continue
		}
		if id == "" {
			ids := make([]string, len(data.Tasks))
			for i, t := range data.Tasks {
				ids[i] = t.ID
			}
			id = nextBoardItemID(ids, "T")
		}
		owner := strings.TrimSpace(defaultOwner)
		if tp.Owner != nil {
			owner = strings.TrimSpace(*tp.Owner)
		}
		status := "todo"
		if tp.Status != nil {
			status = normalizeBoardTaskStatus(*tp.Status)
		}
		note := ""
		if tp.Note != nil {
			note = strings.TrimSpace(*tp.Note)
		}
		detail := ""
		if tp.Detail != nil {
			detail = strings.TrimSpace(*tp.Detail)
		}
		data.Tasks = append(data.Tasks, SpaceBoardTask{
			ID:     id,
			Title:  title,
			Owner:  owner,
			Status: status,
			Note:   note,
			Detail: detail,
		})
	}

	// Decisions
	for _, dp := range patch.Decisions {
		id := strings.TrimSpace(dp.ID)
		idx := -1
		if id != "" {
			for i := range data.Decisions {
				if strings.EqualFold(data.Decisions[i].ID, id) {
					idx = i
					break
				}
			}
		}
		if dp.Remove {
			if idx >= 0 {
				data.Decisions = append(data.Decisions[:idx], data.Decisions[idx+1:]...)
			}
			continue
		}
		if idx >= 0 {
			cur := &data.Decisions[idx]
			if dp.Title != nil && strings.TrimSpace(*dp.Title) != "" {
				cur.Title = strings.TrimSpace(*dp.Title)
			}
			if dp.Status != nil {
				cur.Status = normalizeBoardDecisionStatus(*dp.Status)
			}
			if dp.Summary != nil {
				cur.Summary = strings.TrimSpace(*dp.Summary)
			}
			if dp.Detail != nil {
				cur.Detail = strings.TrimSpace(*dp.Detail)
			}
			if dp.Resolution != nil {
				cur.Resolution = strings.TrimSpace(*dp.Resolution)
			}
			continue
		}
		title := ""
		if dp.Title != nil {
			title = strings.TrimSpace(*dp.Title)
		}
		if title == "" {
			continue
		}
		if id == "" {
			ids := make([]string, len(data.Decisions))
			for i, d := range data.Decisions {
				ids[i] = d.ID
			}
			id = nextBoardItemID(ids, "D")
		}
		status := "pending"
		if dp.Status != nil {
			status = normalizeBoardDecisionStatus(*dp.Status)
		}
		summary := ""
		if dp.Summary != nil {
			summary = strings.TrimSpace(*dp.Summary)
		}
		detail := ""
		if dp.Detail != nil {
			detail = strings.TrimSpace(*dp.Detail)
		}
		resolution := ""
		if dp.Resolution != nil {
			resolution = strings.TrimSpace(*dp.Resolution)
		}
		data.Decisions = append(data.Decisions, SpaceBoardDecision{
			ID:         id,
			Title:      title,
			Status:     status,
			Summary:    summary,
			Detail:     detail,
			Resolution: resolution,
		})
	}

	// Issues
	for _, ip := range patch.Issues {
		id := strings.TrimSpace(ip.ID)
		idx := -1
		if id != "" {
			for i := range data.Issues {
				if strings.EqualFold(data.Issues[i].ID, id) {
					idx = i
					break
				}
			}
		}
		if ip.Remove {
			if idx >= 0 {
				data.Issues = append(data.Issues[:idx], data.Issues[idx+1:]...)
			}
			continue
		}
		if idx >= 0 {
			cur := &data.Issues[idx]
			if ip.Title != nil && strings.TrimSpace(*ip.Title) != "" {
				cur.Title = strings.TrimSpace(*ip.Title)
			}
			if ip.Owner != nil {
				cur.Owner = strings.TrimSpace(*ip.Owner)
			}
			if ip.Status != nil {
				cur.Status = normalizeBoardIssueStatus(*ip.Status)
			}
			if ip.Detail != nil {
				cur.Detail = strings.TrimSpace(*ip.Detail)
			}
			if ip.Verification != nil {
				cur.Verification = strings.TrimSpace(*ip.Verification)
			}
			continue
		}
		title := ""
		if ip.Title != nil {
			title = strings.TrimSpace(*ip.Title)
		}
		if title == "" {
			continue
		}
		if id == "" {
			ids := make([]string, len(data.Issues))
			for i, iss := range data.Issues {
				ids[i] = iss.ID
			}
			id = nextBoardItemID(ids, "V")
		}
		owner := strings.TrimSpace(defaultOwner)
		if ip.Owner != nil {
			owner = strings.TrimSpace(*ip.Owner)
		}
		status := "needs_verify"
		if ip.Status != nil {
			status = normalizeBoardIssueStatus(*ip.Status)
		}
		detail := ""
		if ip.Detail != nil {
			detail = strings.TrimSpace(*ip.Detail)
		}
		verification := ""
		if ip.Verification != nil {
			verification = strings.TrimSpace(*ip.Verification)
		}
		data.Issues = append(data.Issues, SpaceBoardIssue{
			ID:           id,
			Title:        title,
			Status:       status,
			Owner:        owner,
			Detail:       detail,
			Verification: verification,
		})
	}

	// Acceptance
	for _, ap := range patch.Acceptance {
		id := strings.TrimSpace(ap.ID)
		idx := -1
		if id != "" {
			for i := range data.Acceptance {
				if strings.EqualFold(data.Acceptance[i].ID, id) {
					idx = i
					break
				}
			}
		}
		if ap.Remove {
			if idx >= 0 {
				data.Acceptance = append(data.Acceptance[:idx], data.Acceptance[idx+1:]...)
			}
			continue
		}
		if idx >= 0 {
			cur := &data.Acceptance[idx]
			if ap.Title != nil && strings.TrimSpace(*ap.Title) != "" {
				cur.Title = strings.TrimSpace(*ap.Title)
			}
			if ap.Checked != nil {
				cur.Checked = *ap.Checked
			}
			if ap.Note != nil {
				cur.Note = strings.TrimSpace(*ap.Note)
			}
			if ap.Detail != nil {
				cur.Detail = strings.TrimSpace(*ap.Detail)
			}
			continue
		}
		title := ""
		if ap.Title != nil {
			title = strings.TrimSpace(*ap.Title)
		}
		if title == "" {
			continue
		}
		if id == "" {
			ids := make([]string, len(data.Acceptance))
			for i, a := range data.Acceptance {
				ids[i] = a.ID
			}
			id = nextBoardItemID(ids, "A")
		}
		checked := false
		if ap.Checked != nil {
			checked = *ap.Checked
		}
		note := ""
		if ap.Note != nil {
			note = strings.TrimSpace(*ap.Note)
		}
		detail := ""
		if ap.Detail != nil {
			detail = strings.TrimSpace(*ap.Detail)
		}
		data.Acceptance = append(data.Acceptance, SpaceBoardAcceptance{
			ID:      id,
			Title:   title,
			Checked: checked,
			Note:    note,
			Detail:  detail,
		})
	}

	return data
}

func buildSpaceSessionBoard(spaceID, sessionID, boardPath, markdown string, updatedAt int64, revision uint64) SpaceSessionBoard {
	data := parseSpaceBoardMarkdown(markdown)
	summary := computeSpaceBoardSummary(data)
	return SpaceSessionBoard{
		SpaceID:   spaceID,
		SessionID: sessionID,
		Path:      boardPath,
		Markdown:  markdown,
		Hash:      hashText(markdown),
		Revision:  revision,
		UpdatedAt: updatedAt,
		Data:      data,
		Summary:   summary,
	}
}

func (h *Host) cacheSpaceBoardSummaryLocked(runKey string, summary SpaceBoardSummary) bool {
	if h.spaceBoardSummaries == nil {
		h.spaceBoardSummaries = map[string]SpaceBoardSummary{}
	}
	prevSummary, hadSummary := h.spaceBoardSummaries[runKey]
	h.spaceBoardSummaries[runKey] = summary
	return !hadSummary || prevSummary != summary
}

func (h *Host) recordSpaceBoardPushedLocked(runKey, boardHash string, summary SpaceBoardSummary) (revision uint64, hashChanged, summaryChanged bool) {
	if h.spaceBoardPushedHashes == nil {
		h.spaceBoardPushedHashes = map[string]string{}
	}
	if h.spaceBoardRevisions == nil {
		h.spaceBoardRevisions = map[string]uint64{}
	}
	prevHash, hadHash := h.spaceBoardPushedHashes[runKey]
	hashChanged = !hadHash || prevHash != boardHash
	if hashChanged {
		h.spaceBoardRevisions[runKey]++
		h.spaceBoardPushedHashes[runKey] = boardHash
	}
	revision = h.spaceBoardRevisions[runKey]
	summaryChanged = h.cacheSpaceBoardSummaryLocked(runKey, summary)
	return revision, hashChanged, summaryChanged
}

func summaryHasBoardCounts(s SpaceBoardSummary) bool {
	return s.TotalTasks > 0 || s.PendingDecisions > 0 || s.OpenIssues > 0 || s.TotalAcceptance > 0
}

// cachedSpaceBoardSummary returns the session's board summary for sidebar badges.
// On cache miss (e.g. after app restart), it performs a read-only check of an
// already-existing BOARD.md on disk without ever creating files or directories.
func (h *Host) cachedSpaceBoardSummary(sp Space, sessionID string) *SpaceBoardSummary {
	runKey := spaceRunKey(sp.ID, sessionID)
	h.spaceBoardMu.Lock()
	if s, ok := h.spaceBoardSummaries[runKey]; ok {
		h.spaceBoardMu.Unlock()
		if !summaryHasBoardCounts(s) {
			return nil
		}
		cp := s
		return &cp
	}
	h.spaceBoardMu.Unlock()

	dir := spaceSessionDir(sp, sessionID)
	if dir == "" {
		return nil
	}
	boardPath := filepath.Join(dir, "BOARD.md")
	raw, err := os.ReadFile(boardPath)
	if err != nil {
		// Cache empty summary on miss so listing doesn't stat repeatedly;
		// never creates files or directories.
		h.spaceBoardMu.Lock()
		if _, exists := h.spaceBoardSummaries[runKey]; !exists {
			h.cacheSpaceBoardSummaryLocked(runKey, SpaceBoardSummary{})
		}
		h.spaceBoardMu.Unlock()
		return nil
	}
	summary := computeSpaceBoardSummary(parseSpaceBoardMarkdown(string(raw)))
	h.spaceBoardMu.Lock()
	h.cacheSpaceBoardSummaryLocked(runKey, summary)
	h.spaceBoardMu.Unlock()
	if !summaryHasBoardCounts(summary) {
		return nil
	}
	cp := summary
	return &cp
}

func (h *Host) clearSpaceBoardCache(spaceID, sessionID string) {
	h.spaceBoardMu.Lock()
	defer h.spaceBoardMu.Unlock()
	if sessionID != "" {
		runKey := spaceRunKey(spaceID, sessionID)
		delete(h.spaceBoardPushedHashes, runKey)
		delete(h.spaceBoardRevisions, runKey)
		delete(h.spaceBoardSummaries, runKey)
		return
	}
	prefix := spaceID + "/"
	for k := range h.spaceBoardPushedHashes {
		if strings.HasPrefix(k, prefix) {
			delete(h.spaceBoardPushedHashes, k)
		}
	}
	for k := range h.spaceBoardRevisions {
		if strings.HasPrefix(k, prefix) {
			delete(h.spaceBoardRevisions, k)
		}
	}
	for k := range h.spaceBoardSummaries {
		if strings.HasPrefix(k, prefix) {
			delete(h.spaceBoardSummaries, k)
		}
	}
}

// ensureSpaceSessionBoardLocked ensures BOARD.md exists and returns its parsed
// state. It intentionally updates only the summary cache—NOT the pushed-hash
// cache—so an intermediate read (e.g. another bot starting via
// ensureSpaceSessionFiles) never swallows a pending space_board push for a
// direct on-disk edit.
func (h *Host) ensureSpaceSessionBoardLocked(sp Space, sessionID string) (SpaceSessionBoard, error) {
	spaceID, err := validateSpaceID(sp.ID)
	if err != nil {
		return SpaceSessionBoard{}, err
	}
	sid, err := validateSpaceSessionID(sessionID)
	if err != nil {
		return SpaceSessionBoard{}, err
	}
	dir := filepath.Join(h.opts.DataDir, "spaces", spaceID, "sessions", sid)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return SpaceSessionBoard{}, fmt.Errorf("创建协作会话目录失败：%w", err)
	}
	boardPath := filepath.Join(dir, "BOARD.md")
	raw, err := os.ReadFile(boardPath)
	var updatedAt int64
	if errors.Is(err, os.ErrNotExist) {
		raw = []byte(defaultSpaceSessionBoard)
		if werr := writeAtomic(boardPath, raw); werr != nil {
			return SpaceSessionBoard{}, fmt.Errorf("初始化会话 BOARD.md 失败：%w", werr)
		}
		updatedAt = now()
	} else if err != nil {
		return SpaceSessionBoard{}, fmt.Errorf("读取会话 BOARD.md 失败：%w", err)
	}
	if info, serr := os.Stat(boardPath); serr == nil {
		updatedAt = info.ModTime().UnixMilli()
	}
	runKey := spaceRunKey(spaceID, sid)
	rev := uint64(0)
	if h.spaceBoardRevisions != nil {
		rev = h.spaceBoardRevisions[runKey]
	}
	board := buildSpaceSessionBoard(spaceID, sid, boardPath, string(raw), updatedAt, rev)
	h.cacheSpaceBoardSummaryLocked(runKey, board.Summary)
	return board, nil
}

// getSpaceSessionBoardReadOnly returns the current BOARD.md without updating
// spaceBoardPushedHashes, used by bot MCP reads (space_board_get) so a bot read
// never swallows a pending space_board push for a direct on-disk edit.
func (h *Host) getSpaceSessionBoardReadOnly(spaceID, sessionID string) (SpaceSessionBoard, error) {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return SpaceSessionBoard{}, errors.New("协作空间不存在")
	}
	if !h.spaces.hasSession(spaceID, sessionID) {
		return SpaceSessionBoard{}, errors.New("协作会话不存在")
	}
	h.spaceBoardMu.Lock()
	board, err := h.ensureSpaceSessionBoardLocked(sp, sessionID)
	h.spaceBoardMu.Unlock()
	return board, err
}

// getSpaceSessionBoard returns the current BOARD.md for UI callers (OpenSpace /
// GetSpaceSessionBoard). On the very first load it seeds the pushed-hash
// baseline; if a later load detects an unpushed disk change it broadcasts
// space_board so other open clients (e.g. in serve mode) stay in sync too.
func (h *Host) getSpaceSessionBoard(spaceID, sessionID string) (SpaceSessionBoard, error) {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return SpaceSessionBoard{}, errors.New("协作空间不存在")
	}
	if !h.spaces.hasSession(spaceID, sessionID) {
		return SpaceSessionBoard{}, errors.New("协作会话不存在")
	}
	runKey := spaceRunKey(spaceID, sessionID)
	shouldPush := false
	summaryChanged := false

	h.spaceBoardMu.Lock()
	board, err := h.ensureSpaceSessionBoardLocked(sp, sessionID)
	if err == nil {
		_, hadBaseline := h.spaceBoardPushedHashes[runKey]
		rev, hashChanged, sumChanged := h.recordSpaceBoardPushedLocked(runKey, board.Hash, board.Summary)
		board.Revision = rev
		shouldPush = hadBaseline && hashChanged
		summaryChanged = sumChanged
	}
	h.spaceBoardMu.Unlock()

	if err == nil && shouldPush {
		h.pushSpaceBoard(board, summaryChanged)
	}
	return board, err
}

func (h *Host) pushSpaceBoard(board SpaceSessionBoard, pushMeta bool) {
	cp := board
	h.opts.Push(Push{
		Kind:       "space_board",
		SpaceID:    board.SpaceID,
		SessionID:  board.SessionID,
		SpaceBoard: &cp,
	})
	if pushMeta {
		if sp, ok := h.spaces.get(board.SpaceID); ok {
			h.pushSpaceMeta(sp)
		}
	}
}

func (h *Host) saveSpaceSessionBoard(spaceID, sessionID, markdown, baseHash string) (SpaceSessionBoard, error) {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return SpaceSessionBoard{}, errors.New("协作空间不存在")
	}
	if !h.spaces.hasSession(spaceID, sessionID) {
		return SpaceSessionBoard{}, errors.New("协作会话不存在")
	}
	runKey := spaceRunKey(spaceID, sessionID)
	h.spaceBoardMu.Lock()
	cur, err := h.ensureSpaceSessionBoardLocked(sp, sessionID)
	if err != nil {
		h.spaceBoardMu.Unlock()
		return SpaceSessionBoard{}, err
	}
	if want := strings.TrimSpace(baseHash); want != "" && want != cur.Hash {
		h.spaceBoardMu.Unlock()
		return SpaceSessionBoard{}, ErrSpaceBoardConflict
	}
	norm := strings.ReplaceAll(markdown, "\r\n", "\n")
	if err := writeAtomic(cur.Path, []byte(norm)); err != nil {
		h.spaceBoardMu.Unlock()
		return SpaceSessionBoard{}, fmt.Errorf("保存会话 BOARD.md 失败：%w", err)
	}
	board := buildSpaceSessionBoard(cur.SpaceID, cur.SessionID, cur.Path, norm, now(), 0)
	rev, _, summaryChanged := h.recordSpaceBoardPushedLocked(runKey, board.Hash, board.Summary)
	board.Revision = rev
	h.spaceBoardMu.Unlock()

	h.pushSpaceBoard(board, summaryChanged)
	return board, nil
}

func (h *Host) patchSpaceSessionBoard(spaceID, sessionID string, patch SpaceBoardPatch, defaultOwner string, fromBot bool) (SpaceSessionBoard, error) {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return SpaceSessionBoard{}, errors.New("协作空间不存在")
	}
	if !h.spaces.hasSession(spaceID, sessionID) {
		return SpaceSessionBoard{}, errors.New("协作会话不存在")
	}
	runKey := spaceRunKey(spaceID, sessionID)
	h.spaceBoardMu.Lock()
	cur, err := h.ensureSpaceSessionBoardLocked(sp, sessionID)
	if err != nil {
		h.spaceBoardMu.Unlock()
		return SpaceSessionBoard{}, err
	}
	if fromBot {
		if err := validateBotSpaceBoardPatch(cur.Data, patch); err != nil {
			h.spaceBoardMu.Unlock()
			return SpaceSessionBoard{}, err
		}
	}
	nextData := applySpaceBoardPatch(cur.Data, patch, defaultOwner)
	rendered := renderSpaceBoardMarkdown(nextData)
	if err := writeAtomic(cur.Path, []byte(rendered)); err != nil {
		h.spaceBoardMu.Unlock()
		return SpaceSessionBoard{}, fmt.Errorf("更新会话 BOARD.md 失败：%w", err)
	}
	board := buildSpaceSessionBoard(cur.SpaceID, cur.SessionID, cur.Path, rendered, now(), 0)
	rev, _, summaryChanged := h.recordSpaceBoardPushedLocked(runKey, board.Hash, board.Summary)
	board.Revision = rev
	h.spaceBoardMu.Unlock()

	h.pushSpaceBoard(board, summaryChanged)
	return board, nil
}

// syncSpaceSessionBoardFromDisk re-reads BOARD.md under spaceBoardMu after a
// bot run completes so direct file edits (outside space_board_update) still
// push live UI updates without racing concurrent updates.
func (h *Host) syncSpaceSessionBoardFromDisk(spaceID, sessionID string) {
	sp, ok := h.spaces.get(spaceID)
	if !ok || !h.spaces.hasSession(spaceID, sessionID) {
		return
	}
	runKey := spaceRunKey(spaceID, sessionID)
	dir := spaceSessionDir(sp, sessionID)
	if dir == "" {
		return
	}
	boardPath := filepath.Join(dir, "BOARD.md")

	h.spaceBoardMu.Lock()
	raw, err := os.ReadFile(boardPath)
	if err != nil {
		h.spaceBoardMu.Unlock()
		return
	}
	updatedAt := now()
	if info, serr := os.Stat(boardPath); serr == nil {
		updatedAt = info.ModTime().UnixMilli()
	}
	board := buildSpaceSessionBoard(spaceID, sessionID, boardPath, string(raw), updatedAt, 0)
	rev, hashChanged, summaryChanged := h.recordSpaceBoardPushedLocked(runKey, board.Hash, board.Summary)
	board.Revision = rev
	h.spaceBoardMu.Unlock()

	if hashChanged {
		h.pushSpaceBoard(board, summaryChanged)
	}
}
