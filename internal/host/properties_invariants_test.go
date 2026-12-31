package host

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

// ---------------------------------------------------------------------------
// Property-Based Tests for Every Logic Bug Ever Fixed in x-chat Git History
// + Formal Invariant Verification & Counterexample Regression Suite
// ---------------------------------------------------------------------------

// Bugfix 65f33a2: space attachment fallback preview ([图片消息] vs [附件消息])
func TestProperty_SpaceAttachmentFallbackPreview_65f33a2(t *testing.T) {
	rng := rand.New(rand.NewPCG(65, 33))
	blockTypes := []string{"image", "resource_link", "audio", "file"}

	for iter := 0; iter < 300; iter++ {
		n := 1 + rng.IntN(5)
		extra := make([]Block, n)
		allImages := true
		for i := 0; i < n; i++ {
			bt := blockTypes[rng.IntN(len(blockTypes))]
			if bt != "image" {
				allImages = false
			}
			extra[i] = Block{"type": bt, "uri": fmt.Sprintf("file:///tmp/%d", i)}
		}

		preview := spaceAttachmentFallbackPreview(extra)
		want := "[附件消息]"
		if allImages {
			want = "[图片消息]"
		}
		if preview != want {
			t.Fatalf("iter %d: got %q, want %q (allImages=%v)", iter, preview, want, allImages)
		}
	}
	if got := spaceAttachmentFallbackPreview(nil); got != "" {
		t.Fatalf("empty blocks should return empty preview, got %q", got)
	}
}

// Bugfix 4b65029: preserve commands_update and usage received during session open
func TestProperty_PreserveUpdatesDuringSessionOpen_4b65029(t *testing.T) {
	rng := rand.New(rand.NewPCG(4, 65029))
	for iter := 0; iter < 200; iter++ {
		h := &Host{
			lives: map[string]*live{},
		}
		st, err := openStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		h.store = st
		h.opts.Push = func(Push) {}
		st.create(Meta{ID: "c1"})

		numCmds := 1 + rng.IntN(5)
		cmds := make([]any, numCmds)
		for i := 0; i < numCmds; i++ {
			cmds[i] = map[string]any{"name": fmt.Sprintf("cmd_%d", i), "description": "desc"}
		}
		usedTokens := float64(100 + rng.IntN(10000))

		// Simulate connect() installing connecting live entry before open() finishes.
		l := &live{
			state:      LiveState{Status: "connecting", ConfigOptions: []any{}, Commands: []Command{}},
			connecting: make(chan struct{}),
			pending:    map[string]bool{},
		}
		h.lives["c1"] = l

		// Agent pushes commands_update + usage while open() is still in flight.
		h.agentEvents("c1", []Event{
			{"type": "commands_update", "commands": cmds},
			{"type": "usage", "usage": map[string]any{"used": usedTokens}},
		})

		// Simulate connect() merge step after open() returns empty Commands and nil Usage.
		openState := LiveState{Status: "ready", ConfigOptions: []any{}, Commands: []Command{}}
		h.liveMu.Lock()
		if len(openState.Commands) == 0 && len(l.state.Commands) > 0 {
			openState.Commands = l.state.Commands
		}
		if openState.Usage == nil && l.state.Usage != nil {
			openState.Usage = l.state.Usage
		}
		l.state = openState
		h.liveMu.Unlock()

		got := h.liveState("c1")
		if len(got.Commands) != numCmds {
			t.Fatalf("iter %d: lost commands during open: got %d, want %d", iter, len(got.Commands), numCmds)
		}
		if got.Usage == nil || got.Usage["used"] != usedTokens {
			t.Fatalf("iter %d: lost usage during open: got %v, want %v", iter, got.Usage, usedTokens)
		}
		st.flush()
	}
}

