package host

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	spaceV2SchemaVersion   = 2
	spaceV2ShardMaxBytes   = 2 << 20
	spaceV2ShardMaxEvents  = 2000
	spaceV2IndexMaxItems   = 200
	spaceV2IndexMaxBytes   = 256 << 10
	spaceV2ToolDetailLimit = 64 << 10
	spaceV2QueueSize       = 256
	spaceV2ResumeMaxItems  = 64
)

type spaceEventRecord struct {
	Seq       int64  `json:"seq"`
	UpdateSeq int64  `json:"updateSeq"`
	EventID   string `json:"eventId"`
	Event     Event  `json:"event"`
	Checksum  string `json:"checksum"`
}

type spaceShardTrailer struct {
	Type       string `json:"type"`
	EventCount int    `json:"eventCount"`
	SeqStart   int64  `json:"seqStart"`
	SeqEnd     int64  `json:"seqEnd"`
}

type spaceItemLocator struct {
	SpaceID   string         `json:"spaceId"`
	SessionID string         `json:"sessionId"`
	PageID    string         `json:"pageId"`
	Item      SpaceIndexItem `json:"item"`
}

type spaceActiveItem struct {
	item         SpaceIndexItem
	file         *os.File
	ref          SpaceShardRef
	eventIDs     map[string]string
	lastEventID  string
	lastType     string
	lastRunID    string
	recordCount  int
	locatorDirty bool
}

type spaceSessionRepository struct {
	mu sync.Mutex

	store     *spaceStore
	spaceID   string
	sessionID string
	runKey    string
	root      string
	gate      chan struct{}

	manifest   SpaceSessionManifest
	latestPage *SpaceIndexPage
	pages      map[string]*SpaceIndexPage
	pageOrder  []string
	active     map[string]*spaceActiveItem
	dirtyItems map[string]*spaceActiveItem
	itemByRun  map[string]string
	itemPage   map[string]string // itemID -> page carrying its index entry, filled at open
	seq        int64
	pageSeq    uint64
	dirty      bool
	busy       atomic.Bool
	state      atomic.Bool // manifest.StorageState == SpaceStorageV2, fixed at open
	closed     bool
	write      func(string, []byte) error
}

func (r *spaceSessionRepository) refreshBusyLocked() {
	r.busy.Store(r.dirty || len(r.active) > 0)
}

func newSpaceSessionRepository(s *spaceStore, spaceID, sessionID string, sess SpaceSession) (*spaceSessionRepository, error) {
	r := &spaceSessionRepository{
		store:      s,
		spaceID:    spaceID,
		sessionID:  sessionID,
		runKey:     spaceRunKey(spaceID, sessionID),
		root:       s.sessionDir(spaceID, sessionID),
		gate:       make(chan struct{}, spaceV2QueueSize),
		pages:      map[string]*SpaceIndexPage{},
		active:     map[string]*spaceActiveItem{},
		dirtyItems: map[string]*spaceActiveItem{},
		itemByRun:  map[string]string{},
		itemPage:   map[string]string{},
		write:      writeSpaceAtomicDurable,
	}
	if err := r.open(sess); err != nil {
		return nil, err
	}
	r.state.Store(r.manifest.StorageState == SpaceStorageV2)
	return r, nil
}

