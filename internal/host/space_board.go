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

const defaultSpaceSessionBoard = `# 会话任务板

## 目标与范围
<!-- 说明本会话的核心目标、范围与约束 -->

## 任务与进度
<!-- 格式：- [状态] T1 | 负责人 | 任务标题 | 进展或交付物 -->
<!-- 状态：[ ] 待开始 · [/] 进行中 · [!] 阻塞 · [?] 待复核 · [x] 已完成 -->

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

func boardHasContent(data SpaceBoardData) bool {
	return strings.TrimSpace(data.Goal) != "" ||
		len(data.Tasks) > 0 ||
		len(data.Decisions) > 0 ||
		len(data.Issues) > 0 ||
		len(data.Acceptance) > 0
}

func normalizeBoardTaskStatus(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", " ", "todo", "pending", "open", "waiting", "待开始":
		return "todo"
	case "/", "in_progress", "in-progress", "doing", "running", "wip", "进行中":
		return "in_progress"
	case "!", "blocked", "stuck", "error", "阻塞":
		return "blocked"
	case "?", "review", "needs_review", "needs_verify", "待复核", "待审":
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

func classifyBoardSection(heading string) string {
	h := strings.ToLower(strings.TrimSpace(heading))
	switch {
	case strings.Contains(h, "目标") || strings.Contains(h, "背景") || strings.Contains(h, "goal") || strings.Contains(h, "scope"):
		return "goal"
	case strings.Contains(h, "任务") || strings.Contains(h, "进度") || strings.Contains(h, "task"):
		return "tasks"
	case strings.Contains(h, "审批") || strings.Contains(h, "拍板") || strings.Contains(h, "决策") || strings.Contains(h, "decision") || strings.Contains(h, "approval"):
		return "decisions"
	case strings.Contains(h, "问题") || strings.Contains(h, "复核") || strings.Contains(h, "风险") || strings.Contains(h, "issue") || strings.Contains(h, "verif"):
		return "issues"
	case strings.Contains(h, "验收") || strings.Contains(h, "收尾") || strings.Contains(h, "accept") || strings.Contains(h, "closeout") || strings.Contains(h, "checklist"):
		return "acceptance"
	default:
		return "extra"
	}
}

func escapeBoardField(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.TrimSpace(s)
	return strings.ReplaceAll(s, "|", `\|`)
}

func splitBoardFields(s string) []string {
	var parts []string
	var buf strings.Builder
	escaped := false
	for _, r := range s {
		if escaped {
			if r == '|' {
				buf.WriteRune('|')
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

func stripHTMLComments(lines []string) []string {
	out := make([]string, 0, len(lines))
	inComment := false
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if inComment {
			if strings.Contains(trim, "-->") {
				inComment = false
			}
			continue
		}
		if strings.HasPrefix(trim, "<!--") {
			if !strings.Contains(trim, "-->") {
				inComment = true
			}
			continue
		}
		out = append(out, line)
	}
	return out
}

type rawBoardEntry struct {
	mark   string
	head   string
	detail string
}

func parseBoardEntries(lines []string) []rawBoardEntry {
	clean := stripHTMLComments(lines)
	var entries []rawBoardEntry
	var cur *rawBoardEntry
	var detailLines []string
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
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			if m := boardCheckboxRe.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
				flush()
				cur = &rawBoardEntry{
					mark: m[1],
					head: strings.TrimSpace(m[2]),
				}
				continue
			}
			trim := strings.TrimSpace(line)
			if strings.HasPrefix(trim, "- ") || strings.HasPrefix(trim, "* ") {
				flush()
				cur = &rawBoardEntry{
					mark: " ",
					head: strings.TrimSpace(trim[2:]),
				}
				continue
			}
		}
		if cur != nil {
			if strings.HasPrefix(line, "  ") {
				detailLines = append(detailLines, line[2:])
			} else if strings.HasPrefix(line, "\t") {
				detailLines = append(detailLines, line[1:])
			} else if strings.TrimSpace(line) == "" {
				if len(detailLines) > 0 {
					detailLines = append(detailLines, "")
				}
			} else {
				detailLines = append(detailLines, strings.TrimSpace(line))
			}
		}
	}
	flush()
	return entries
}

func extractBoardID(fields []string, prefix string, fallbackNum int) (id string, rest []string) {
	if len(fields) > 0 && boardIDRe.MatchString(fields[0]) {
		return fields[0], fields[1:]
	}
	return fmt.Sprintf("%s%d", prefix, fallbackNum), fields
}

// parseSpaceBoardMarkdown parses a session BOARD.md into structured sections while
// gracefully tolerating hand-edited Markdown and preserving custom sections.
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

	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if cur == nil && strings.HasPrefix(trim, "# ") {
			if title := strings.TrimSpace(strings.TrimPrefix(trim, "# ")); title != "" {
				data.Title = title
			}
			continue
		}
		if strings.HasPrefix(trim, "## ") {
			if cur != nil {
				blocks = append(blocks, *cur)
			}
			h := strings.TrimSpace(strings.TrimPrefix(trim, "## "))
			cur = &secBlock{
				heading: h,
				kind:    classifyBoardSection(h),
			}
			continue
		}
		if cur != nil {
			cur.lines = append(cur.lines, line)
		}
	}
	if cur != nil {
		blocks = append(blocks, *cur)
	}

	var extraParts []string
	for _, blk := range blocks {
		switch blk.kind {
		case "goal":
			goalLines := stripHTMLComments(blk.lines)
			goal := strings.TrimSpace(strings.Join(goalLines, "\n"))
			if goal != "" {
				if data.Goal != "" {
					data.Goal += "\n\n" + goal
				} else {
					data.Goal = goal
				}
			}
		case "tasks":
			for _, e := range parseBoardEntries(blk.lines) {
				fields := splitBoardFields(e.head)
				id, rest := extractBoardID(fields, "T", len(data.Tasks)+1)
				var owner, title, note string
				switch len(rest) {
				case 0:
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
					continue
				}
				data.Tasks = append(data.Tasks, SpaceBoardTask{
					ID:     id,
					Title:  title,
					Owner:  owner,
					Status: normalizeBoardTaskStatus(e.mark),
					Note:   note,
					Detail: e.detail,
				})
			}
		case "decisions":
			for _, e := range parseBoardEntries(blk.lines) {
				fields := splitBoardFields(e.head)
				id, rest := extractBoardID(fields, "D", len(data.Decisions)+1)
				var title, summary, resolution string
				switch len(rest) {
				case 0:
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
					continue
				}
				data.Decisions = append(data.Decisions, SpaceBoardDecision{
					ID:         id,
					Title:      title,
					Status:     normalizeBoardDecisionStatus(e.mark),
					Summary:    summary,
					Detail:     e.detail,
					Resolution: resolution,
				})
			}
		case "issues":
			for _, e := range parseBoardEntries(blk.lines) {
				fields := splitBoardFields(e.head)
				id, rest := extractBoardID(fields, "V", len(data.Issues)+1)
				var owner, title, verification string
				switch len(rest) {
				case 0:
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
					continue
				}
				data.Issues = append(data.Issues, SpaceBoardIssue{
					ID:           id,
					Title:        title,
					Status:       normalizeBoardIssueStatus(e.mark),
					Owner:        owner,
					Detail:       e.detail,
					Verification: verification,
				})
			}
		case "acceptance":
			for _, e := range parseBoardEntries(blk.lines) {
				fields := splitBoardFields(e.head)
				id, rest := extractBoardID(fields, "A", len(data.Acceptance)+1)
				var title, note string
				switch len(rest) {
				case 0:
					continue
				case 1:
					title = rest[0]
				default:
					title = rest[0]
					note = cleanBoardPlaceholder(strings.Join(rest[1:], " | "))
				}
				if strings.TrimSpace(title) == "" {
					continue
				}
				checked := strings.EqualFold(strings.TrimSpace(e.mark), "x")
				data.Acceptance = append(data.Acceptance, SpaceBoardAcceptance{
					ID:      id,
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
	for _, line := range strings.Split(detail, "\n") {
		if strings.TrimSpace(line) == "" {
			b.WriteString("\n")
		} else {
			b.WriteString("  " + line + "\n")
		}
	}
}

// renderSpaceBoardMarkdown renders structured board data back to clean,
// human-readable canonical Markdown.
func renderSpaceBoardMarkdown(data SpaceBoardData) string {
	var b strings.Builder
	title := strings.TrimSpace(data.Title)
	if title == "" {
		title = "会话任务板"
	}
	b.WriteString("# " + title + "\n\n")

	b.WriteString("## 目标与范围\n")
	if goal := strings.TrimSpace(data.Goal); goal != "" {
		b.WriteString(goal + "\n\n")
	} else {
		b.WriteString("<!-- 说明本会话的核心目标、范围与约束 -->\n\n")
	}

	b.WriteString("## 任务与进度\n")
	if len(data.Tasks) == 0 {
		b.WriteString("<!-- 格式：- [状态] T1 | 负责人 | 任务标题 | 进展或交付物 -->\n")
		b.WriteString("<!-- 状态：[ ] 待开始 · [/] 进行中 · [!] 阻塞 · [?] 待复核 · [x] 已完成 -->\n\n")
	} else {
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
	if len(data.Decisions) == 0 {
		b.WriteString("<!-- 格式：- [状态] D1 | 审批事项 | 选项与推荐 | 审批结论 -->\n")
		b.WriteString("<!-- 状态：[?] 待审批 · [x] 已批准 · [-] 已驳回 -->\n\n")
	} else {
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
	if len(data.Issues) == 0 {
		b.WriteString("<!-- 格式：- [状态] V1 | 负责人/提出者 | 问题或待复核点 | 复核结论 -->\n")
		b.WriteString("<!-- 状态：[!] 待处理 · [?] 待复核 · [x] 已复核 -->\n\n")
	} else {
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
	if len(data.Acceptance) == 0 {
		b.WriteString("<!-- 格式：- [状态] A1 | 验收项 | 交付物或验证方式 -->\n")
		b.WriteString("<!-- 状态：[ ] 待验收 · [x] 已验收 -->\n")
	} else {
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

func applySpaceBoardPatch(data SpaceBoardData, patch SpaceBoardPatch, defaultOwner string) SpaceBoardData {
	if patch.Goal != nil {
		data.Goal = strings.TrimSpace(*patch.Goal)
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

func buildSpaceSessionBoard(spaceID, sessionID, boardPath, markdown string, updatedAt int64) SpaceSessionBoard {
	data := parseSpaceBoardMarkdown(markdown)
	summary := computeSpaceBoardSummary(data)
	return SpaceSessionBoard{
		SpaceID:   spaceID,
		SessionID: sessionID,
		Path:      boardPath,
		Markdown:  markdown,
		Hash:      hashText(markdown),
		UpdatedAt: updatedAt,
		Data:      data,
		Summary:   summary,
	}
}

func (h *Host) cacheSpaceBoardLocked(runKey, boardHash string, summary SpaceBoardSummary) (hashChanged, summaryChanged bool) {
	if h.spaceBoardHashes == nil {
		h.spaceBoardHashes = map[string]string{}
	}
	if h.spaceBoardSummaries == nil {
		h.spaceBoardSummaries = map[string]SpaceBoardSummary{}
	}
	prevHash, hadHash := h.spaceBoardHashes[runKey]
	prevSummary, hadSummary := h.spaceBoardSummaries[runKey]
	h.spaceBoardHashes[runKey] = boardHash
	h.spaceBoardSummaries[runKey] = summary
	return !hadHash || prevHash != boardHash, !hadSummary || prevSummary != summary
}

func (h *Host) cachedSpaceBoardSummary(spaceID, sessionID string) *SpaceBoardSummary {
	runKey := spaceRunKey(spaceID, sessionID)
	h.spaceBoardMu.Lock()
	s, ok := h.spaceBoardSummaries[runKey]
	h.spaceBoardMu.Unlock()
	if !ok {
		return nil
	}
	if s.TotalTasks == 0 && s.PendingDecisions == 0 && s.OpenIssues == 0 && s.TotalAcceptance == 0 {
		return nil
	}
	cp := s
	return &cp
}

func (h *Host) clearSpaceBoardCache(spaceID, sessionID string) {
	h.spaceBoardMu.Lock()
	defer h.spaceBoardMu.Unlock()
	if sessionID != "" {
		runKey := spaceRunKey(spaceID, sessionID)
		delete(h.spaceBoardHashes, runKey)
		delete(h.spaceBoardSummaries, runKey)
		return
	}
	prefix := spaceID + "/"
	for k := range h.spaceBoardHashes {
		if strings.HasPrefix(k, prefix) {
			delete(h.spaceBoardHashes, k)
		}
	}
	for k := range h.spaceBoardSummaries {
		if strings.HasPrefix(k, prefix) {
			delete(h.spaceBoardSummaries, k)
		}
	}
}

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
	board := buildSpaceSessionBoard(spaceID, sid, boardPath, string(raw), updatedAt)
	h.cacheSpaceBoardLocked(spaceRunKey(spaceID, sid), board.Hash, board.Summary)
	return board, nil
}

func (h *Host) getSpaceSessionBoard(spaceID, sessionID string) (SpaceSessionBoard, error) {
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

func (h *Host) saveSpaceSessionBoard(spaceID, sessionID, markdown string) (SpaceSessionBoard, error) {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return SpaceSessionBoard{}, errors.New("协作空间不存在")
	}
	if !h.spaces.hasSession(spaceID, sessionID) {
		return SpaceSessionBoard{}, errors.New("协作会话不存在")
	}
	h.spaceBoardMu.Lock()
	cur, err := h.ensureSpaceSessionBoardLocked(sp, sessionID)
	if err != nil {
		h.spaceBoardMu.Unlock()
		return SpaceSessionBoard{}, err
	}
	norm := strings.ReplaceAll(markdown, "\r\n", "\n")
	if err := writeAtomic(cur.Path, []byte(norm)); err != nil {
		h.spaceBoardMu.Unlock()
		return SpaceSessionBoard{}, fmt.Errorf("保存会话 BOARD.md 失败：%w", err)
	}
	board := buildSpaceSessionBoard(cur.SpaceID, cur.SessionID, cur.Path, norm, now())
	_, summaryChanged := h.cacheSpaceBoardLocked(spaceRunKey(cur.SpaceID, cur.SessionID), board.Hash, board.Summary)
	h.spaceBoardMu.Unlock()

	h.pushSpaceBoard(board, summaryChanged)
	return board, nil
}

func (h *Host) patchSpaceSessionBoard(spaceID, sessionID string, patch SpaceBoardPatch, defaultOwner string) (SpaceSessionBoard, error) {
	sp, ok := h.spaces.get(spaceID)
	if !ok {
		return SpaceSessionBoard{}, errors.New("协作空间不存在")
	}
	if !h.spaces.hasSession(spaceID, sessionID) {
		return SpaceSessionBoard{}, errors.New("协作会话不存在")
	}
	h.spaceBoardMu.Lock()
	cur, err := h.ensureSpaceSessionBoardLocked(sp, sessionID)
	if err != nil {
		h.spaceBoardMu.Unlock()
		return SpaceSessionBoard{}, err
	}
	nextData := applySpaceBoardPatch(cur.Data, patch, defaultOwner)
	rendered := renderSpaceBoardMarkdown(nextData)
	if err := writeAtomic(cur.Path, []byte(rendered)); err != nil {
		h.spaceBoardMu.Unlock()
		return SpaceSessionBoard{}, fmt.Errorf("更新会话 BOARD.md 失败：%w", err)
	}
	board := buildSpaceSessionBoard(cur.SpaceID, cur.SessionID, cur.Path, rendered, now())
	_, summaryChanged := h.cacheSpaceBoardLocked(spaceRunKey(cur.SpaceID, cur.SessionID), board.Hash, board.Summary)
	h.spaceBoardMu.Unlock()

	h.pushSpaceBoard(board, summaryChanged)
	return board, nil
}

// syncSpaceSessionBoardFromDisk re-reads BOARD.md after a bot run completes so
// direct file edits (outside space_board_update) still push live UI updates.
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
	raw, err := os.ReadFile(boardPath)
	if err != nil {
		return
	}
	updatedAt := now()
	if info, serr := os.Stat(boardPath); serr == nil {
		updatedAt = info.ModTime().UnixMilli()
	}
	board := buildSpaceSessionBoard(spaceID, sessionID, boardPath, string(raw), updatedAt)

	h.spaceBoardMu.Lock()
	hashChanged, summaryChanged := h.cacheSpaceBoardLocked(runKey, board.Hash, board.Summary)
	h.spaceBoardMu.Unlock()
	if hashChanged {
		h.pushSpaceBoard(board, summaryChanged)
	}
}