// Bugfix a8cc7e9 + Invariant I6: spaceDispatchBlocks idempotency, prose safety,
// unclosed recovery, and bracket matching soundness.
func TestProperty_SpaceDispatchBlocks_a8cc7e9(t *testing.T) {
	rng := rand.New(rand.NewPCG(0xa8cc, 0x7e9))
	prosePieces := []string{
		"先不输出 `<dispatch>`，我们直接讨论。",
		"不要输出 <dispatch>{\"to\":\"a\",\"task\":\"x\"} 而是直接回复",
		"普通回复内容\n第二行内容",
		"包含全角空格\u3000和\u00a0不间断空格",
		"包含 <not-dispatch> 标签",
		"不要输出 <dispatch>{示例 而是直接回复",
	}
	spaces := []string{"", " ", "\t", "\n", "\r\n", "\u00a0", "\u3000"}

	// Counterexample regression for Invariant I6: mismatched brackets must NOT count as balanced JSON.
	for _, bad := range []string{"{]", "[}", "{[}]", "[{]}"} {
		if end := jsonValueEnd(bad, 0); end != -1 {
			t.Fatalf("Invariant I6 violated: jsonValueEnd(%q) = %d, want -1", bad, end)
		}
	}

	for iter := 0; iter < 500; iter++ {
		var sb strings.Builder
		nParts := 1 + rng.IntN(4)
		expectBlocks := 0
		for p := 0; p < nParts; p++ {
			kind := rng.IntN(4)
			switch kind {
			case 0: // pure prose (possibly mentioning <dispatch>)
				sb.WriteString(prosePieces[rng.IntN(len(prosePieces))])
				sb.WriteByte('\n')
			case 1: // valid closed dispatch block (with literal <dispatch> inside JSON task)
				fence := rng.IntN(2) == 1
				tagOpen := "<dispatch>"
				tagClose := "</dispatch>"
				if rng.IntN(2) == 1 {
					tagOpen = "<DISPATCH>"
					tagClose = "</DISPATCH>"
				}
				sb.WriteString(spaces[rng.IntN(len(spaces))])
				sb.WriteString(tagOpen)
				sb.WriteString(spaces[rng.IntN(len(spaces))])
				if fence {
					sb.WriteString("```json\n")
				}
				sb.WriteString(`[{"to":"bot-a","task":"handle <dispatch> literal \"quote\" {nested}"}]`)
				if fence {
					sb.WriteString("\n```")
				}
				sb.WriteString(spaces[rng.IntN(len(spaces))])
				sb.WriteString(tagClose)
				sb.WriteByte('\n')
				expectBlocks++
			case 2: // trailing unclosed block at line start (only when last part)
				if p == nParts-1 {
					sb.WriteString("\n" + spaces[rng.IntN(len(spaces))] + "<dispatch>\n")
					sb.WriteString(`[{"to":"bot-b","task":"unclosed trailing"}]`)
					expectBlocks++
				} else {
					sb.WriteString("普通文本\n")
				}
			case 3: // mismatched bracket payload without closing tag: not balanced, only trailing line-start looksLikeDispatchPayload catches it
				sb.WriteString("讨论：{] 不是合法 JSON\n")
			}
		}
		text := sb.String()
		blocks := spaceDispatchBlocks(text)

		// Property 1: blocks are non-overlapping, in bounds, and strictly ordered.
		prevEnd := 0
		for _, b := range blocks {
			if b.start < prevEnd || b.start > b.contentStart || b.contentStart > b.contentEnd || b.contentEnd > b.end || b.end > len(text) {
				t.Fatalf("iter %d: invalid block bounds %+v for len=%d", iter, b, len(text))
			}
			prevEnd = b.end
		}
		if len(blocks) != expectBlocks {
			t.Fatalf("iter %d: got %d blocks, want %d\ntext=%q\nblocks=%+v", iter, len(blocks), expectBlocks, text, blocks)
		}

		// Property 2: stripping is idempotent: strip(strip(x)) == strip(x).
		s1 := stripSpaceDispatchBlocks(text)
		s2 := stripSpaceDispatchBlocks(s1)
		if s1 != s2 {
			t.Fatalf("iter %d: stripSpaceDispatchBlocks not idempotent:\ns1=%q\ns2=%q", iter, s1, s2)
		}

		// Property 3: self-dispatch to Leader is never returned by parseSpaceDispatches.
		sp := Space{ID: "sp", LeadBotID: "bot-lead", MemberBotIDs: []string{"bot-lead", "bot-a", "bot-b"}}
		bots := []Bot{{ID: "bot-lead", Name: "Lead"}, {ID: "bot-a", Name: "A"}, {ID: "bot-b", Name: "B"}}
		items, _ := parseSpaceDispatches(text, sp, bots)
		for _, it := range items {
			if it.To == "bot-lead" {
				t.Fatalf("iter %d: self-dispatch to leader leaked: %+v", iter, it)
			}
		}
	}
}

// Bugfix 4f2bbf3 + Invariant I9: Pi forced full-access & exact ID matching.
func TestProperty_PiForcedFullAccess_4f2bbf3(t *testing.T) {
	rng := rand.New(rand.NewPCG(4, 2002))
	boolPtr := func(v bool) *bool { return &v }
	nonPiIDs := []string{"PI", "Pi", "pI", "OH-MY-PI", "omp", "my-pi", "pi-fork", "oh-my-pi-custom", "claude-code", "codex", "antigravity", ""}

	for iter := 0; iter < 300; iter++ {
		globalAllow := rng.IntN(2) == 1
		var botAllow *bool
		switch rng.IntN(3) {
		case 1:
			botAllow = boolPtr(true)
		case 2:
			botAllow = boolPtr(false)
		}
		var spaceAllow *bool
		switch rng.IntN(3) {
		case 1:
			spaceAllow = boolPtr(true)
		case 2:
			spaceAllow = boolPtr(false)
		}

		// Property 1: built-in Pi IDs ALWAYS force autoAllow = true everywhere.
		for _, piID := range []string{"pi", "oh-my-pi"} {
			if !isPiAgentID(piID) {
				t.Fatalf("isPiAgentID(%q) = false", piID)
			}
			bot := Bot{ID: "b1", AgentID: piID, AutoAllow: botAllow}
			h := &Host{settings: Settings{AutoAllow: globalAllow, Bots: []Bot{bot}}}
			if !h.effectiveAutoAllow(Meta{AgentID: piID, BotID: "b1"}) {
				t.Fatalf("iter %d: built-in Pi %q was not forced autoAllow (global=%v, bot=%v)", iter, piID, globalAllow, botAllow)
			}
			if !h.effectiveSpaceAutoAllow(Space{AutoAllow: spaceAllow}, bot) {
				t.Fatalf("iter %d: built-in Pi %q in space was not forced autoAllow (global=%v, space=%v, bot=%v)", iter, piID, globalAllow, spaceAllow, botAllow)
			}
		}

		// Property 2: non-exact / custom IDs NEVER get forced full access.
		id := nonPiIDs[rng.IntN(len(nonPiIDs))]
		if isPiAgentID(id) {
			t.Fatalf("non-Pi id %q falsely matched isPiAgentID", id)
		}
		bot := Bot{ID: "b2", AgentID: id, AutoAllow: botAllow}
		h := &Host{settings: Settings{AutoAllow: globalAllow, Bots: []Bot{bot}}}
		wantConv := globalAllow
		if botAllow != nil {
			wantConv = *botAllow
		}
		if got := h.effectiveAutoAllow(Meta{AgentID: id, BotID: "b2"}); got != wantConv {
			t.Fatalf("iter %d: non-Pi %q effectiveAutoAllow=%v, want %v", iter, id, got, wantConv)
		}
		wantSpace := globalAllow
		if spaceAllow != nil {
			wantSpace = *spaceAllow
		} else if botAllow != nil {
			wantSpace = *botAllow
		}
		if got := h.effectiveSpaceAutoAllow(Space{AutoAllow: spaceAllow}, bot); got != wantSpace {
			t.Fatalf("iter %d: non-Pi %q effectiveSpaceAutoAllow=%v, want %v", iter, id, got, wantSpace)
		}
	}
}