func (r *spaceSessionRepository) open(sess SpaceSession) error {
	manifestPath := filepath.Join(r.root, "session.json")
	b, err := os.ReadFile(manifestPath)
	if err == nil {
		var manifest SpaceSessionManifest
		if err := json.Unmarshal(b, &manifest); err != nil {
			return fmt.Errorf("decode space manifest: %w", err)
		}
		if manifest.SchemaVersion != spaceV2SchemaVersion || manifest.SpaceID != r.spaceID || manifest.SessionID != r.sessionID {
			return errors.New("invalid space session manifest")
		}
		r.manifest = manifest
		if manifest.StorageState != SpaceStorageV2 {
			return nil
		}
		r.seq = manifest.LatestSeq
		if manifest.IndexHead != "" {
			page, err := r.readPage(manifest.IndexHead)
			if err != nil {
				return err
			}
			r.latestPage = page
			r.pages[page.PageID] = page
			r.touchPageLocked(page.PageID)
			for _, item := range page.Items {
				r.itemPage[item.ItemID] = page.PageID
				if item.Kind == "bot_run" {
					r.itemByRun[item.ItemID] = item.ItemID
				}
				if !item.Shard.Sealed {
					if err := r.openActiveItem(item, page.PageID); err != nil {
						return err
					}
				}
			}
		}
		for _, run := range manifest.OpenRuns {
			r.itemByRun[run.RunID] = run.ItemID
			if r.active[run.ItemID] != nil {
				continue
			}
			locator, err := r.readLocator(run.ItemID)
			if err != nil {
				return err
			}
			if locator.PageID != "" {
				r.itemPage[run.ItemID] = locator.PageID
			}
			if !locator.Item.Shard.Sealed {
				if err := r.openActiveItem(locator.Item, locator.PageID); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := os.Stat(filepath.Join(r.root, "transcript.json")); err == nil {
		r.manifest = SpaceSessionManifest{
			SchemaVersion: spaceV2SchemaVersion,
			SpaceID:       r.spaceID,
			SessionID:     r.sessionID,
			Name:          sess.Name,
			Preview:       sess.Preview,
			Archived:      sess.Archived,
			CreatedAt:     sess.CreatedAt,
			UpdatedAt:     sess.UpdatedAt,
			StorageState:  SpaceStorageLegacy,
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	now := now()
	r.manifest = SpaceSessionManifest{
		SchemaVersion: spaceV2SchemaVersion,
		SpaceID:       r.spaceID,
		SessionID:     r.sessionID,
		Name:          sess.Name,
		Preview:       sess.Preview,
		Archived:      sess.Archived,
		CreatedAt:     sess.CreatedAt,
		UpdatedAt:     now,
		StorageState:  SpaceStorageV2,
	}
	r.latestPage = r.newPageLocked()
	r.manifest.IndexHead = r.latestPage.PageID
	if err := r.persistPageLocked(r.latestPage); err != nil {
		return err
	}
	if err := r.persistManifestLocked(); err != nil {
		return err
	}
	return nil
}

func (r *spaceSessionRepository) newPageLocked() *SpaceIndexPage {
	r.pageSeq++
	pageID := fmt.Sprintf("page-%020d-%020d-%08d", r.seq+1, r.seq, r.pageSeq)
	return &SpaceIndexPage{
		PageID:    pageID,
		SpaceID:   r.spaceID,
		SessionID: r.sessionID,
		SeqStart:  r.seq + 1,
		SeqEnd:    r.seq,
		Items:     []SpaceIndexItem{},
	}
}

// storageState is fixed when the repository opens. Reading it must never take
// r.mu: callers hold s.mu and repository writes call back into the store, so a
// lock here inverts the two locks and deadlocks.
func (r *spaceSessionRepository) storageState() SpaceStorageState {
	if r.state.Load() {
		return SpaceStorageV2
	}
	return SpaceStorageLegacy
}

func (r *spaceSessionRepository) append(events ...Event) ([]Event, error) {
	select {
	case r.gate <- struct{}{}:
		defer func() { <-r.gate }()
	default:
		return nil, errors.New("协作会话写入队列已满")
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, errors.New("协作会话已删除")
	}
	if r.manifest.StorageState != SpaceStorageV2 {
		return nil, errors.New("协作会话尚未切换到 v2 存储")
	}

	artifacts := &spaceArtifactStore{root: r.root}
	normalizedEvents := make([]Event, 0, len(events))
	for _, event := range events {
		prepared := cloneSpaceEventValue(event).(Event)
		if err := externalizeSpaceToolEvent(prepared, r.root, r.write); err != nil {
			return nil, err
		}
		normalized, err := normalizeSpaceEvent(prepared, artifacts)
		if err != nil {
			return nil, err
		}
		normalizedEvents = append(normalizedEvents, normalized)
	}
	stamped := make([]Event, 0, len(normalizedEvents))
	for _, normalized := range normalizedEvents {
		r.seq++
		normalized["seq"] = r.seq
		stamped = append(stamped, normalized)
	}

	touched := map[string]*spaceActiveItem{}
	needsSync := false
	for _, event := range stamped {
		eventType := spaceEventType(event)
		if isCriticalSpaceEvent(eventType) {
			needsSync = true
		}
		wasActive := r.active[spaceEventItemID(event)] != nil
		active, err := r.applyEventLocked(event)
		if err != nil {
			// Some records of this batch may already be durable. Keep the
			// sequence monotonic and let the flush loop reconcile the index.
			r.markPersistenceErrorLocked(err)
			return nil, err
		}
		if active != nil {
			if !wasActive || active.locatorDirty {
				needsSync = true
			}
			active.item.Shard = active.shardRef()
			touched[active.item.ItemID] = active
			r.dirtyItems[active.item.ItemID] = active
		}
		switch eventType {
		case "bot_run_end", "user_message", "notice", "agent_error":
			needsSync = true
			itemID := spaceEventItemID(event)
			if active := r.active[itemID]; active != nil {
				if active.file != nil {
					if err := r.sealActiveItemLocked(active); err != nil {
						r.markPersistenceErrorLocked(err)
						return nil, err
					}
				}
				delete(r.active, itemID)
			}
		}
	}

	r.manifest.LatestSeq = r.seq
	if len(r.latestPage.Items) > 0 {
		r.manifest.LatestItemID = r.latestPage.Items[len(r.latestPage.Items)-1].ItemID
	}
	r.manifest.UpdatedAt = now()
	if needsSync {
		if err := r.persistTouchedLocked(r.dirtyItems); err != nil {
			r.markPersistenceErrorLocked(err)
			return nil, err
		}
		r.dirty = false
		r.manifest.PersistenceError = ""
		r.refreshBusyLocked()
		return stamped, nil
	}
	for _, active := range touched {
		if err := r.upsertItemLocked(active.item); err != nil {
			r.markPersistenceErrorLocked(err)
			return nil, err
		}
	}
	r.dirty = true
	r.refreshBusyLocked()
	if r.store != nil {
		r.store.scheduleFromRepo()
	}
	return stamped, nil
}

func isCriticalSpaceEvent(eventType string) bool {
	switch eventType {
	case "message_delta", "thought_delta", "tool_call", "tool_call_update", "plan":
		return false
	default:
		return true
	}
}

func (r *spaceSessionRepository) applyEventLocked(event Event) (*spaceActiveItem, error) {
	eventType := spaceEventType(event)
	switch eventType {
	case "mode_update", "commands_update", "config_update", "raw", "usage":
		return nil, nil
	}
	runID, _ := event["runId"].(string)
	itemID := ""
	if eventType == "user_message" {
		itemID, _ = event["id"].(string)
		if itemID == "" {
			itemID = fmt.Sprintf("user-%d", eventSeq(event))
			event["id"] = itemID
		}
	} else if eventType == "bot_run_start" {
		itemID = runID
	} else if eventType == "notice" || eventType == "agent_error" {
		if runID == "" {
			itemID, _ = event["id"].(string)
			if itemID == "" {
				itemID = fmt.Sprintf("notice-%d", eventSeq(event))
				event["id"] = itemID
			}
		}
	}
	if itemID == "" && runID != "" {
		itemID = r.itemByRun[runID]
		if itemID == "" {
			itemID = runID
		}
	}
	if itemID == "" {
		itemID = fmt.Sprintf("system-%d", eventSeq(event))
	}

	active := r.active[itemID]
	if active == nil {
		locator, err := r.readLocator(itemID)
		if err == nil {
			if locator.Item.Kind == "bot_run" && locator.Item.Shard.Sealed {
				return r.appendLateEventLocked(locator.Item, event)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		active, err = r.createActiveItemLocked(itemID, event)
		if err != nil {
			return nil, err
		}
	}

	eventID := r.identityForEventLocked(active, event)
	event["eventId"] = eventID
	record := spaceEventRecord{
		Seq:       eventSeq(event),
		UpdateSeq: eventSeq(event),
		EventID:   eventID,
		Event:     event,
	}
	if err := r.appendRecordLocked(active, record); err != nil {
		return nil, err
	}
	r.updateItemSummaryLocked(active, event)
	return active, nil
}

func (r *spaceSessionRepository) createActiveItemLocked(itemID string, event Event) (*spaceActiveItem, error) {
	kind := "notice"
	switch spaceEventType(event) {
	case "user_message":
		kind = "user"
	case "bot_run_start":
		kind = "bot_run"
	}
	if runID, _ := event["runId"].(string); runID != "" {
		kind = "bot_run"
		r.itemByRun[runID] = itemID
	}
	item := SpaceIndexItem{
		ItemID:       itemID,
		Kind:         kind,
		SeqStart:     eventSeq(event),
		SeqEnd:       eventSeq(event),
		T:            spaceEventTime(event),
		UpdatedAt:    now(),
		BotID:        spaceString(event, "botId"),
		BotName:      spaceString(event, "botName"),
		WorkerID:     spaceString(event, "workerId"),
		InstanceName: spaceString(event, "instanceName"),
		Status:       "running",
		Shard: SpaceShardRef{
			Encoding:      "jsonl",
			SchemaVersion: spaceV2SchemaVersion,
		},
	}
	active := &spaceActiveItem{
		item:        item,
		eventIDs:    map[string]string{},
		lastType:    "",
		lastRunID:   "",
		recordCount: 0,
	}
	file, err := openSpaceActiveFile(r.root, r.activePath(itemID))
	if err != nil {
		return nil, err
	}
	active.file = file
	active.ref = SpaceShardRef{
		Path:          r.activePath(itemID),
		Encoding:      "jsonl",
		SchemaVersion: spaceV2SchemaVersion,
	}
	r.active[itemID] = active
	r.refreshBusyLocked()
	if err := r.insertItemLocked(item); err != nil {
		return nil, err
	}
	return active, nil
}

func (r *spaceSessionRepository) identityForEventLocked(active *spaceActiveItem, event Event) string {
	if id, _ := event["eventId"].(string); id != "" {
		r.rememberEventIdentityLocked(active, event, id)
		return id
	}
	if id, _ := event["id"].(string); id != "" && spaceEventType(event) == "user_message" {
		return id
	}
	eventType := spaceEventType(event)
	runID, _ := event["runId"].(string)
	switch eventType {
	case "message_delta", "thought_delta":
		if active.lastEventID != "" && active.lastType == eventType && active.lastRunID == runID {
			return active.lastEventID
		}
	case "tool_call", "tool_call_update":
		call, _ := event["toolCall"].(map[string]any)
		if id, _ := call["toolCallId"].(string); id != "" {
			key := runID + "\x00" + id
			if eventID := active.eventIDs[key]; eventID != "" {
				return eventID
			}
		}
	case "plan":
		if eventID := active.eventIDs["plan\x00"+runID]; eventID != "" {
			return eventID
		}
	case "permission_resolved":
		if requestID, _ := event["requestId"].(string); requestID != "" {
			if eventID := active.eventIDs["permission\x00"+requestID]; eventID != "" {
				return eventID
			}
		}
	case "permission_request":
		if requestID, _ := event["requestId"].(string); requestID != "" {
			key := "permission\x00" + requestID
			active.eventIDs[key] = fmt.Sprintf("event-%d", eventSeq(event))
			return active.eventIDs[key]
		}
	}
	eventID := fmt.Sprintf("event-%d", eventSeq(event))
	r.rememberEventIdentityLocked(active, event, eventID)
	return eventID
}

func (r *spaceSessionRepository) rememberEventIdentityLocked(active *spaceActiveItem, event Event, eventID string) {
	eventType := spaceEventType(event)
	runID, _ := event["runId"].(string)
	switch eventType {
	case "tool_call", "tool_call_update":
		call, _ := event["toolCall"].(map[string]any)
		if id, _ := call["toolCallId"].(string); id != "" {
			active.eventIDs[runID+"\x00"+id] = eventID
		}
	case "plan":
		active.eventIDs["plan\x00"+runID] = eventID
	case "permission_request":
		if requestID, _ := event["requestId"].(string); requestID != "" {
			active.eventIDs["permission\x00"+requestID] = eventID
		}
	}
	active.lastEventID = eventID
	active.lastType = eventType
	active.lastRunID = runID
}

func (r *spaceSessionRepository) updateItemSummaryLocked(active *spaceActiveItem, event Event) {
	item := &active.item
	item.SeqEnd = eventSeq(event)
	item.UpdatedAt = now()
	if botID := spaceString(event, "botId"); botID != "" {
		item.BotID = botID
	}
	if botName := spaceString(event, "botName"); botName != "" {
		item.BotName = botName
	}
	if workerID := spaceString(event, "workerId"); workerID != "" {
		item.WorkerID = workerID
		item.InstanceName = spaceString(event, "instanceName")
	}
	switch spaceEventType(event) {
	case "user_message":
		item.Preview = spaceEventPreview(event)
		item.Status = "completed"
	case "message_delta":
		text := spaceString(event, "text")
		if text != "" {
			item.Preview = truncateSpaceArtifactText(text)
		}
	case "notice", "agent_error":
		item.Preview = spaceString(event, "text")
		if spaceEventType(event) == "agent_error" {
			item.Preview = spaceString(event, "message")
		}
		item.Status = "completed"
		if ids := spaceStringSlice(event, "cancelledMessageIds"); len(ids) > 0 {
			item.CancelledMessageIDs = ids
		}
		if seqs := spaceInt64Slice(event, "cancelledMessageSeqs"); len(seqs) > 0 {
			item.CancelledMessageSeqs = seqs
		}
	case "bot_run_end":
		item.Status = spaceString(event, "stopReason")
		r.removeOpenRunLocked(item.ItemID)
	case "permission_request":
		call, _ := event["toolCall"].(map[string]any)
		r.upsertPendingPermissionLocked(SpacePendingPermission{
			RequestID:  spaceString(event, "requestId"),
			RunID:      spaceString(event, "runId"),
			BotID:      spaceString(event, "botId"),
			WorkerID:   spaceString(event, "workerId"),
			ToolCallID: spaceString(call, "toolCallId"),
			Title:      spaceString(call, "title"),
			UpdatedAt:  now(),
		})
	case "permission_resolved":
		r.removePendingPermissionLocked(spaceString(event, "requestId"))
	case "bot_run_start":
		if messageID := spaceString(event, "triggerMessageId"); messageID != "" {
			item.TriggerMessageID = messageID
		}
		r.upsertOpenRunLocked(*item, event)
	}
	if spaceEventHasArtifact(event) {
		item.HasArtifacts = true
	}
	if err := r.upsertItemLocked(*item); err != nil {
		r.markPersistenceErrorLocked(err)
	}
}

// insertItemLocked indexes a brand-new item on the head page.
func (r *spaceSessionRepository) insertItemLocked(item SpaceIndexItem) error {
	if r.latestPage == nil {
		r.latestPage = r.newPageLocked()
	}
	if r.shouldRotatePageLocked(item) {
		return r.rotatePageLocked(item)
	}
	r.latestPage.Items = append(r.latestPage.Items, item)
	if item.SeqStart < r.latestPage.SeqStart {
		r.latestPage.SeqStart = item.SeqStart
	}
	if item.SeqEnd > r.latestPage.SeqEnd {
		r.latestPage.SeqEnd = item.SeqEnd
	}
	r.pages[r.latestPage.PageID] = r.latestPage
	r.itemPage[item.ItemID] = r.latestPage.PageID
	return nil
}

// upsertItemLocked updates an existing index entry in place. An item keeps the
// page it was first indexed on; moving it to the head page would duplicate the
// entry (and its shard) across the page chain.
func (r *spaceSessionRepository) upsertItemLocked(item SpaceIndexItem) error {
	if r.latestPage == nil {
		return r.insertItemLocked(item)
	}
	for i := range r.latestPage.Items {
		if r.latestPage.Items[i].ItemID == item.ItemID {
			r.latestPage.Items[i] = item
			r.pages[r.latestPage.PageID] = r.latestPage
			r.itemPage[item.ItemID] = r.latestPage.PageID
			return nil
		}
	}
	page, err := r.itemPageForLocked(item.ItemID)
	if err != nil {
		return err
	}
	if page == nil {
		return r.insertItemLocked(item)
	}
	for i := range page.Items {
		if page.Items[i].ItemID == item.ItemID {
			page.Items[i] = item
			break
		}
	}
	page.SeqEnd = spaceIndexPageSeqEnd(page)
	if page != r.latestPage && page.Sealed {
		page.SHA256 = spaceIndexPageHash(page)
		page.Ref.SHA256 = page.SHA256
		if err := r.persistPageLocked(page); err != nil {
			return err
		}
		if info, err := os.Stat(filepath.Join(r.root, filepath.FromSlash(page.Ref.Path))); err == nil {
			page.Ref.Size = info.Size()
		}
	}
	return nil
}

// itemPageIDLocked reports the page that owns itemID without scanning. The
// locator's PageID is informational, but it should not claim the head page for
// an item that lives on an older page.
func (r *spaceSessionRepository) itemPageIDLocked(itemID string) string {
	if pageID := r.itemPage[itemID]; pageID != "" {
		return pageID
	}
	if r.latestPage != nil {
		return r.latestPage.PageID
	}
	return ""
}

// itemPageForLocked locates the page that owns itemID. The hint map is filled
// at open and on insert; unchanged sessions never need the fallback scan.
func (r *spaceSessionRepository) itemPageForLocked(itemID string) (*SpaceIndexPage, error) {
	if pageID := r.itemPage[itemID]; pageID != "" {
		if page, err := r.readPage(pageID); err == nil {
			for i := range page.Items {
				if page.Items[i].ItemID == itemID {
					return page, nil
				}
			}
		}
		delete(r.itemPage, itemID)
	}
	page := r.latestPage
	seen := map[string]bool{}
	for page != nil {
		if seen[page.PageID] {
			return nil, errors.New("space index page cycle")
		}
		seen[page.PageID] = true
		for i := range page.Items {
			if page.Items[i].ItemID == itemID {
				r.itemPage[itemID] = page.PageID
				return page, nil
			}
		}
		if page.PrevPage == "" {
			return nil, nil
		}
		previous, err := r.readPage(page.PrevPage)
		if err != nil {
			return nil, err
		}
		page = previous
	}
	return nil, nil
}

func spaceIndexPageSeqEnd(page *SpaceIndexPage) int64 {
	var end int64
	for i := range page.Items {
		if page.Items[i].SeqEnd > end {
			end = page.Items[i].SeqEnd
		}
	}
	return end
}

func (r *spaceSessionRepository) shouldRotatePageLocked(item SpaceIndexItem) bool {
	if len(r.latestPage.Items) >= spaceV2IndexMaxItems {
		return true
	}
	if r.latestPage.SeqStart > r.latestPage.SeqEnd {
		return false
	}
	estimated := spaceV2IndexMaxBytes - 1
	for i := range r.latestPage.Items {
		estimated -= len(r.latestPage.Items[i].Preview) + len(r.latestPage.Items[i].ItemID) + 256
	}
	estimated -= len(item.Preview) + len(item.ItemID) + 256
	return estimated <= 0
}

func (r *spaceSessionRepository) rotatePageLocked(item SpaceIndexItem) error {
	old := r.latestPage
	next := r.newPageLocked()
	// Both links must exist before the sealed page is persisted: the sealed
	// file is authoritative and a missing NextPage truncates forward walks.
	next.PrevPage = old.PageID
	old.NextPage = next.PageID
	kept := old.Items[:0]
	for _, existing := range old.Items {
		if existing.ItemID != item.ItemID {
			kept = append(kept, existing)
		}
	}
	old.Items = kept
	if len(old.Items) > 0 {
		old.SeqStart = old.Items[0].SeqStart
		old.SeqEnd = spaceIndexPageSeqEnd(old)
	}
	if err := r.sealPageLocked(old); err != nil {
		return err
	}
	r.latestPage = next
	next.Items = []SpaceIndexItem{item}
	next.SeqStart = item.SeqStart
	next.SeqEnd = item.SeqEnd
	r.manifest.IndexHead = next.PageID
	if r.manifest.FirstPage == "" {
		r.manifest.FirstPage = old.PageID
	}
	r.pages[next.PageID] = next
	r.itemPage[item.ItemID] = next.PageID
	return nil
}

func (r *spaceSessionRepository) sealPageLocked(page *SpaceIndexPage) error {
	page.Sealed = true
	page.SHA256 = spaceIndexPageHash(page)
	page.Ref = SpaceShardRef{
		Path:          r.pagePath(page.PageID),
		Size:          0,
		SHA256:        page.SHA256,
		Encoding:      "json",
		SchemaVersion: spaceV2SchemaVersion,
		Sealed:        true,
	}
	if err := r.persistPageLocked(page); err != nil {
		return err
	}
	info, err := os.Stat(filepath.Join(r.root, filepath.FromSlash(page.Ref.Path)))
	if err != nil {
		return err
	}
	page.Ref.Size = info.Size()
	return nil
}

func (r *spaceSessionRepository) usesDefaultWriter() bool {
	if r.write == nil {
		return true
	}
	return reflect.ValueOf(r.write).Pointer() == reflect.ValueOf(writeSpaceAtomicDurable).Pointer()
}

func (r *spaceSessionRepository) buildLocatorOpLocked(item SpaceIndexItem) (txOp, error) {
	locator := spaceItemLocator{
		SpaceID:   r.spaceID,
		SessionID: r.sessionID,
		PageID:    r.itemPageIDLocked(item.ItemID),
		Item:      item,
	}
	b, err := json.Marshal(locator)
	if err != nil {
		return txOp{}, err
	}
	full, err := resolveSpaceSessionPath(r.root, r.locatorPath(item.ItemID))
	if err != nil {
		return txOp{}, err
	}
	return txOp{Path: full, Data: b, Mode: 0o600}, nil
}

func (r *spaceSessionRepository) persistTouchedLocked(touched map[string]*spaceActiveItem) error {
	useJournal := r.store != nil && r.store.journal != nil && r.usesDefaultWriter()
	var ops []txOp
	var clearDirty []string
	var syncedStateKey string
	var syncedStateRev uint64

	for itemID, active := range touched {
		if active.file != nil {
			if err := active.file.Sync(); err != nil {
				return err
			}
			info, err := active.file.Stat()
			if err != nil {
				return err
			}
			active.ref.Size = info.Size()
			active.item.Shard = active.shardRef()
			if err := r.upsertItemLocked(active.item); err != nil {
				return err
			}
			if useJournal {
				op, err := r.buildLocatorOpLocked(active.item)
				if err != nil {
					return err
				}
				ops = append(ops, op)
			} else if err := r.persistLocatorLocked(active.item); err != nil {
				return err
			}
		} else if active.locatorDirty {
			if err := r.upsertItemLocked(active.item); err != nil {
				return err
			}
			if useJournal {
				op, err := r.buildLocatorOpLocked(active.item)
				if err != nil {
					return err
				}
				ops = append(ops, op)
			} else if err := r.persistLocatorLocked(active.item); err != nil {
				return err
			}
			active.locatorDirty = false
		}
		clearDirty = append(clearDirty, itemID)
	}
	if useJournal {
		if r.latestPage != nil {
			b, err := json.Marshal(r.latestPage)
			if err != nil {
				return err
			}
			full, err := resolveSpaceSessionPath(r.root, r.pagePath(r.latestPage.PageID))
			if err != nil {
				return err
			}
			ops = append(ops, txOp{Path: full, Data: b, Mode: 0o600})
		}
		mb, err := json.MarshalIndent(r.manifest, "", "  ")
		if err != nil {
			return err
		}
		ops = append(ops, txOp{Path: filepath.Join(r.root, "session.json"), Data: mb, Mode: 0o600})

		// Commit member state (including LastSeenSeq) in the same atomic transaction
		// as session.json (LatestSeq) whenever it has pending updates.
		stateKey := "st:" + r.runKey
		r.store.mu.Lock()
		if r.store.dirty[stateKey] {
			if stMap, ok := r.store.states[r.runKey]; ok {
				cp := make(map[string]SpaceMemberState, len(stMap))
				for botID, state := range stMap {
					cp[botID] = state
				}
				if sb, merr := json.MarshalIndent(cp, "", "  "); merr == nil {
					ops = append(ops, txOp{Path: r.store.statePath(r.runKey), Data: sb, Mode: 0o644})
					syncedStateKey = stateKey
					syncedStateRev = r.store.dirtyRev[stateKey]
				}
			}
		}
		r.store.mu.Unlock()

		if err := r.store.journal.Commit(ops); err != nil {
			return err
		}
		for _, itemID := range clearDirty {
			delete(r.dirtyItems, itemID)
		}
		if syncedStateKey != "" {
			r.store.mu.Lock()
			if r.store.dirtyRev[syncedStateKey] == syncedStateRev {
				delete(r.store.dirty, syncedStateKey)
				delete(r.store.dirtyRev, syncedStateKey)
			}
			r.store.mu.Unlock()
		}
		return nil
	}

	for _, itemID := range clearDirty {
		delete(r.dirtyItems, itemID)
	}
	if r.latestPage != nil {
		if err := r.persistPageLocked(r.latestPage); err != nil {
			return err
		}
	}
	return r.persistManifestLocked()
}

func (r *spaceSessionRepository) markPersistenceErrorLocked(err error) {
	r.dirty = true
	r.refreshBusyLocked()
	r.manifest.PersistenceError = err.Error()
	if r.store != nil {
		r.store.scheduleFromRepo()
	}
}

func (r *spaceSessionRepository) flush() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || !r.dirty {
		return nil
	}
	if r.manifest.StorageState != SpaceStorageV2 {
		return nil
	}
	if err := r.persistTouchedLocked(r.dirtyItems); err != nil {
		r.markPersistenceErrorLocked(err)
		return err
	}
	r.dirty = false
	r.manifest.PersistenceError = ""
	r.refreshBusyLocked()
	return nil
}

func (r *spaceSessionRepository) close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	var first error
	if r.dirty && r.manifest.StorageState == SpaceStorageV2 {
		if err := r.persistTouchedLocked(r.dirtyItems); err != nil {
			first = err
		} else {
			r.dirty = false
			r.manifest.PersistenceError = ""
		}
	}
	r.closed = true
	r.busy.Store(false)
	for _, active := range r.active {
		if active.file != nil {
			if err := active.file.Close(); err != nil && first == nil {
				first = err
			}
		}
	}
	return first
}

func (r *spaceSessionRepository) activePath(itemID string) string {
	return path.Join("shards", spaceItemKey(itemID)+".jsonl")
}

func (r *spaceSessionRepository) activePartPath(itemID string, part int) string {
	if part <= 1 {
		return r.activePath(itemID)
	}
	return path.Join("shards", spaceItemKey(itemID), fmt.Sprintf("active-%06d.jsonl", part))
}

func (a *spaceActiveItem) shardRef() SpaceShardRef {
	ref := cloneSpaceShardRef(a.ref)
	ref.Parts = append(cloneSpaceShardRef(a.item.Shard).Parts, ref.Parts...)
	return ref
}

func (r *spaceSessionRepository) sealActiveFileLocked(active *spaceActiveItem) error {
	if active.file == nil {
		return nil
	}
	if err := active.file.Sync(); err != nil {
		return err
	}
	info, err := active.file.Stat()
	if err != nil {
		return err
	}
	active.ref.Size = info.Size()
	full, err := resolveSpaceSessionPath(r.root, active.ref.Path)
	if err != nil {
		return err
	}
	hashFile, err := os.Open(full)
	if err != nil {
		return err
	}
	hash := sha256.New()
	_, copyErr := io.Copy(hash, hashFile)
	closeErr := hashFile.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	active.ref.SHA256 = hex.EncodeToString(hash.Sum(nil))
	active.ref.Sealed = true
	if err := active.file.Close(); err != nil {
		return err
	}
	active.file = nil
	active.item.Shard.Parts = append(active.item.Shard.Parts, cloneSpaceShardRef(active.ref))
	return nil
}

func (r *spaceSessionRepository) rotateActiveItemLocked(active *spaceActiveItem) error {
	if err := r.sealActiveFileLocked(active); err != nil {
		return err
	}
	part := len(active.item.Shard.Parts) + 1
	ref := SpaceShardRef{
		Path:          r.activePartPath(active.item.ItemID, part),
		Encoding:      "jsonl",
		SchemaVersion: spaceV2SchemaVersion,
	}
	file, err := openSpaceActiveFile(r.root, ref.Path)
	if err != nil {
		return err
	}
	active.file = file
	active.ref = ref
	active.recordCount = 0
	return nil
}

func (r *spaceSessionRepository) locatorPath(itemID string) string {
	return path.Join("shards", spaceItemKey(itemID)+".ref.json")
}

func (r *spaceSessionRepository) pagePath(pageID string) string {
	return path.Join("index", "pages", pageID+".json")
}

func (r *spaceSessionRepository) appendRecordLocked(active *spaceActiveItem, record spaceEventRecord) error {
	frame, err := encodeSpaceEventRecord(record)
	if err != nil {
		return err
	}
	if active.recordCount > 0 && (active.ref.Size+int64(len(frame)) > spaceV2ShardMaxBytes || active.recordCount >= spaceV2ShardMaxEvents) {
		if err := r.rotateActiveItemLocked(active); err != nil {
			return err
		}
	}
	previousSize := active.ref.Size
	n, err := active.file.Write(frame)
	if err != nil {
		_ = active.file.Truncate(previousSize)
		_, _ = active.file.Seek(previousSize, 0)
		return err
	}
	if n != len(frame) {
		_ = active.file.Truncate(previousSize)
		_, _ = active.file.Seek(previousSize, 0)
		return ioShortWrite(n, len(frame))
	}
	active.recordCount++
	active.ref.Size += int64(len(frame))
	active.ref.Sealed = false
	return nil
}

func (r *spaceSessionRepository) openActiveItem(item SpaceIndexItem, pageID string) error {
	if item.Shard.Sealed {
		return nil
	}
	full, err := resolveSpaceSessionPath(r.root, item.Shard.Path)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		return err
	}
	file, err := os.OpenFile(full, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return err
	}
	if info.Size() > item.Shard.Size {
		if err := file.Truncate(item.Shard.Size); err != nil {
			_ = file.Close()
			return err
		}
	}
	if _, err := file.Seek(item.Shard.Size, 0); err != nil {
		_ = file.Close()
		return err
	}
	active := &spaceActiveItem{
		item:     item,
		file:     file,
		ref:      item.Shard,
		eventIDs: map[string]string{},
	}
	active.recordCount, err = countSpaceShardRecords(full, item.Shard.Size)
	if err != nil {
		_ = file.Close()
		return err
	}
	r.active[item.ItemID] = active
	if pageID != "" {
		r.itemPage[item.ItemID] = pageID
	}
	r.refreshBusyLocked()
	events, err := readSpaceShardRef(r.root, item.Shard)
	if err != nil {
		return err
	}
	for _, event := range events {
		r.identityForEventLocked(r.active[item.ItemID], event)
	}
	return nil
}

func (r *spaceSessionRepository) sealActiveItemLocked(active *spaceActiveItem) error {
	if active.item.Shard.Sealed {
		return nil
	}
	if err := r.sealActiveFileLocked(active); err != nil {
		return err
	}
	active.item.Shard = SpaceShardRef{
		Encoding:      "jsonl",
		SchemaVersion: spaceV2SchemaVersion,
		Sealed:        true,
		Parts:         active.item.Shard.Parts,
	}
	active.locatorDirty = true
	if err := r.upsertItemLocked(active.item); err != nil {
		return err
	}
	if err := r.persistLocatorLocked(active.item); err != nil {
		return err
	}
	active.locatorDirty = false
	return nil
}

func (r *spaceSessionRepository) writeShardPartsLocked(itemID string, events []Event) ([]SpaceShardRef, error) {
	if len(events) == 0 {
		return nil, nil
	}
	dir := path.Join("shards", spaceItemKey(itemID))
	var parts []SpaceShardRef
	var buf bytes.Buffer
	count := 0
	flush := func() error {
		if count == 0 {
			return nil
		}
		partPath := path.Join(dir, fmt.Sprintf("part-%04d.jsonl", len(parts)+1))
		full, err := resolveSpaceSessionPath(r.root, partPath)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			return err
		}
		if err := r.write(full, buf.Bytes()); err != nil {
			return err
		}
		parts = append(parts, SpaceShardRef{
			Path:          partPath,
			Size:          int64(buf.Len()),
			SHA256:        sha256Hex(buf.Bytes()),
			Encoding:      "jsonl",
			SchemaVersion: spaceV2SchemaVersion,
			Sealed:        true,
		})
		buf.Reset()
		count = 0
		return nil
	}
	for i, event := range events {
		record := spaceEventRecord{
			Seq:       eventSeq(event),
			UpdateSeq: eventSeq(event),
			EventID:   spaceString(event, "eventId"),
			Event:     event,
		}
		if record.EventID == "" {
			record.EventID = fmt.Sprintf("event-%d", record.Seq)
		}
		frame, err := encodeSpaceEventRecord(record)
		if err != nil {
			return nil, err
		}
		if count > 0 && (buf.Len()+len(frame) > spaceV2ShardMaxBytes || count >= spaceV2ShardMaxEvents) {
			if err := flush(); err != nil {
				return nil, err
			}
		}
		if _, err := buf.Write(frame); err != nil {
			return nil, err
		}
		count++
		if i == len(events)-1 {
			if err := flush(); err != nil {
				return nil, err
			}
		}
	}
	return parts, nil
}

func (r *spaceSessionRepository) appendLateEventLocked(item SpaceIndexItem, event Event) (*spaceActiveItem, error) {
	events, err := readSpaceShardRef(r.root, item.Shard)
	if err != nil {
		return nil, err
	}
	eventID := spaceIdentityFromEvents(events, event)
	if eventID == "" {
		eventID = fmt.Sprintf("event-%d", eventSeq(event))
	}
	event["eventId"] = eventID
	record := spaceEventRecord{Seq: eventSeq(event), UpdateSeq: eventSeq(event), EventID: eventID, Event: event}
	frame, err := encodeSpaceEventRecord(record)
	if err != nil {
		return nil, err
	}
	latePath := path.Join("shards", fmt.Sprintf("late-%020d.jsonl", eventSeq(event)))
	full, err := resolveSpaceSessionPath(r.root, latePath)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		return nil, err
	}
	if err := r.write(full, frame); err != nil {
		return nil, err
	}
	part := SpaceShardRef{
		Path:          latePath,
		Size:          int64(len(frame)),
		SHA256:        sha256Hex(frame),
		Encoding:      "jsonl",
		SchemaVersion: spaceV2SchemaVersion,
		Sealed:        true,
	}
	item.Shard.Parts = append(item.Shard.Parts, part)
	item.SeqEnd = eventSeq(event)
	item.UpdatedAt = now()
	active := &spaceActiveItem{item: item, locatorDirty: true}
	r.dirtyItems[item.ItemID] = active
	if err := r.upsertItemLocked(item); err != nil {
		r.markPersistenceErrorLocked(err)
		return nil, err
	}
	if err := r.persistLocatorLocked(item); err != nil {
		r.markPersistenceErrorLocked(err)
		return nil, err
	}
	active.locatorDirty = false
	return active, nil
}

func (r *spaceSessionRepository) upsertOpenRunLocked(item SpaceIndexItem, event Event) {
	run := SpaceOpenRun{
		RunID:        item.ItemID,
		BotID:        item.BotID,
		BotName:      item.BotName,
		WorkerID:     item.WorkerID,
		InstanceName: item.InstanceName,
		ItemID:       item.ItemID,
		SeqStart:     item.SeqStart,
		UpdatedAt:    now(),
	}
	for i := range r.manifest.OpenRuns {
		if r.manifest.OpenRuns[i].RunID == run.RunID {
			r.manifest.OpenRuns[i] = run
			return
		}
	}
	r.manifest.OpenRuns = append(r.manifest.OpenRuns, run)
}

func (r *spaceSessionRepository) removeOpenRunLocked(runID string) {
	for i := range r.manifest.OpenRuns {
		if r.manifest.OpenRuns[i].RunID == runID {
			r.manifest.OpenRuns = append(r.manifest.OpenRuns[:i], r.manifest.OpenRuns[i+1:]...)
			return
		}
	}
}

func (r *spaceSessionRepository) upsertPendingPermissionLocked(permission SpacePendingPermission) {
	for i := range r.manifest.PendingPermissions {
		if r.manifest.PendingPermissions[i].RequestID == permission.RequestID {
			r.manifest.PendingPermissions[i] = permission
			return
		}
	}
	r.manifest.PendingPermissions = append(r.manifest.PendingPermissions, permission)
}

func (r *spaceSessionRepository) removePendingPermissionLocked(requestID string) {
	for i := range r.manifest.PendingPermissions {
		if r.manifest.PendingPermissions[i].RequestID == requestID {
			r.manifest.PendingPermissions = append(r.manifest.PendingPermissions[:i], r.manifest.PendingPermissions[i+1:]...)
			return
		}
	}
}

func (r *spaceSessionRepository) persistManifestLocked() error {
	full := filepath.Join(r.root, "session.json")
	b, err := json.MarshalIndent(r.manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(r.root, 0o700); err != nil {
		return err
	}
	return r.write(full, b)
}

func (r *spaceSessionRepository) persistPageLocked(page *SpaceIndexPage) error {
	b, err := json.Marshal(page)
	if err != nil {
		return err
	}
	full, err := resolveSpaceSessionPath(r.root, r.pagePath(page.PageID))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		return err
	}
	return r.write(full, b)
}

func (r *spaceSessionRepository) persistLocatorLocked(item SpaceIndexItem) error {
	locator := spaceItemLocator{
		SpaceID:   r.spaceID,
		SessionID: r.sessionID,
		PageID:    r.itemPageIDLocked(item.ItemID),
		Item:      item,
	}
	b, err := json.Marshal(locator)
	if err != nil {
		return err
	}
	full, err := resolveSpaceSessionPath(r.root, r.locatorPath(item.ItemID))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		return err
	}
	return r.write(full, b)
}

func (r *spaceSessionRepository) readLocator(itemID string) (spaceItemLocator, error) {
	if active := r.active[itemID]; active != nil {
		item := active.item
		item.Shard = active.shardRef()
		return spaceItemLocator{
			SpaceID:   r.spaceID,
			SessionID: r.sessionID,
			PageID:    r.itemPageIDLocked(item.ItemID),
			Item:      item,
		}, nil
	}
	var locator spaceItemLocator
	full, err := resolveSpaceSessionPath(r.root, r.locatorPath(itemID))
	if err != nil {
		return locator, err
	}
	b, err := os.ReadFile(full)
	if err != nil {
		return locator, err
	}
	if err := json.Unmarshal(b, &locator); err != nil {
		return locator, err
	}
	if locator.SpaceID != r.spaceID || locator.SessionID != r.sessionID || locator.Item.ItemID != itemID {
		return locator, errors.New("invalid space item locator")
	}
	return locator, nil
}

func (r *spaceSessionRepository) readPage(pageID string) (*SpaceIndexPage, error) {
	if page := r.pages[pageID]; page != nil {
		return page, nil
	}
	if !spaceSafePageID(pageID) {
		return nil, errors.New("invalid space index page id")
	}
	full, err := resolveSpaceSessionPath(r.root, r.pagePath(pageID))
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(full)
	if err != nil {
		return nil, err
	}
	var page SpaceIndexPage
	if err := json.Unmarshal(b, &page); err != nil {
		return nil, err
	}
	if page.PageID != pageID || page.SpaceID != r.spaceID || page.SessionID != r.sessionID {
		return nil, errors.New("invalid space index page")
	}
	if page.Sealed {
		if page.SHA256 == "" || page.SHA256 != spaceIndexPageHash(&page) {
			return nil, errors.New("space index page hash mismatch")
		}
	}
	r.pages[pageID] = &page
	r.touchPageLocked(pageID)
	return &page, nil
}

func cloneSpaceShardRef(ref SpaceShardRef) SpaceShardRef {
	ref.Parts = append([]SpaceShardRef(nil), ref.Parts...)
	for i := range ref.Parts {
		ref.Parts[i] = cloneSpaceShardRef(ref.Parts[i])
	}
	return ref
}

func cloneSpaceIndexPage(page *SpaceIndexPage) *SpaceIndexPage {
	if page == nil {
		return nil
	}
	cloned := *page
	cloned.Items = make([]SpaceIndexItem, len(page.Items))
	for i, item := range page.Items {
		cloned.Items[i] = item
		cloned.Items[i].Shard = cloneSpaceShardRef(item.Shard)
	}
	return &cloned
}

func (r *spaceSessionRepository) touchPageLocked(pageID string) {
	for i, id := range r.pageOrder {
		if id == pageID {
			r.pageOrder = append(r.pageOrder[:i], r.pageOrder[i+1:]...)
			break
		}
	}
	r.pageOrder = append(r.pageOrder, pageID)
	for len(r.pageOrder) > 8 {
		oldest := r.pageOrder[0]
		r.pageOrder = r.pageOrder[1:]
		if oldest != r.manifest.IndexHead {
			delete(r.pages, oldest)
		}
	}
}

func (r *spaceSessionRepository) openSummary() (*SpaceSessionManifest, *SpaceIndexPage, []SpaceIndexItem, bool, int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	manifest := r.manifest
	manifest.OpenRuns = append([]SpaceOpenRun(nil), r.manifest.OpenRuns...)
	manifest.PendingPermissions = append([]SpacePendingPermission(nil), r.manifest.PendingPermissions...)
	if r.latestPage == nil {
		return &manifest, nil, nil, false, 0
	}
	items := append([]SpaceIndexItem(nil), r.latestPage.Items...)
	for i := range items {
		items[i].Shard = cloneSpaceShardRef(items[i].Shard)
	}
	hasMore := r.latestPage.PrevPage != ""
	nextBefore := int64(0)
	if hasMore && len(items) > 0 {
		nextBefore = items[0].SeqStart
	}
	return &manifest, cloneSpaceIndexPage(r.latestPage), items, hasMore, nextBefore
}

func (r *spaceSessionRepository) fullTranscript() ([]Event, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.manifest.StorageState != SpaceStorageV2 {
		return nil, errors.New("legacy space session has no v2 transcript")
	}
	pages, err := r.pageChainLocked()
	if err != nil {
		return nil, err
	}
	var events []Event
	for _, page := range pages {
		for _, item := range page.Items {
			locator, err := r.readLocator(item.ItemID)
			if err != nil {
				return nil, err
			}
			shardEvents, err := readSpaceShardRef(r.root, locator.Item.Shard)
			if err != nil {
				return nil, err
			}
			events = append(events, shardEvents...)
		}
	}
	sort.SliceStable(events, func(i, j int) bool {
		return eventSeq(events[i]) < eventSeq(events[j])
	})
	return events, nil
}

// pageChainLocked walks PrevPage from the head and returns pages oldest-first.
// PrevPage is written when the successor page is created, so it survives the
// rotation order; NextPage is only needed for forward UI paging.
func (r *spaceSessionRepository) pageChainLocked() ([]*SpaceIndexPage, error) {
	page := r.latestPage
	if page == nil {
		if r.manifest.IndexHead == "" {
			return nil, nil
		}
		loaded, err := r.readPage(r.manifest.IndexHead)
		if err != nil {
			return nil, err
		}
		page = loaded
	}
	var pages []*SpaceIndexPage
	seen := map[string]bool{}
	for page != nil {
		if seen[page.PageID] {
			return nil, errors.New("space index page cycle")
		}
		seen[page.PageID] = true
		pages = append(pages, page)
		if page.PrevPage == "" {
			break
		}
		previous, err := r.readPage(page.PrevPage)
		if err != nil {
			return nil, err
		}
		page = previous
	}
	for i, j := 0, len(pages)-1; i < j; i, j = i+1, j-1 {
		pages[i], pages[j] = pages[j], pages[i]
	}
	return pages, nil
}

func (s *spaceStore) recentTranscript(runKey string, afterSeq, beforeSeq int64, limit int) []Event {
	repo, err := s.repositoryForRunKey(runKey, false)
	if err != nil || repo == nil {
		events := s.transcript(runKey)
		filtered := events[:0]
		for _, event := range events {
			seq := eventSeq(event)
			if seq > afterSeq && (beforeSeq == 0 || seq < beforeSeq) {
				filtered = append(filtered, event)
			}
		}
		return filtered
	}
	events, _ := repo.recentEvents(afterSeq, beforeSeq, limit)
	return events
}

func (r *spaceSessionRepository) recentEvents(afterSeq, beforeSeq int64, limit int) ([]Event, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.latestPage == nil {
		return nil, nil
	}
	page := r.latestPage
	var chunks [][]Event
	count := 0
	for page != nil {
		for i := len(page.Items) - 1; i >= 0; i-- {
			item := page.Items[i]
			if item.SeqEnd <= afterSeq || (beforeSeq > 0 && item.SeqStart >= beforeSeq) {
				continue
			}
			locator, err := r.readLocator(item.ItemID)
			if err != nil {
				return nil, err
			}
			events, err := readSpaceShardRef(r.root, locator.Item.Shard)
			if err != nil {
				return nil, err
			}
			chunks = append(chunks, events)
			count++
			if limit > 0 && count >= limit {
				page = nil
				break
			}
		}
		if page == nil || page.PrevPage == "" {
			break
		}
		previous, err := r.readPage(page.PrevPage)
		if err != nil {
			return nil, err
		}
		page = previous
	}
	var events []Event
	for i := len(chunks) - 1; i >= 0; i-- {
		events = append(events, chunks[i]...)
	}
	sort.SliceStable(events, func(i, j int) bool {
		return eventSeq(events[i]) < eventSeq(events[j])
	})
	return events, nil
}

func (r *spaceSessionRepository) isBusy() bool {
	return r.busy.Load()
}

func (s *spaceStore) touchRepoLocked(runKey string) {
	s.dropRepoOrderLocked(runKey)
	s.repoOrder = append(s.repoOrder, runKey)
}

func (s *spaceStore) dropRepoOrderLocked(runKey string) {
	for i, cur := range s.repoOrder {
		if cur == runKey {
			s.repoOrder = append(s.repoOrder[:i], s.repoOrder[i+1:]...)
			return
		}
	}
}

func (s *spaceStore) evictReposLocked() []*spaceSessionRepository {
	limit := s.maxRepos
	if limit <= 0 {
		limit = defaultMaxSpaceRepos
	}
	if len(s.repos) <= limit {
		return nil
	}
	var evicted []*spaceSessionRepository
	kept := s.repoOrder[:0]
	for _, rk := range s.repoOrder {
		repo, ok := s.repos[rk]
		if !ok {
			continue
		}
		if len(s.repos) > limit && !repo.isBusy() {
			delete(s.repos, rk)
			evicted = append(evicted, repo)
			continue
		}
		kept = append(kept, rk)
	}
	s.repoOrder = kept
	return evicted
}

func (s *spaceStore) closeAllRepos() {
	s.mu.Lock()
	repos := make([]*spaceSessionRepository, 0, len(s.repos))
	for rk, repo := range s.repos {
		repos = append(repos, repo)
		delete(s.repos, rk)
	}
	s.repoOrder = nil
	s.mu.Unlock()
	for _, repo := range repos {
		_ = repo.close()
	}
}

func (s *spaceStore) repositoryForRunKey(runKey string, create bool) (*spaceSessionRepository, error) {
	spaceID, sessionID := splitSpaceRunKey(runKey)
	s.mu.Lock()
	if existing := s.repos[runKey]; existing != nil {
		if !create || existing.storageState() == SpaceStorageV2 {
			s.touchRepoLocked(runKey)
			s.mu.Unlock()
			return existing, nil
		}
		// A legacy repository is fully usable. Only retry migration on an
		// explicit open, and back off after a failure so every append does not
		// re-run a doomed migration.
		if time.Now().Before(s.migrationRetry[runKey]) {
			s.touchRepoLocked(runKey)
			s.mu.Unlock()
			return existing, nil
		}
		delete(s.repos, runKey)
		s.dropRepoOrderLocked(runKey)
		s.mu.Unlock()
		_ = existing.close()
		return s.openSpaceRepository(runKey, spaceID, sessionID, true)
	}
	s.mu.Unlock()
	return s.openSpaceRepository(runKey, spaceID, sessionID, create)
}

func (s *spaceStore) openSpaceRepository(runKey, spaceID, sessionID string, create bool) (*spaceSessionRepository, error) {
	s.mu.Lock()
	sp, ok := s.spaces[spaceID]
	if !ok {
		s.mu.Unlock()
		return nil, errors.New("协作空间不存在")
	}
	if sessionID == "" {
		sessionID = sp.ActiveSessionID
	}
	var sess SpaceSession
	for _, candidate := range s.loadSessionsLocked(spaceID) {
		if candidate.ID == sessionID {
			sess = *candidate
			break
		}
	}
	if sess.ID == "" {
		s.mu.Unlock()
		return nil, errors.New("协作会话不存在")
	}
	s.mu.Unlock()
	migrated := false
	if create {
		s.legacyGate.Lock()
		defer s.legacyGate.Unlock()
		s.flush()
		s.mu.Lock()
		_, stillExists := s.spaces[spaceID]
		existing := s.repos[runKey]
		s.mu.Unlock()
		if !stillExists {
			return nil, errors.New("协作空间不存在")
		}
		if existing != nil && existing.storageState() == SpaceStorageV2 {
			return existing, nil
		}
		root := s.sessionDir(spaceID, sessionID)
		if spaceSessionNeedsMigration(root) {
			if err := migrateLegacySpaceSession(s, spaceID, sessionID, sess); err != nil {
				logf("迁移协作会话失败，保留旧存储: %v", err)
				s.mu.Lock()
				s.migrationRetry[runKey] = time.Now().Add(spaceMigrationRetryDelay)
				s.mu.Unlock()
			} else {
				migrated = true
				s.mu.Lock()
				delete(s.migrationRetry, runKey)
				delete(s.events, runKey)
				delete(s.streams, runKey)
				s.dropEventOrderLocked(runKey)
				delete(s.seqs, runKey)
				s.mu.Unlock()
			}
		}
	}
	repo, err := newSpaceSessionRepository(s, spaceID, sessionID, sess)
	if err != nil {
		return nil, err
	}
	if !create && repo.manifest.StorageState != SpaceStorageV2 {
		_ = repo.close()
		return nil, nil
	}
	if migrated {
		_, _ = repo.gcArtifacts()
	}
	s.mu.Lock()
	if _, stillExists := s.spaces[spaceID]; !stillExists {
		s.mu.Unlock()
		_ = repo.close()
		return nil, errors.New("协作空间不存在")
	}
	if existing := s.repos[runKey]; existing != nil {
		s.touchRepoLocked(runKey)
		s.mu.Unlock()
		_ = repo.close()
		return existing, nil
	}
	s.repos[runKey] = repo
	s.touchRepoLocked(runKey)
	evicted := s.evictReposLocked()
	s.mu.Unlock()
	for _, old := range evicted {
		_ = old.close()
	}
	return repo, nil
}

// gcArtifacts scans all indexed shards and tool-detail files in this v2 session
// and removes any unreferenced files in artifacts/, returning how many were deleted.
func (r *spaceSessionRepository) gcArtifacts() (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.manifest.StorageState != SpaceStorageV2 {
		return 0, nil
	}
	referenced := map[string]bool{}
	collectRef := func(ref SpaceArtifactRef) error {
		if ref.ArtifactID != "" {
			referenced[ref.ArtifactID] = true
		}
		return nil
	}
	ignoreTool := func(string, string) error { return nil }
	pages, err := r.pageChainLocked()
	if err != nil {
		return 0, err
	}
	for _, page := range pages {
		for _, item := range page.Items {
			locator, err := r.readLocator(item.ItemID)
			if err != nil {
				return 0, err
			}
			events, err := readSpaceShardRef(r.root, locator.Item.Shard)
			if err != nil {
				return 0, err
			}
			for _, ev := range events {
				_ = walkSpaceMigrationRefs(ev, collectRef, ignoreTool)
			}
		}
	}
	toolDir := filepath.Join(r.root, "tool-details")
	if entries, err := os.ReadDir(toolDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			full, err := resolveSpaceSessionPath(r.root, path.Join("tool-details", entry.Name()))
			if err != nil {
				continue
			}
			if raw, err := os.ReadFile(full); err == nil {
				var detail any
				if json.Unmarshal(raw, &detail) == nil {
					_ = walkSpaceMigrationRefs(detail, collectRef, ignoreTool)
				}
			}
		}
	}
	artifactsDir := filepath.Join(r.root, "artifacts")
	entries, err := os.ReadDir(artifactsDir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || len(name) != sha256.Size*2 {
			continue
		}
		if _, err := hex.DecodeString(name); err != nil {
			continue
		}
		if referenced[name] {
			continue
		}
		full, err := resolveSpaceSessionPath(r.root, path.Join("artifacts", name))
		if err != nil {
			continue
		}
		if err := os.Remove(full); err == nil {
			removed++
		}
	}
	return removed, nil
}