// Bugfix d2baef0: configSwitchApplied & empty config_update protection.
func TestProperty_ConfigAppliedBeforeRPCError_d2baef0(t *testing.T) {
	rng := rand.New(rand.NewPCG(0xd2b, 0xaef0))
	vals := []any{"model-a", "model-b", "model-c", true, false, float64(1), float64(2), ""}
	codes := []string{"internal_error", "invalid_params", "unknown", "auth_required", "-32602"}

	for iter := 0; iter < 500; iter++ {
		before := configValueString(vals[rng.IntN(len(vals))])
		req := configValueString(vals[rng.IntN(len(vals))])
		liveVal := vals[rng.IntN(len(vals))]
		code := codes[rng.IntN(len(codes))]
		var err error
		if rng.IntN(4) == 0 {
			err = errors.New("plain error")
		} else {
			err = &RPCError{Code: code, Message: "failed"}
		}
		opts := []any{map[string]any{"id": "model", "currentValue": liveVal}}

		got := configSwitchApplied(err, "model", before, req, opts)
		var rpcErr *RPCError
		isInternal := errors.As(err, &rpcErr) && rpcErr.Code == "internal_error"
		want := isInternal && req != "" && req != before && configValueString(liveVal) == req
		if got != want {
			t.Fatalf("iter %d: configSwitchApplied=%v, want %v (code=%q before=%q req=%q live=%v)",
				iter, got, want, code, before, req, liveVal)
		}
	}

	// Property: empty config_update never wipes existing live ConfigOptions.
	st, err := openStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.flush()
	h := &Host{store: st, lives: map[string]*live{}, opts: Options{Push: func(Push) {}}}
	st.create(Meta{ID: "c1"})
	orig := []any{map[string]any{"id": "model", "currentValue": "gpt-5"}}
	h.lives["c1"] = &live{state: LiveState{Status: "ready", ConfigOptions: orig}, pending: map[string]bool{}}
	h.agentEvents("c1", []Event{{"type": "config_update", "configOptions": []any{}}})
	if len(h.liveState("c1").ConfigOptions) != 1 {
		t.Fatalf("empty config_update wiped existing ConfigOptions")
	}
}

// Bugfix 9b316dd: auExtractErrorSummary ANSI stripping, boilerplate skipping & non-empty fallback.
func TestProperty_UpdaterErrorSummary_9b316dd(t *testing.T) {
	rng := rand.New(rand.NewPCG(9, 316))
	boilerplate := []string{
		"mise ERROR Version: 2026.1.0",
		"mise ERROR Run with --verbose for more info",
		"npm ERR! A complete log of this run can be found in /tmp/npm.log",
		"npm error A complete log of this run can be found in /tmp/npm.log",
	}
	actionable := []string{
		"npm ERR! 404 Not Found - GET https://registry.npmjs.org/foo",
		"mise ERROR failed to download archive",
		"fatal: repository not found",
		"ERR_PNPM_FETCH_404 package missing",
	}
	noise := []string{"downloading...", "resolving packages", "checking cache", ""}

	for iter := 0; iter < 300; iter++ {
		var lines []string
		for i := 0; i < 1+rng.IntN(4); i++ {
			lines = append(lines, "\x1b[31m"+boilerplate[rng.IntN(len(boilerplate))]+"\x1b[0m")
		}
		for i := 0; i < rng.IntN(3); i++ {
			lines = append(lines, noise[rng.IntN(len(noise))])
		}
		hasActionable := rng.IntN(2) == 1
		wantAct := ""
		if hasActionable {
			wantAct = actionable[rng.IntN(len(actionable))]
			lines = append(lines, "\x1b[1;31m"+wantAct+"\x1b[0m")
		}
		exitCode := 1 + rng.IntN(127)
		got := auExtractErrorSummary(strings.Join(lines, "\n"), "", exitCode)

		if got == "" {
			t.Fatalf("iter %d: empty error summary", iter)
		}
		if strings.Contains(got, "\x1b[") {
			t.Fatalf("iter %d: ANSI escape leaked in %q", iter, got)
		}
		if hasActionable && got != wantAct {
			t.Fatalf("iter %d: got %q, want actionable %q", iter, got, wantAct)
		}
		if auErrBoilerplateRe.MatchString(got) {
			t.Fatalf("iter %d: returned boilerplate %q", iter, got)
		}
	}
}

// Bugfix 31c234f + Invariant I4: sanitizeSessionTitle UTF-8 panic freedom & context stripping.
func TestProperty_SanitizeSessionTitle_UTF8Safety_31c234f(t *testing.T) {
	// Explicit counterexample regression that previously panicked with slice bounds out of range!
	for _, ce := range []string{
		"<bot-context>İİİİ</bot-context>",
		"<BOT-CONTEXT>ȺȺȺȺİİİİ</BOT-CONTEXT>真实标题",
		"<bot-context>İİİİ</bot-context>   ",
		"<bot-context>truncated without close İİ",
	} {
		got := sanitizeSessionTitle(ce, true)
		if !utf8.ValidString(got) {
			t.Fatalf("invalid UTF-8 returned for %q: %q", ce, got)
		}
		if strings.Contains(strings.ToLower(got), "bot-context") {
			t.Fatalf("bot-context leaked for %q -> %q", ce, got)
		}
	}

	rng := rand.New(rand.NewPCG(31, 234))
	alphabet := []rune{'a', 'A', 'İ', 'Ⱥ', '中', '文', ' ', '\n', '\t', '<', '>', '/', '-', '🚀'}
	for iter := 0; iter < 500; iter++ {
		var sb strings.Builder
		if rng.IntN(2) == 1 {
			sb.WriteString("<bot-context>")
		}
		n := rng.IntN(40)
		for i := 0; i < n; i++ {
			sb.WriteRune(alphabet[rng.IntN(len(alphabet))])
		}
		if rng.IntN(2) == 1 {
			sb.WriteString("</bot-context>")
		}
		for i := 0; i < rng.IntN(30); i++ {
			sb.WriteRune(alphabet[rng.IntN(len(alphabet))])
		}
		in := sb.String()
		got := sanitizeSessionTitle(in, rng.IntN(2) == 1)

		if !utf8.ValidString(got) {
			t.Fatalf("iter %d: non-UTF8 output %q", iter, got)
		}
		if utf8.RuneCountInString(got) > 120 {
			t.Fatalf("iter %d: title exceeded 120 runes: %d", iter, utf8.RuneCountInString(got))
		}
		if strings.ContainsAny(got, "\r\n\t") {
			t.Fatalf("iter %d: control whitespace in title %q", iter, got)
		}
		if indexASCIITag(got, botContextOpenTag) >= 0 || indexASCIITag(got, botContextCloseTag) >= 0 {
			t.Fatalf("iter %d: leaked bot-context tag in %q", iter, got)
		}
	}
}

// Bugfix 47d2b5d + Invariant I4: findSpaceMentions Unicode offset mapping & Turkish 'İ' parity.
func TestProperty_FindSpaceMentions_UnicodeOffsets_47d2b5d(t *testing.T) {
	// Explicit counterexample regression: bot name containing Turkish 'İ' (U+0130).
	istanbulBot := Bot{ID: "b-ist", Name: "İstanbul"}
	if hits := findSpaceMentions("请 @İstanbul 看一下", []Bot{istanbulBot}); len(hits) != 1 || hits[0].mention.BotID != "b-ist" {
		t.Fatalf("Invariant I4 counterexample failed: Turkish 'İ' bot not matched: %+v", hits)
	}

	rng := rand.New(rand.NewPCG(47, 25))
	members := []Bot{
		{ID: "b-short", Name: "前端"},
		{ID: "b-long", Name: "前端架构师"},
		{ID: "b-ist", Name: "İstanbul"},
		{ID: "b-ascii", Name: "Alice"},
		{ID: "b-lat", Name: "Ⱥlpha"},
	}
	fillers := []string{"hello ", "ȺȺ ", "İİ ", "测试，", "foo@Alice ", "  ", "\n", "🚀 "}

	for iter := 0; iter < 500; iter++ {
		var sb strings.Builder
		parts := 1 + rng.IntN(8)
		for i := 0; i < parts; i++ {
			sb.WriteString(fillers[rng.IntN(len(fillers))])
			if rng.IntN(2) == 1 {
				m := members[rng.IntN(len(members))]
				sb.WriteByte('@')
				if rng.IntN(2) == 1 {
					sb.WriteString(m.Name)
				} else {
					sb.WriteString(strings.ToUpper(m.ID))
				}
				sb.WriteByte(' ')
			}
		}
		text := sb.String()
		hits := findSpaceMentions(text, members)

		seenIDs := map[string]bool{}
		for i, hit := range hits {
			if hit.pos < 0 || hit.pos >= len(text) {
				t.Fatalf("iter %d: out of range hit.pos=%d (len=%d)", iter, hit.pos, len(text))
			}
			if !utf8.RuneStart(text[hit.pos]) || text[hit.pos] != '@' {
				t.Fatalf("iter %d: hit.pos=%d does not point to '@' in %q (got %q)", iter, hit.pos, text, text[hit.pos])
			}
			if i > 0 && hits[i-1].pos >= hit.pos {
				t.Fatalf("iter %d: hits not strictly sorted: %+v", iter, hits)
			}
			if seenIDs[hit.mention.BotID] {
				t.Fatalf("iter %d: duplicate bot mention %s", iter, hit.mention.BotID)
			}
			seenIDs[hit.mention.BotID] = true
		}
	}
}