func spaceSessionNeedsMigration(root string) bool {
	data, err := os.ReadFile(filepath.Join(root, "session.json"))
	if errors.Is(err, os.ErrNotExist) {
		_, err = os.Stat(filepath.Join(root, "transcript.json"))
		return err == nil
	}
	if err != nil {
		return false
	}
	var manifest SpaceSessionManifest
	return json.Unmarshal(data, &manifest) != nil || manifest.StorageState != SpaceStorageV2
}

func spaceItemKey(itemID string) string {
	return sha256Hex([]byte(itemID))
}

func spaceSafePageID(pageID string) bool {
	if pageID == "" || len(pageID) > 128 {
		return false
	}
	for _, ch := range pageID {
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' {
			continue
		}
		return false
	}
	return true
}

func spaceIndexPageHash(page *SpaceIndexPage) string {
	cp := *page
	cp.SHA256 = ""
	cp.Ref = SpaceShardRef{}
	b, _ := json.Marshal(cp)
	return sha256Hex(b)
}

func spaceEventType(event Event) string {
	return spaceString(event, "type")
}

func spaceString(event Event, key string) string {
	value, _ := event[key].(string)
	return value
}

func spaceStringSlice(event Event, key string) []string {
	switch value := event[key].(type) {
	case []string:
		out := make([]string, 0, len(value))
		for _, item := range value {
			if item != "" {
				out = append(out, item)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(value))
		for _, item := range value {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func spaceInt64Slice(event Event, key string) []int64 {
	convert := func(items []any) []int64 {
		out := make([]int64, 0, len(items))
		for _, item := range items {
			if n := eventInt(item); n > 0 {
				out = append(out, n)
			}
		}
		return out
	}
	switch value := event[key].(type) {
	case []int64:
		out := make([]int64, 0, len(value))
		for _, item := range value {
			if item > 0 {
				out = append(out, item)
			}
		}
		return out
	case []int:
		out := make([]int64, 0, len(value))
		for _, item := range value {
			if item > 0 {
				out = append(out, int64(item))
			}
		}
		return out
	case []any:
		return convert(value)
	case []float64:
		items := make([]any, len(value))
		for i, item := range value {
			items[i] = item
		}
		return convert(items)
	default:
		return nil
	}
}

func spaceEventTime(event Event) int64 {
	switch value := event["t"].(type) {
	case int64:
		return value
	case json.Number:
		n, _ := value.Int64()
		return n
	case float64:
		return int64(value)
	case int:
		return int64(value)
	default:
		return now()
	}
}

func spaceEventItemID(event Event) string {
	if id := spaceString(event, "id"); id != "" {
		return id
	}
	if runID := spaceString(event, "runId"); runID != "" {
		return runID
	}
	return fmt.Sprintf("event-%d", eventSeq(event))
}

func spaceEventPreview(event Event) string {
	if text := spaceString(event, "text"); text != "" {
		return truncateSpaceArtifactText(text)
	}
	switch blocks := event["blocks"].(type) {
	case []Block:
		for _, block := range blocks {
			if block["type"] == "text" {
				if text, _ := block["text"].(string); text != "" {
					return truncateSpaceArtifactText(text)
				}
			}
		}
	case []any:
		for _, raw := range blocks {
			if block, ok := raw.(map[string]any); ok && block["type"] == "text" {
				if text, _ := block["text"].(string); text != "" {
					return truncateSpaceArtifactText(text)
				}
			}
		}
	}
	return ""
}

func spaceEventHasArtifact(event Event) bool {
	if spaceString(event, "artifactRef") != "" {
		return true
	}
	switch blocks := event["blocks"].(type) {
	case []any:
		for _, raw := range blocks {
			if block, ok := raw.(map[string]any); ok {
				if spaceString(block, "artifactRef") != "" {
					return true
				}
			}
		}
	case []Block:
		for _, block := range blocks {
			if spaceString(block, "artifactRef") != "" {
				return true
			}
		}
	}
	call, _ := event["toolCall"].(map[string]any)
	return call != nil && spaceString(call, "detailRef") != ""
}

func spaceIdentityFromEvents(events []Event, event Event) string {
	eventType := spaceEventType(event)
	runID := spaceString(event, "runId")
	if eventType == "tool_call" || eventType == "tool_call_update" {
		call, _ := event["toolCall"].(map[string]any)
		toolID := spaceString(call, "toolCallId")
		for i := len(events) - 1; i >= 0; i-- {
			if spaceString(events[i], "runId") != runID {
				continue
			}
			prevCall, _ := events[i]["toolCall"].(map[string]any)
			if spaceString(prevCall, "toolCallId") == toolID {
				if id := spaceString(events[i], "eventId"); id != "" {
					return id
				}
			}
		}
	}
	if eventType == "message_delta" || eventType == "thought_delta" {
		for i := len(events) - 1; i >= 0; i-- {
			if spaceString(events[i], "runId") == runID && spaceEventType(events[i]) == eventType {
				if id := spaceString(events[i], "eventId"); id != "" {
					return id
				}
			}
			if spaceString(events[i], "runId") == runID {
				break
			}
		}
	}
	return ""
}

func encodeSpaceEventRecord(record spaceEventRecord) ([]byte, error) {
	record.Checksum = ""
	raw, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&record); err != nil {
		return nil, err
	}
	plain, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	record.Checksum = sha256Hex(plain)
	payload, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	frame := make([]byte, 4+len(payload))
	binary.BigEndian.PutUint32(frame[:4], uint32(len(payload)))
	copy(frame[4:], payload)
	return frame, nil
}

func decodeSpaceEventRecord(frame []byte) (spaceEventRecord, error) {
	var record spaceEventRecord
	if len(frame) < 4 {
		return record, errors.New("invalid space shard frame")
	}
	length := int(binary.BigEndian.Uint32(frame[:4]))
	if length <= 0 || length != len(frame)-4 {
		return record, errors.New("invalid space shard frame length")
	}
	var wire struct {
		Seq       int64           `json:"seq"`
		UpdateSeq int64           `json:"updateSeq"`
		EventID   string          `json:"eventId"`
		Event     json.RawMessage `json:"event"`
		Checksum  string          `json:"checksum"`
	}
	if err := json.Unmarshal(frame[4:], &wire); err != nil {
		return record, err
	}
	decoder := json.NewDecoder(bytes.NewReader(wire.Event))
	decoder.UseNumber()
	if err := decoder.Decode(&record.Event); err != nil {
		return record, err
	}
	record.Seq = wire.Seq
	record.UpdateSeq = wire.UpdateSeq
	record.EventID = wire.EventID
	record.Checksum = wire.Checksum
	checksum := record.Checksum
	record.Checksum = ""
	plain, err := json.Marshal(record)
	if err != nil {
		return record, err
	}
	if checksum == "" || sha256Hex(plain) != checksum {
		return record, errors.New("space shard record checksum mismatch")
	}
	return record, nil
}

func countSpaceShardRecords(filename string, size int64) (int, error) {
	file, err := os.Open(filename)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	source := io.NewSectionReader(file, 0, size)
	count := 0
	for {
		var header [4]byte
		if _, err := io.ReadFull(source, header[:]); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return count, nil
			}
			return 0, err
		}
		length := int64(binary.BigEndian.Uint32(header[:]))
		if length <= 0 || length > 64<<20 {
			return 0, errors.New("invalid space shard record")
		}
		if _, err := io.CopyN(io.Discard, source, length); err != nil {
			return 0, err
		}
		count++
	}
}

func readSpaceShardRef(root string, ref SpaceShardRef) ([]Event, error) {
	var events []Event
	for _, part := range ref.Parts {
		partEvents, err := readSpaceShardRef(root, part)
		if err != nil {
			return nil, err
		}
		events = foldSpaceRecords(events, partEvents)
	}
	if ref.Path == "" {
		if len(ref.Parts) > 0 {
			return events, nil
		}
		return nil, errors.New("empty space shard path")
	}
	full, err := resolveSpaceSessionPath(root, ref.Path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(full)
	if err != nil {
		return nil, err
	}
	size := info.Size()
	if ref.Size > 0 && size < ref.Size {
		return nil, errors.New("space shard shorter than committed size")
	}
	if ref.Sealed {
		if size != ref.Size {
			return nil, errors.New("space shard size mismatch")
		}
	} else if size > ref.Size {
		size = ref.Size
	}
	readSize := size
	if ref.Offset > 0 || ref.Length > 0 {
		if ref.Offset < 0 || ref.Length < 0 || ref.Offset > size {
			return nil, errors.New("space shard range outside committed size")
		}
		readSize = ref.Length
		if readSize == 0 {
			readSize = size - ref.Offset
		}
		if readSize > size-ref.Offset {
			return nil, errors.New("space shard range outside committed size")
		}
	}
	file, err := os.Open(full)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var source io.Reader = io.NewSectionReader(file, ref.Offset, readSize)
	hash := sha256.New()
	if ref.Sealed {
		source = io.TeeReader(source, hash)
	}
	for {
		var header [4]byte
		if _, err := io.ReadFull(source, header[:]); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				if ref.Sealed && err == io.ErrUnexpectedEOF {
					return nil, errors.New("truncated sealed space shard")
				}
				break
			}
			return nil, err
		}
		length := int(binary.BigEndian.Uint32(header[:]))
		if length <= 0 || length > 64<<20 {
			if ref.Sealed {
				return nil, errors.New("invalid sealed space shard record")
			}
			break
		}
		payload := make([]byte, length)
		if _, err := io.ReadFull(source, payload); err != nil {
			if ref.Sealed {
				return nil, errors.New("truncated sealed space shard record")
			}
			break
		}
		frame := make([]byte, 4+length)
		copy(frame, header[:])
		copy(frame[4:], payload)
		record, err := decodeSpaceEventRecord(frame)
		if err != nil {
			return nil, err
		}
		if record.Event == nil {
			return nil, errors.New("empty space shard event")
		}
		if id := spaceString(record.Event, "eventId"); id == "" {
			record.Event["eventId"] = record.EventID
		}
		events = foldSpaceRecord(events, record)
	}
	if ref.Sealed {
		if ref.SHA256 == "" || hex.EncodeToString(hash.Sum(nil)) != ref.SHA256 {
			return nil, errors.New("space shard hash mismatch")
		}
	}
	return events, nil
}