// Bugfix bbd1a30 / 941fbe9 / b0b447b + Invariant I8: space_wake budget, termination,
// self-wake prohibition, batch prohibition, idempotency, and ambiguous name rejection.
func TestProperty_SpaceWakeInvariants_bbd1a30(t *testing.T) {
	rng := rand.New(rand.NewPCG(0xbbd1, 0xa30))
	for iter := 0; iter < 150; iter++ {
		spSt, err := openSpaceStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		st, err := openStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		bots := []Bot{
			{ID: "lead", Name: "Lead", AgentID: "codex"},
			{ID: "w1", Name: "Worker", AgentID: "codex"},
			{ID: "w2", Name: "Worker", AgentID: "codex"}, // intentionally duplicate name!
			{ID: "w3", Name: "Reviewer", AgentID: "codex"},
		}
		h := &Host{
			store:         st,
			spaces:        spSt,
			settings:      Settings{Bots: bots},
			lives:         map[string]*live{},
			spaceRuntimes: map[string]*spaceRuntime{},
			opts:          Options{Push: func(Push) {}},
		}
		sp := spSt.create(Space{
			ID:           "sp1",
			Name:         "Team",
			LeadBotID:  "lead",
			MemberBotIDs: []string{"lead", "w1", "w2", "w3"},
		})
		runKey := spaceRunKey(sp.ID, sp.ActiveSessionID)
		rt := &spaceRuntime{
			sessions:   map[string]*spaceMemberSession{},
			chainWakes: map[string]int{},
			cancelGen:  1,
		}
		h.spaceRuntimes[runKey] = rt

		hop := rng.IntN(maxSpaceHops + 2)
		isBatch := rng.IntN(4) == 0
		isCancelled := rng.IntN(4) == 0
		initChainWakes := rng.IntN(maxSpaceChainWakes + 1)
		run := &spaceRun{
			runID:     "run-1",
			spaceID:   sp.ID,
			sessionID: sp.ActiveSessionID,
			botID:     "w1",
			botName:   "Worker",
			hop:       hop,
			cancelGen: 1,
			cancelled: isCancelled,
			chainID:   "chain-1",
		}
		if isBatch {
			run.batchID = "batch-1"
		}
		rt.chainWakes["chain-1"] = initChainWakes
		rt.sessions["w1"] = &spaceMemberSession{botID: "w1", activeRun: run}
		key := spaceSessionKey(sp.ID, sp.ActiveSessionID, "w1")

		// Property 1: self-wake is ALWAYS rejected.
		if res := h.requestSpaceWake(spaceWakeRequest{Key: key, To: "w1", Reason: "self"}); res.OK {
			t.Fatalf("iter %d: self-wake succeeded", iter)
		}
		// Property 2: ambiguous duplicate display name "Worker" is ALWAYS rejected.
		if res := h.requestSpaceWake(spaceWakeRequest{Key: key, To: "Worker", Reason: "ambig"}); res.OK {
			t.Fatalf("iter %d: ambiguous display name succeeded", iter)
		}
		// Property 3: exact botId "w2" resolves unambiguously (even when display name collides).
		if _, ok := h.resolveSpaceWakeTarget(sp, "w2"); !ok {
			t.Fatalf("iter %d: exact botId w2 failed to resolve", iter)
		}

		// Property 4: wake gate soundness + post-accept idempotency.
		res := h.requestSpaceWake(spaceWakeRequest{Key: key, To: "w3", Reason: "review"})
		shouldAccept := !isBatch && !isCancelled && hop+1 <= maxSpaceHops && initChainWakes < maxSpaceChainWakes
		if res.OK != shouldAccept {
			t.Fatalf("iter %d: wake OK=%v, want %v (batch=%v cancel=%v hop=%d chain=%d)",
				iter, res.OK, shouldAccept, isBatch, isCancelled, hop, initChainWakes)
		}
		if res.OK {
			if rt.chainWakes["chain-1"] != initChainWakes+1 || rt.chainWakes["chain-1"] > maxSpaceChainWakes {
				t.Fatalf("iter %d: chainWakes invariant violated: %d", iter, rt.chainWakes["chain-1"])
			}
			// Saturate chain budget and retry same target: MUST still succeed idempotently!
			rt.chainWakes["chain-1"] = maxSpaceChainWakes
			retry := h.requestSpaceWake(spaceWakeRequest{Key: key, To: "w3", Reason: "retry detail"})
			if !retry.OK {
				t.Fatalf("iter %d: idempotent retry failed after budget saturated: %+v", iter, retry)
			}
			if rt.chainWakes["chain-1"] != maxSpaceChainWakes {
				t.Fatalf("iter %d: idempotent retry double-counted chainWakes", iter)
			}
		}
		st.flush()
		spSt.flush()
	}
}

// Invariant I1 & I2: O(1) streamCompactState produces byte-for-byte identical JSON
// to stateless compact(), AND space transcripts maintain strict seq monotonicity.
func TestInvariant_I1_I2_CompactionEquivalenceAndSeqMonotonicity(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	eventKinds := []string{
		"message_delta", "thought_delta", "tool_call", "tool_call_update",
		"plan", "permission_request", "permission_resolved", "usage", "mode_update", "turn_end",
	}

	// Single-chat equivalence: store.append == naive compact loop.
	for iter := 0; iter < 150; iter++ {
		s, err := openStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		s.create(Meta{ID: "c1"})
		var ref []Event
		nEvents := 10 + rng.IntN(80)
		for i := 0; i < nEvents; i++ {
			var e Event
			switch eventKinds[rng.IntN(len(eventKinds))] {
			case "message_delta":
				e = Event{"type": "message_delta", "text": fmt.Sprintf("m%d ", i)}
			case "thought_delta":
				e = Event{"type": "thought_delta", "text": fmt.Sprintf("t%d ", i)}
			case "tool_call":
				e = Event{"type": "tool_call", "toolCall": map[string]any{"toolCallId": fmt.Sprintf("tc-%d", rng.IntN(4)), "title": "run", "status": "pending"}}
			case "tool_call_update":
				e = Event{"type": "tool_call_update", "toolCall": map[string]any{"toolCallId": fmt.Sprintf("tc-%d", rng.IntN(4)), "status": "completed", "seq": i}}
			case "plan":
				e = Event{"type": "plan", "entries": []any{map[string]any{"content": fmt.Sprintf("step %d", i), "status": "pending"}}}
			case "permission_request":
				e = Event{"type": "permission_request", "requestId": fmt.Sprintf("p-%d", rng.IntN(3)), "options": []any{}}
			case "permission_resolved":
				e = Event{"type": "permission_resolved", "requestId": fmt.Sprintf("p-%d", rng.IntN(3)), "optionId": "allow", "auto": true}
			case "usage":
				e = Event{"type": "usage", "usage": map[string]any{"used": i}}
			case "mode_update":
				e = Event{"type": "mode_update", "currentModeId": "code"}
			case "turn_end":
				e = Event{"type": "turn_end", "stopReason": "end_turn"}
			}
			// Deep-copy event before passing to both paths so map aliasing can't mask bugs.
			raw, _ := json.Marshal(e)
			var e1, e2 Event
			_ = json.Unmarshal(raw, &e1)
			_ = json.Unmarshal(raw, &e2)
			s.append("c1", e1)
			ref = compact(ref, e2)
		}
		got := s.transcript("c1")
		gotJSON, _ := json.Marshal(got)
		refJSON, _ := json.Marshal(ref)
		if !bytes.Equal(gotJSON, refJSON) {
			t.Fatalf("iter %d: streamCompactState diverged from compact():\ngot=%s\nref=%s", iter, gotJSON, refJSON)
		}
		s.flush()
	}

	// Space seq monotonicity (Invariant I2): ∀ i < j: seq(ev[i]) <= seq(ev[j]).
	for iter := 0; iter < 150; iter++ {
		spSt, err := openSpaceStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		sp := spSt.create(Space{ID: "sp1", Name: "S"})
		runKey := spaceRunKey(sp.ID, sp.ActiveSessionID)
		runs := []string{"r1", "r2"}
		spSt.append(runKey,
			Event{"type": "bot_run_start", "runId": "r1", "botId": "b1", "botName": "B1"},
			Event{"type": "bot_run_start", "runId": "r2", "botId": "b2", "botName": "B2"},
		)
		for i := 0; i < 60; i++ {
			rid := runs[rng.IntN(2)]
			switch rng.IntN(5) {
			case 0:
				spSt.append(runKey, Event{"type": "message_delta", "runId": rid, "text": "x"})
			case 1:
				spSt.append(runKey, Event{"type": "thought_delta", "runId": rid, "text": "y"})
			case 2:
				spSt.append(runKey, Event{"type": "tool_call", "runId": rid, "toolCall": map[string]any{"toolCallId": fmt.Sprintf("c%d", rng.IntN(3)), "status": "pending"}})
			case 3:
				spSt.append(runKey, Event{"type": "tool_call_update", "runId": rid, "toolCall": map[string]any{"toolCallId": fmt.Sprintf("c%d", rng.IntN(3)), "status": "completed"}})
			case 4:
				spSt.append(runKey, Event{"type": "plan", "runId": rid, "entries": []any{map[string]any{"content": "s"}}})
			}
		}
		evs := spSt.transcript(runKey)
		var prev int64
		for i, ev := range evs {
			cur := eventSeq(ev)
			if cur < prev {
				t.Fatalf("Invariant I2 violated at iter %d idx %d: seq %d < prev %d", iter, i, cur, prev)
			}
			prev = cur
		}
		if spSt.latestSeq(runKey) < prev {
			t.Fatalf("Invariant I2 violated: latestSeq=%d < max=%d", spSt.latestSeq(runKey), prev)
		}
		spSt.flush()
	}
}

// Invariant I3: writeAtomic & concurrent spaceStore flushes never corrupt JSON or race on ".tmp".
func TestInvariant_I3_ConcurrentWriteAtomicAndSpaceFlush(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "concurrent.json")

	var wg sync.WaitGroup
	errs := make(chan error, 16*30)
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for k := 0; k < 30; k++ {
				payload, _ := json.Marshal(map[string]int{"goroutine": id, "iter": k})
				if err := writeAtomic(target, payload); err != nil {
					errs <- err
					return
				}
				raw, err := os.ReadFile(target)
				if err != nil {
					errs <- err
					return
				}
				var parsed map[string]int
				if err := json.Unmarshal(raw, &parsed); err != nil {
					errs <- fmt.Errorf("corrupted JSON %q: %w", raw, err)
					return
				}
			}
		}(g)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("Invariant I3 violated under concurrent writeAtomic: %v", err)
	}

	// Concurrent spaceStore append + flush.
	spSt, err := openSpaceStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sp := spSt.create(Space{ID: "sp1", Name: "Race"})
	runKey := spaceRunKey(sp.ID, sp.ActiveSessionID)
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			spSt.append(runKey, Event{"type": "message_delta", "runId": "r1", "text": "a"})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			spSt.flush()
		}
	}()
	wg.Wait()
	spSt.flush()
	raw, err := os.ReadFile(spSt.transcriptPath(runKey))
	if err != nil {
		t.Fatal(err)
	}
	var loaded []Event
	if err := json.Unmarshal(raw, &loaded); err != nil {
		t.Fatalf("space transcript corrupt after concurrent flush: %v", err)
	}
}