func foldSpaceRecords(events []Event, records []Event) []Event {
	for _, event := range records {
		events = foldSpaceRecord(events, spaceEventRecord{
			Seq:       eventSeq(event),
			UpdateSeq: eventSeq(event),
			EventID:   spaceString(event, "eventId"),
			Event:     event,
		})
	}
	return events
}

func foldSpaceRecord(events []Event, record spaceEventRecord) []Event {
	event := record.Event
	if record.EventID == "" {
		return append(events, event)
	}
	for i := range events {
		if spaceString(events[i], "eventId") != record.EventID {
			continue
		}
		events[i] = mergeSpaceEvent(events[i], event)
		return events
	}
	return append(events, event)
}

func mergeSpaceEvent(previous, update Event) Event {
	merged := cloneSpaceEventValue(previous).(Event)
	if id, ok := update["eventId"]; ok {
		merged["eventId"] = id
	}
	switch spaceEventType(update) {
	case "message_delta", "thought_delta":
		if seq, ok := update["seq"]; ok {
			merged["seq"] = seq
		}
		merged["text"] = spaceString(previous, "text") + spaceString(update, "text")
	case "tool_call", "tool_call_update":
		prevCall, _ := previous["toolCall"].(map[string]any)
		nextCall, _ := update["toolCall"].(map[string]any)
		call := map[string]any{}
		for key, value := range prevCall {
			call[key] = value
		}
		for key, value := range nextCall {
			call[key] = value
		}
		delete(call, "rawOutput")
		if spaceEventType(previous) == "tool_call" {
			merged["type"] = "tool_call"
		}
		merged["toolCall"] = call
	case "plan":
		merged["entries"] = update["entries"]
	case "permission_resolved":
		merged["resolved"] = map[string]any{"optionId": update["optionId"], "auto": update["auto"]}
	default:
		if seq, ok := update["seq"]; ok {
			merged["seq"] = seq
		}
		for key, value := range update {
			if key != "seq" && key != "eventId" {
				merged[key] = value
			}
		}
	}
	return merged
}

func writeSpaceAtomicDurable(filePath string, data []byte) error {
	parent := filepath.Dir(filePath)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(parent, "."+filepath.Base(filePath)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := file.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmp, 0o600)
	if err := renameReplace(tmp, filePath); err != nil {
		return err
	}
	cleanup = false
	return syncDir(parent)
}

func openSpaceActiveFile(root, rel string) (*os.File, error) {
	full, err := resolveSpaceSessionPath(root, rel)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(full, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
}

func ioShortWrite(wrote, wanted int) error {
	return fmt.Errorf("short space shard write: wrote %d of %d bytes", wrote, wanted)
}

func spacePageFiles(root string) ([]string, error) {
	dir := filepath.Join(root, "index", "pages")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var pages []string
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		pageID := strings.TrimSuffix(entry.Name(), ".json")
		if spaceSafePageID(pageID) {
			pages = append(pages, pageID)
		}
	}
	sort.Slice(pages, func(i, j int) bool { return pages[i] < pages[j] })
	return pages, nil
}