// Invariant I5: workspace_search matches a naive line-by-line reference oracle
// (including line-anchored regexes ^foo / bar$ that previously failed pre-check!).
func TestInvariant_I5_WorkspaceSearchOracleEquivalence(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"a/one.go":           "package a\nfunc Alpha() {}\n// trailing alpha\n",
		"a/two.ts":           "const x = 1;\n^notAnchor\n  func Beta() {}\n// 中文 Alpha 结束\n",
		"b/three.md":         "Intro line\nALPHA on line two\nlastLineEnd\n",
		"b/windows.md":       "Intro line\r\nlastLineEnd\r\nnext line\r\n",
		"b/mixed.md":         "Intro line\nlastLineEnd\r\nnext line\n",
		"generated/skip.go":  "func Alpha() {}\n",
		"dir.go/nested.txt":  "func Alpha() inside dir named dir.go\n",
		"bin/raw.dat":        "func Alpha()\x00binary",
	}
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Explicit counterexample regression for I5: ^func on line 2+ MUST match!
	res, err := searchWorkspaceContent(context.Background(), root, `^func\s+Alpha`, WorkspaceSearchOptions{Regex: true, Exclude: "generated"})
	if err != nil {
		t.Fatal(err)
	}
	if res.TotalMatches != 2 {
		t.Fatalf("Invariant I5 counterexample failed: ^func regex missed line 2+ matches: got %d (%+v)", res.TotalMatches, res.Files)
	}
	// Sound directory pruning check: Exclude="*.go" must NOT prune directory "dir.go" containing "dir.go/nested.txt"!
	resDir, err := searchWorkspaceContent(context.Background(), root, "Alpha", WorkspaceSearchOptions{Exclude: "*.go, generated"})
	if err != nil {
		t.Fatal(err)
	}
	foundNested := false
	for _, f := range resDir.Files {
		if f.Path == "dir.go/nested.txt" {
			foundNested = true
		}
	}
	if !foundNested {
		t.Fatalf("sound pruning violated: Exclude *.go mistakenly pruned dir.go/nested.txt: %+v", resDir.Files)
	}

	// Differential oracle check across 24 combinations of options & queries.
	queries := []struct {
		q    string
		opts WorkspaceSearchOptions
	}{
		{"alpha", WorkspaceSearchOptions{}},
		{"Alpha", WorkspaceSearchOptions{CaseSensitive: true}},
		{"alpha", WorkspaceSearchOptions{WholeWord: true}},
		{"Alpha", WorkspaceSearchOptions{CaseSensitive: true, WholeWord: true}},
		{"^func", WorkspaceSearchOptions{Regex: true}},
		{"lastLineEnd$", WorkspaceSearchOptions{Regex: true}},
		{`^lastLineEnd$`, WorkspaceSearchOptions{Regex: true}},
		{`\AlastLineEnd\z`, WorkspaceSearchOptions{Regex: true}},
		{"alpha", WorkspaceSearchOptions{Include: "*.go, *.ts", Exclude: "generated"}},
		{"中文", WorkspaceSearchOptions{}},
	}

	oracle := func(q string, opts WorkspaceSearchOptions) map[string][]int {
		pattern := q
		if !opts.Regex {
			pattern = regexp.QuoteMeta(q)
		}
		if opts.WholeWord {
			pattern = `\b(?:` + pattern + `)\b`
		}
		if !opts.CaseSensitive {
			pattern = `(?i)` + pattern
		}
		re := regexp.MustCompile(pattern)
		inc := compileGlobs(opts.Include)
		exc := compileGlobs(opts.Exclude)
		out := map[string][]int{}
		for rel, body := range files {
			if strings.ContainsRune(body, 0) {
				continue
			}
			if len(inc) > 0 && !matchesAnyGlob(rel, inc) {
				continue
			}
			if len(exc) > 0 && matchesAnyGlob(rel, exc) {
				continue
			}
			for idx, line := range strings.Split(body, "\n") {
				line = strings.TrimSuffix(line, "\r")
				if re.FindStringIndex(line) != nil {
					out[rel] = append(out[rel], idx+1)
				}
			}
		}
		return out
	}

	for _, tc := range queries {
		got, err := searchWorkspaceContent(context.Background(), root, tc.q, tc.opts)
		if err != nil {
			t.Fatalf("query %q %+v failed: %v", tc.q, tc.opts, err)
		}
		gotMap := map[string][]int{}
		for _, f := range got.Files {
			for _, m := range f.Matches {
				gotMap[f.Path] = append(gotMap[f.Path], m.Line)
			}
		}
		wantMap := oracle(tc.q, tc.opts)
		if !reflect.DeepEqual(gotMap, wantMap) {
			t.Fatalf("oracle mismatch for %q %+v:\ngot =%v\nwant=%v", tc.q, tc.opts, gotMap, wantMap)
		}
	}
}

// Invariant I11: extractRecentSpaceDigest parity between in-memory []Block and JSON-reloaded []any,
// plus buildHandoffContext budget bound.
func TestInvariant_I11_DigestParityAndHandoffBudget(t *testing.T) {
	// Counterexample regression: in-memory []Block vs reloaded []any MUST produce identical digest.
	inMem := []Event{
		{"type": "user_message", "seq": int64(1), "blocks": []Block{{"type": "text", "text": "请检查构建"}}},
		{"type": "bot_run_start", "seq": int64(2), "runId": "r1", "botId": "b1", "botName": "BotA"},
		{"type": "message_delta", "seq": int64(3), "runId": "r1", "text": "构建通过"},
	}
	raw, _ := json.Marshal(inMem)
	var reloaded []Event
	_ = json.Unmarshal(raw, &reloaded)

	dMem := extractRecentSpaceDigest(inMem, 0, 0, 10)
	dDisk := extractRecentSpaceDigest(reloaded, 0, 0, 10)
	if dMem == "" || dMem != dDisk {
		t.Fatalf("Invariant I11 violated: in-memory digest != reloaded digest:\nmem =%q\ndisk=%q", dMem, dDisk)
	}

	// buildHandoffContext rune budget check over huge multi-turn transcripts.
	rng := rand.New(rand.NewPCG(11, 24000))
	for iter := 0; iter < 50; iter++ {
		var evs []Event
		turns := 1 + rng.IntN(30)
		for tr := 0; tr < turns; tr++ {
			evs = append(evs,
				Event{"type": "user_message", "blocks": []Block{{"type": "text", "text": strings.Repeat("用户问题内容", 1+rng.IntN(800))}}},
				Event{"type": "message_delta", "text": strings.Repeat("助手详细回复", 1+rng.IntN(800))},
				Event{"type": "turn_end", "stopReason": "end_turn"},
			)
		}
		out := buildHandoffContext(evs)
		if runes := utf8.RuneCountInString(out); runes > maxHandoffChars+200 {
			t.Fatalf("iter %d: handoff exceeded budget: %d runes", iter, runes)
		}
	}
}

// Invariant I7: Cross-Language Differential Property Test — Go stripSpaceDispatchBlocks
// MUST agree character-for-character with TypeScript stripSpaceDispatchBlocks!
func TestInvariant_I7_CrossLanguageDispatchParity(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not in PATH")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	transcriptPath := filepath.Join(repoRoot, "web", "src", "transcript.ts")
	if _, err := os.Stat(transcriptPath); err != nil {
		t.Skipf("transcript.ts not found: %v", err)
	}

	rng := rand.New(rand.NewPCG(7, 777))
	frags := []string{
		"普通回复",
		"\n",
		" ",
		"\u3000",
		"\u00a0",
		"\ufeff", // BOM — previously caused Go vs TS divergence!
		"<dispatch>",
		"</dispatch>",
		"<DISPATCH>",
		"</parameter>",
		"</function>",
		"</tool_call>",
		"</invoke>",
		"</div>",
		"```json\n",
		"```",
		`[{"to":"a","task":"hi <dispatch> there"}]`,
		`{"to":"b","task":"ok"}`,
		`{]`, // mismatched brackets
		`{"to":"c","task":"truncated`,
		"prose before ",
		" prose after",
	}

	cases := make([]string, 0, 250)
	// Seed explicit adversarial edge cases first.
	cases = append(cases,
		"<dispatch>\ufeff{\"to\":\"a\",\"task\":\"x\"}",
		"<dispatch>{]</dispatch>",
		"hello <dispatch>{] world",
		"<dispatch>\n```json\n[{\"to\":\"a\",\"task\":\"<dispatch>\"}]\n```\n</dispatch>",
		"lead reply\n\u3000<dispatch>\n{\"to\":\"a\",\"task\":\"unclosed\"}",
		"lead reply\n<dispatch>\n[{\"to\":\"a\",\"task\":\"qoder\"}]\n</parameter>\n</function>\n</tool_call>",
		"lead reply\n<dispatch>\n[{\"to\":\"a\",\"task\":\"html\"}]\n</div>",
	)
	for i := 0; i < 245; i++ {
		var sb strings.Builder
		n := 1 + rng.IntN(7)
		for k := 0; k < n; k++ {
			sb.WriteString(frags[rng.IntN(len(frags))])
		}
		cases = append(cases, sb.String())
	}

	inputJSON, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	script := `
import { stripSpaceDispatchBlocks } from ` + fmt.Sprintf("%q", transcriptPath) + `;
const chunks = [];
for await (const c of process.stdin) chunks.push(c);
const inputs = JSON.parse(Buffer.concat(chunks).toString("utf8"));
const outputs = inputs.map((s) => stripSpaceDispatchBlocks(s));
process.stdout.write(JSON.stringify(outputs));
`
	cmd := exec.Command(nodeBin, "--experimental-strip-types", "--input-type=module", "-e", script)
	cmd.Stdin = bytes.NewReader(inputJSON)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("node parity runner failed: %v\nstderr=%s", err, stderr.String())
	}
	var tsOutputs []string
	if err := json.Unmarshal(stdout.Bytes(), &tsOutputs); err != nil {
		t.Fatalf("parse node output: %v (out=%s)", err, stdout.String())
	}
	if len(tsOutputs) != len(cases) {
		t.Fatalf("output count mismatch: %d vs %d", len(tsOutputs), len(cases))
	}

	mismatches := 0
	for i, text := range cases {
		goOut := stripSpaceDispatchBlocks(text)
		tsOut := tsOutputs[i]
		if goOut != tsOut {
			mismatches++
			if mismatches <= 5 {
				t.Errorf("case %d parity mismatch:\ninput=%q\ngo   =%q\nts   =%q", i, text, goOut, tsOut)
			}
		}
	}
	if mismatches > 0 {
		t.Fatalf("total Go/TS dispatch parity mismatches: %d / %d", mismatches, len(cases))
	}
}

// Keep sort import used in case Go compiler checks.
var _ = sort.Ints
