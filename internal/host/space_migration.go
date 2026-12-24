package host

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
)

const (
	spaceMigrationStarted    = "started"
	spaceMigrationStaged     = "staged"
	spaceMigrationCommitted  = "committed"
	spaceMigrationRolledBack = "rolled_back"
)

// Migration is deliberately serialized. repositoryForRunKey must additionally
// quiesce this session's legacy writers before calling migrateLegacySpaceSession
// and must not publish a repository until it returns.
var spaceMigrationMu sync.Mutex

// Indirection keeps failure injection in tests synthetic without changing the
// production durable-write primitive.
var spaceMigrationAtomicWrite = writeSpaceAtomicDurable

type spaceMigrationSource struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type spaceMigrationMetadata struct {
	Version   int                  `json:"version"`
	SpaceID   string               `json:"spaceId"`
	SessionID string               `json:"sessionId"`
	State     string               `json:"state"`
	Attempt   int                  `json:"attempt"`
	Legacy    spaceMigrationSource `json:"legacy"`
	Staging   string               `json:"staging"`
	Error     string               `json:"error,omitempty"`
	UpdatedAt int64                `json:"updatedAt"`
}

type spaceMigrationJournalRecord struct {
	Seq       int64  `json:"seq"`
	State     string `json:"state"`
	Attempt   int    `json:"attempt,omitempty"`
	Event     Event  `json:"event,omitempty"`
	Error     string `json:"error,omitempty"`
	Timestamp int64  `json:"timestamp"`
}

type spaceMigrationGroup struct {
	item   SpaceIndexItem
	events []Event
}

// migrateLegacySpaceSession migrates one session without writing, renaming, or
// removing transcript.json. The caller must hold the session writer gate (and
// flush any legacy changes before entering) so the source snapshot cannot
// change between validation and commit.
func migrateLegacySpaceSession(store *spaceStore, spaceID, sessionID string, sess SpaceSession) (err error) {
	if store == nil {
		return errors.New("nil space store")
	}
	if spaceID == "" || sessionID == "" || strings.ContainsAny(spaceID+sessionID, "/\\\x00") {
		return errors.New("invalid space migration identity")
	}
	spaceMigrationMu.Lock()
	defer spaceMigrationMu.Unlock()

	root := store.sessionDir(spaceID, sessionID)
	manifestPath := filepath.Join(root, "session.json")
	journalPath := filepath.Join(root, "migration", "journal.jsonl")
	metadataPath := filepath.Join(root, "migration.json")
	staging := filepath.Join(root, "migration", "staging")

	// A committed manifest is authoritative. This also makes retry after a
	// failure to append the final journal record idempotent.
	if manifest, ok := readSpaceMigrationManifest(manifestPath, spaceID, sessionID); ok {
		if manifest.StorageState == SpaceStorageV2 {
			metadata, _ := readSpaceMigrationMetadata(metadataPath, spaceID, sessionID)
			if metadata.State != spaceMigrationCommitted {
				_ = appendSpaceMigrationJournal(journalPath, spaceMigrationJournalRecord{
					State: spaceMigrationCommitted, Attempt: metadata.Attempt, Timestamp: now(),
				})
				metadata.State = spaceMigrationCommitted
				metadata.Error = ""
				metadata.UpdatedAt = now()
				_ = writeSpaceMigrationMetadata(metadataPath, metadata)
			}
			return nil
		}
		// Only a manifest produced by an owned, unfinished migration may be
		// replaced. Never discard an unrelated/corrupt authoritative file.
		metadata, owned := readSpaceMigrationMetadata(metadataPath, spaceID, sessionID)
		if !owned || (metadata.State != spaceMigrationStarted && metadata.State != spaceMigrationStaged && metadata.State != spaceMigrationRolledBack) {
			return errors.New("space session has an unrecognized existing manifest")
		}
	}

	legacyPath := filepath.Join(root, "transcript.json")
	if _, statErr := os.Stat(legacyPath); errors.Is(statErr, os.ErrNotExist) {
		if _, journalErr := os.Stat(journalPath); journalErr == nil {
			return errors.New("legacy transcript disappeared during space migration")
		} else if !errors.Is(journalErr, os.ErrNotExist) {
			return journalErr
		}
		return nil // new sessions go straight to v2
	} else if statErr != nil {
		return statErr
	}
	legacyBytes, events, maxLegacySeq, err := readSpaceMigrationLegacy(store, spaceID, sessionID, legacyPath)
	if err != nil {
		return err
	}
	source := spaceMigrationSource{Path: "transcript.json", Size: int64(len(legacyBytes)), SHA256: sha256Hex(legacyBytes)}

	metadata, _ := readSpaceMigrationMetadata(metadataPath, spaceID, sessionID)
	if metadata.SpaceID != spaceID || metadata.SessionID != sessionID {
		metadata = spaceMigrationMetadata{Version: 1, SpaceID: spaceID, SessionID: sessionID}
	}
	metadata.Attempt++
	metadata.State = spaceMigrationStarted
	metadata.Legacy = source
	metadata.Staging = "migration/staging"
	metadata.Error = ""
	metadata.UpdatedAt = now()

	// Journal-first: no staging or authoritative v2 data exists before this
	// durable record. A crash after this point is recoverable from legacy.
	if err := appendSpaceMigrationJournal(journalPath, spaceMigrationJournalRecord{
		Seq: 1, State: spaceMigrationStarted, Attempt: metadata.Attempt, Timestamp: now(),
	}); err != nil {
		return fmt.Errorf("journal space migration start: %w", err)
	}
	if err := writeSpaceMigrationMetadata(metadataPath, metadata); err != nil {
		return fmt.Errorf("write space migration metadata: %w", err)
	}

	manifestExisted := false
	if _, err := os.Stat(manifestPath); err == nil {
		manifestExisted = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	migrating := SpaceSessionManifest{
		SchemaVersion: spaceV2SchemaVersion,
		SpaceID:       spaceID, SessionID: sessionID,
		Name: sess.Name, Preview: sess.Preview, Archived: sess.Archived,
		CreatedAt: sess.CreatedAt, UpdatedAt: sess.UpdatedAt,
		StorageState: SpaceStorageMigrating,
	}
	committed := false
	succeeded := false
	defer func() {
		if succeeded {
			return
		}
		// The migrating manifest is not authoritative. Rollback always removes
		// it and this attempt's staging, but never touches legacy files.
		_ = os.RemoveAll(staging)
		if !committed {
			if manifestExisted {
				_ = writeSpaceMigrationManifest(manifestPath, migrating)
			} else {
				_ = os.Remove(manifestPath)
			}
			metadata.State = spaceMigrationRolledBack
			if err != nil {
				metadata.Error = err.Error()
			}
			metadata.UpdatedAt = now()
			_ = appendSpaceMigrationJournal(journalPath, spaceMigrationJournalRecord{
				Seq: metadata.Legacy.Size + 1, State: spaceMigrationRolledBack,
				Attempt: metadata.Attempt, Error: metadata.Error, Timestamp: now(),
			})
			_ = writeSpaceMigrationMetadata(metadataPath, metadata)
		}
	}()

	if err := writeSpaceMigrationManifest(manifestPath, migrating); err != nil {
		return fmt.Errorf("write migrating space manifest: %w", err)
	}

	// A staged journal without a committed manifest is an interrupted attempt.
	// Discard all of its staging and rebuild from the preserved legacy source.
	if err := os.RemoveAll(staging); err != nil {
		return err
	}
	repoRoot := filepath.Join(staging, "spaces", spaceID, "sessions", sessionID)
	if err := os.MkdirAll(repoRoot, 0o700); err != nil {
		return err
	}

	journalEvents, err := readSpaceMigrationJournalEvents(journalPath)
	if err != nil {
		return err
	}
	if maxLegacySeq > 0 {
		last := int64(0)
		for _, event := range journalEvents {
			seq := eventSeq(event)
			if seq <= last || seq <= maxLegacySeq {
				return errors.New("space migration journal sequence is not increasing")
			}
			last = seq
		}
	}
	allEvents := append(events, journalEvents...)
	manifest, err := stageSpaceMigration(repoRoot, root, spaceID, sessionID, sess, allEvents)
	if err != nil {
		return err
	}

	// newSpaceSessionRepository validates the staged manifest, head page,
	// locators, page chain, and every shard hash before anything is published.
	validationStore := &spaceStore{dir: staging}
	validator, err := newSpaceSessionRepository(validationStore, spaceID, sessionID, sess)
	if err != nil {
		return fmt.Errorf("validate staged space session: %w", err)
	}
	validatedEvents, err := validator.fullTranscript()
	closeErr := validator.close()
	if err != nil {
		return fmt.Errorf("validate staged space transcript: %w", err)
	}
	if closeErr != nil {
		return closeErr
	}
	if err := validateSpaceMigrationEvents(validatedEvents, spaceMigrationExpectedEventCount(allEvents)); err != nil {
		return err
	}
	resolvedLegacy, resolveErr := resolveSpaceSessionPath(root, "transcript.json")
	if resolveErr != nil {
		return resolveErr
	}
	if !bytes.Equal(legacyBytes, mustReadSpaceMigrationFile(resolvedLegacy)) {
		return errors.New("legacy transcript changed during space migration")
	}

	metadata.State = spaceMigrationStaged
	metadata.UpdatedAt = now()
	if err := appendSpaceMigrationJournal(journalPath, spaceMigrationJournalRecord{
		Seq: int64(len(allEvents)) + 1, State: spaceMigrationStaged, Attempt: metadata.Attempt, Timestamp: now(),
	}); err != nil {
		return err
	}
	if err := writeSpaceMigrationMetadata(metadataPath, metadata); err != nil {
		return err
	}

	created, err := publishSpaceMigration(repoRoot, root)
	if err != nil {
		_ = removeSpaceMigrationFiles(root, created)
		return err
	}
	// manifest-last commit: session.json becomes v2 only after every referenced
	// artifact, tool detail, shard, locator, and index page is durable.
	if err := writeSpaceMigrationManifest(manifestPath, manifest); err != nil {
		_ = removeSpaceMigrationFiles(root, created)
		return fmt.Errorf("commit space session manifest: %w", err)
	}
	committed = true

	repo, err := newSpaceSessionRepository(store, spaceID, sessionID, sess)
	if err != nil {
		_ = os.Remove(manifestPath)
		_ = removeSpaceMigrationFiles(root, created)
		committed = false
		return fmt.Errorf("open committed space session: %w", err)
	}
	if err := repo.close(); err != nil {
		_ = os.Remove(manifestPath)
		_ = removeSpaceMigrationFiles(root, created)
		committed = false
		return err
	}

	metadata.State = spaceMigrationCommitted
	metadata.UpdatedAt = now()
	if err := appendSpaceMigrationJournal(journalPath, spaceMigrationJournalRecord{
		Seq: int64(len(allEvents)) + 2, State: spaceMigrationCommitted, Attempt: metadata.Attempt, Timestamp: now(),
	}); err != nil {
		return fmt.Errorf("journal space migration commit: %w", err)
	}
	if err := writeSpaceMigrationMetadata(metadataPath, metadata); err != nil {
		return fmt.Errorf("write committed space migration metadata: %w", err)
	}
	if err := os.RemoveAll(staging); err != nil {
		return fmt.Errorf("clean space migration staging: %w", err)
	}
	succeeded = true
	return nil
}

func readSpaceMigrationLegacy(store *spaceStore, spaceID, sessionID, legacyPath string) ([]byte, []Event, int64, error) {
	root := filepath.Dir(legacyPath)
	resolvedLegacy, err := resolveSpaceSessionPath(root, "transcript.json")
	if err != nil {
		return nil, nil, 0, err
	}
	data, err := os.ReadFile(resolvedLegacy)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("read legacy space transcript: %w", err)
	}
	var events []Event
	if len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &events); err != nil {
			return nil, nil, 0, fmt.Errorf("decode legacy space transcript: %w", err)
		}
	}
	if events == nil {
		events = []Event{}
	}
	var maxSeq int64
	for _, event := range events {
		if event == nil {
			return nil, nil, 0, errors.New("legacy space transcript contains a null event")
		}
		if seq := eventSeq(event); seq > maxSeq {
			maxSeq = seq
		}
	}

	// Do not flush here: flushing could rewrite the legacy bytes we promise to
	// preserve. If memory and disk differ, require the caller's writer gate and
	// legacy flush to establish a quiescent snapshot instead of losing events.
	store.mu.Lock()
	defer store.mu.Unlock()
	runKey := spaceRunKey(spaceID, sessionID)
	if cached, ok := store.events[runKey]; ok {
		cachedJSON, cachedErr := json.Marshal(cached)
		diskJSON, diskErr := json.Marshal(events)
		if cachedErr != nil || diskErr != nil || !bytes.Equal(cachedJSON, diskJSON) {
			return nil, nil, 0, errors.New("legacy space transcript has unflushed changes; quiesce and flush before migration")
		}
	}
	return data, events, maxSeq, nil
}

func stageSpaceMigration(root, legacyRoot, spaceID, sessionID string, sess SpaceSession, source []Event) (SpaceSessionManifest, error) {
	manifest := SpaceSessionManifest{
		SchemaVersion: spaceV2SchemaVersion,
		SpaceID:       spaceID, SessionID: sessionID,
		Name: sess.Name, Preview: sess.Preview, Archived: sess.Archived,
		CreatedAt: sess.CreatedAt, UpdatedAt: sess.UpdatedAt,
		StorageState: SpaceStorageV2,
		OpenRuns:     []SpaceOpenRun{}, PendingPermissions: []SpacePendingPermission{},
	}
	repo := &spaceSessionRepository{
		spaceID: spaceID, sessionID: sessionID,
		root: root, write: spaceMigrationAtomicWrite,
		pages: map[string]*SpaceIndexPage{}, active: map[string]*spaceActiveItem{},
		itemByRun: map[string]string{},
	}
	artifacts := &spaceArtifactStore{root: root}
	if err := stageSpaceMigrationArtifacts(legacyRoot, root); err != nil {
		return manifest, err
	}
	if err := stageSpaceMigrationToolDetails(legacyRoot, root); err != nil {
		return manifest, err
	}
	groups, err := groupSpaceMigrationEvents(root, artifacts, source, &manifest)
	if err != nil {
		return manifest, err
	}
	for _, group := range groups {
		for _, event := range group.events {
			if err := validateSpaceMigrationEventRefs(root, event); err != nil {
				return manifest, err
			}
		}
	}

	items := make([]SpaceIndexItem, 0, len(groups))
	openRuns := map[string]bool{}
	for _, run := range manifest.OpenRuns {
		openRuns[run.RunID] = true
	}
	for i := range groups {
		if err := validateSpaceMigrationGroup(groups[i]); err != nil {
			return manifest, err
		}
		if openRuns[groups[i].item.ItemID] {
			if err := writeSpaceMigrationOpenRun(repo, &groups[i]); err != nil {
				return manifest, err
			}
		} else {
			parts, err := repo.writeShardPartsLocked(groups[i].item.ItemID, groups[i].events)
			if err != nil {
				return manifest, err
			}
			groups[i].item.Shard = SpaceShardRef{
				Encoding: "jsonl", SchemaVersion: spaceV2SchemaVersion, Sealed: true, Parts: parts,
			}
		}
		items = append(items, groups[i].item)
	}
	manifest.LatestSeq = 0
	for _, group := range groups {
		if group.item.SeqEnd > manifest.LatestSeq {
			manifest.LatestSeq = group.item.SeqEnd
		}
	}
	if len(items) > 0 {
		manifest.LatestItemID = items[len(items)-1].ItemID
	}
	pages := makeSpaceMigrationPages(repo, items)
	for i := 1; i < len(pages); i++ {
		pages[i].PrevPage = pages[i-1].PageID
		pages[i-1].NextPage = pages[i].PageID
	}
	for i := range pages {
		page := pages[i]
		if i < len(pages)-1 {
			page.Sealed = true
			page.SHA256 = spaceIndexPageHash(page)
			page.Ref = SpaceShardRef{
				Path: repo.pagePath(page.PageID), Encoding: "json", SchemaVersion: spaceV2SchemaVersion, Sealed: true,
			}
		}
		if err := repo.persistPageLocked(page); err != nil {
			return manifest, err
		}
		if page.Sealed {
			info, err := os.Stat(filepath.Join(root, filepath.FromSlash(page.Ref.Path)))
			if err != nil {
				return manifest, err
			}
			page.Ref.Size = info.Size()
			page.Ref.SHA256 = sha256Hex(mustReadSpaceMigrationFile(filepath.Join(root, filepath.FromSlash(page.Ref.Path))))
		}
		repo.pages[page.PageID] = page
	}
	manifest.FirstPage = pages[0].PageID
	manifest.IndexHead = pages[len(pages)-1].PageID
	for _, page := range pages {
		for _, item := range page.Items {
			locator := spaceItemLocator{SpaceID: spaceID, SessionID: sessionID, PageID: page.PageID, Item: item}
			data, err := json.Marshal(locator)
			if err != nil {
				return manifest, err
			}
			full, err := resolveSpaceSessionPath(root, repo.locatorPath(item.ItemID))
			if err != nil {
				return manifest, err
			}
			if err := repo.write(full, data); err != nil {
				return manifest, err
			}
		}
	}
	if err := writeSpaceMigrationManifest(filepath.Join(root, "session.json"), manifest); err != nil {
		return manifest, err
	}
	return manifest, nil
}

func writeSpaceMigrationOpenRun(repo *spaceSessionRepository, group *spaceMigrationGroup) error {
	rel := repo.activePath(group.item.ItemID)
	file, err := openSpaceActiveFile(repo.root, rel)
	if err != nil {
		return err
	}
	active := &spaceActiveItem{
		item: group.item, file: file,
		ref:      SpaceShardRef{Path: rel, Encoding: "jsonl", SchemaVersion: spaceV2SchemaVersion},
		eventIDs: map[string]string{},
	}
	for _, event := range group.events {
		record := spaceEventRecord{
			Seq: eventSeq(event), UpdateSeq: eventSeq(event),
			EventID: spaceString(event, "eventId"), Event: event,
		}
		if err := repo.appendRecordLocked(active, record); err != nil {
			_ = active.file.Close()
			return err
		}
	}
	// A long open run may have rotated while appending, closing the original
	// handle; the active item now points at the newest part.
	if err := active.file.Sync(); err != nil {
		_ = active.file.Close()
		return err
	}
	info, err := active.file.Stat()
	if err != nil {
		_ = active.file.Close()
		return err
	}
	if err := active.file.Close(); err != nil {
		return err
	}
	active.ref.Size = info.Size()
	group.item.Shard = active.shardRef()
	return nil
}

func validateSpaceMigrationGroup(group spaceMigrationGroup) error {
	if len(group.events) == 0 {
		return errors.New("space migration produced an empty item")
	}
	var previous int64
	for i, event := range group.events {
		seq := eventSeq(event)
		if seq <= previous || seq < group.item.SeqStart || seq > group.item.SeqEnd {
			return fmt.Errorf("space migration item %s has an invalid sequence at %d", group.item.ItemID, i)
		}
		if i == 0 && seq != group.item.SeqStart || i == len(group.events)-1 && seq != group.item.SeqEnd {
			return fmt.Errorf("space migration item %s range mismatch", group.item.ItemID)
		}
		previous = seq
	}
	return nil
}

// nextSpaceMigrationSeq assigns a strictly increasing sequence number for each
// event in legacy transcript order. Legacy v1 compaction folded tool_call_update
// in place onto an earlier tool_call and overwrote its seq with the later update
// seq, leaving interleaved events (such as permission_request) with smaller seq
// values even though array order is already chronological.
func nextSpaceMigrationSeq(original Event, index int, lastSeq int64) int64 {
	seq := eventSeq(original)
	if seq <= 0 {
		seq = int64(index + 1)
	}
	if seq <= lastSeq {
		seq = lastSeq + 1
	}
	return seq
}

func groupSpaceMigrationEvents(root string, artifacts *spaceArtifactStore, source []Event, manifest *SpaceSessionManifest) ([]spaceMigrationGroup, error) {
	var groups []spaceMigrationGroup
	groupIndex := map[string]int{}
	toolIDs := map[string]string{}
	permissionIDs := map[string]string{}
	lastByItem := map[string]Event{}
	usedIDs := map[string]string{}
	var lastSeq int64
	for i, original := range source {
		// externalizeSpaceToolEvent must see rawInput/rawOutput before the
		// normalizer strips rawOutput from the canonical event.
		prepared := cloneSpaceEventValue(original).(Event)
		if err := externalizeSpaceToolEvent(prepared, root, spaceMigrationAtomicWrite); err != nil {
			return nil, err
		}
		event, err := normalizeSpaceEvent(prepared, artifacts)
		if err != nil {
			return nil, err
		}
		seq := nextSpaceMigrationSeq(original, i, lastSeq)
		lastSeq = seq
		event["seq"] = seq
		itemID := spaceMigrationItemID(event, seq)
		event["eventId"] = spaceMigrationEventID(event, seq, itemID, lastByItem, toolIDs, permissionIDs, usedIDs)
		lastByItem[itemID] = event

		eventType := spaceEventType(event)
		runID := spaceString(event, "runId")
		index, ok := groupIndex[itemID]
		if !ok {
			kind := "notice"
			if eventType == "user_message" {
				kind = "user"
			} else if runID != "" || eventType == "bot_run_start" {
				kind = "bot_run"
			}
			groups = append(groups, spaceMigrationGroup{item: SpaceIndexItem{
				ItemID: itemID, Kind: kind, SeqStart: seq, SeqEnd: seq,
				T: spaceEventTime(event), UpdatedAt: spaceEventTime(event),
				BotID: spaceString(event, "botId"), BotName: spaceString(event, "botName"),
				WorkerID: spaceString(event, "workerId"), InstanceName: spaceString(event, "instanceName"),
				Status: "running",
				Shard:  SpaceShardRef{Encoding: "jsonl", SchemaVersion: spaceV2SchemaVersion},
			}, events: []Event{}})
			index = len(groups) - 1
			groupIndex[itemID] = index
		}
		group := &groups[index]
		group.events = append(group.events, event)
		updateSpaceMigrationItem(&group.item, event, manifest)
	}
	return groups, nil
}

// spaceMigrationItemID mirrors applyEventLocked's item assignment. An
// identity-less delta must still get its own item; reusing the previous event
// id across items would fold unrelated text.
func spaceMigrationItemID(event Event, seq int64) string {
	eventType := spaceEventType(event)
	runID := spaceString(event, "runId")
	switch {
	case eventType == "user_message":
		itemID := spaceString(event, "id")
		if itemID == "" {
			itemID = fmt.Sprintf("user-%d", seq)
			event["id"] = itemID
		}
		return itemID
	case eventType == "bot_run_start" && runID != "":
		return runID
	case (eventType == "notice" || eventType == "agent_error") && runID == "":
		itemID := spaceString(event, "id")
		if itemID == "" {
			itemID = fmt.Sprintf("notice-%d", seq)
			event["id"] = itemID
		}
		return itemID
	case runID != "":
		return runID
	default:
		return fmt.Sprintf("system-%d", seq)
	}
}

// spaceMigrationEventID mirrors spaceIdentityFromEvents, including its
// backwards run boundary for deltas, while using indexes to avoid quadratic
// scans of large legacy transcripts. Identity is scoped to the item that will
// hold the record, mirroring identityForEventLocked.
func spaceMigrationEventID(event Event, seq int64, itemID string, lastByItem map[string]Event, toolIDs, permissionIDs map[string]string, owners map[string]string) string {
	eventType := spaceEventType(event)
	runID := spaceString(event, "runId")
	id := spaceString(event, "eventId")
	identityKey := fmt.Sprintf("seq:%d", seq)
	switch eventType {
	case "message_delta", "thought_delta":
		identityKey = "delta:" + runID + ":" + eventType
		if id == "" {
			if previous := lastByItem[itemID]; previous != nil && spaceEventType(previous) == eventType {
				id = spaceString(previous, "eventId")
			}
		}
	case "tool_call", "tool_call_update":
		call, _ := event["toolCall"].(map[string]any)
		identityKey = "tool:" + runID + ":" + spaceString(call, "toolCallId")
		if id == "" {
			id = toolIDs[runID+"\x00"+spaceString(call, "toolCallId")]
		}
	case "plan":
		identityKey = "plan:" + runID
		if id == "" {
			if previous := lastByItem[itemID]; previous != nil && spaceEventType(previous) == eventType {
				id = spaceString(previous, "eventId")
			}
		}
	case "permission_request", "permission_resolved":
		identityKey = "permission:" + spaceString(event, "requestId")
		if id == "" {
			id = permissionIDs[identityKey]
		}
	}
	if id == "" {
		id = fmt.Sprintf("event-%d", seq)
	}
	// Reusing an identity for updates of the same logical event is expected.
	// An existing identity attached to a different logical event is namespaced
	// deterministically so v2 folding cannot merge unrelated records.
	if owner, exists := owners[id]; exists && owner != identityKey {
		id = fmt.Sprintf("%s-migration-%d", id, seq)
	}
	owners[id] = identityKey
	if eventType == "permission_request" || eventType == "permission_resolved" {
		permissionIDs[identityKey] = id
	}
	switch eventType {
	case "tool_call", "tool_call_update":
		call, _ := event["toolCall"].(map[string]any)
		if toolID := spaceString(call, "toolCallId"); toolID != "" {
			toolIDs[runID+"\x00"+toolID] = id
		}
	}
	return id
}

func updateSpaceMigrationItem(item *SpaceIndexItem, event Event, manifest *SpaceSessionManifest) {
	item.SeqEnd = eventSeq(event)
	item.UpdatedAt = spaceEventTime(event)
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
		if text := spaceString(event, "text"); text != "" {
			item.Preview = truncateSpaceArtifactText(text)
		}
	case "notice", "agent_error":
		item.Preview = spaceString(event, "text")
		if spaceEventType(event) == "agent_error" {
			item.Preview = spaceString(event, "message")
		}
		item.Status = "completed"
	case "bot_run_end":
		item.Status = spaceString(event, "stopReason")
		removeSpaceMigrationOpenRun(manifest, item.ItemID)
	case "bot_run_start":
		upsertSpaceMigrationOpenRun(manifest, SpaceOpenRun{
			RunID: item.ItemID, BotID: item.BotID, BotName: item.BotName, ItemID: item.ItemID,
			WorkerID: item.WorkerID, InstanceName: item.InstanceName,
			SeqStart: item.SeqStart, UpdatedAt: item.UpdatedAt,
		})
	case "permission_request":
		call, _ := event["toolCall"].(map[string]any)
		upsertSpaceMigrationPermission(manifest, SpacePendingPermission{
			RequestID: spaceString(event, "requestId"), RunID: spaceString(event, "runId"),
			BotID: spaceString(event, "botId"), WorkerID: spaceString(event, "workerId"), ToolCallID: spaceString(call, "toolCallId"),
			Title: spaceString(call, "title"), UpdatedAt: item.UpdatedAt,
		})
	case "permission_resolved":
		removeSpaceMigrationPermission(manifest, spaceString(event, "requestId"))
	}
	item.HasArtifacts = item.HasArtifacts || spaceMigrationEventHasArtifact(event)
}

func spaceMigrationEventHasArtifact(event Event) bool {
	found := false
	_ = walkSpaceMigrationRefs(event, func(SpaceArtifactRef) error {
		found = true
		return nil
	}, func(string, string) error {
		found = true
		return nil
	})
	return found
}

func upsertSpaceMigrationOpenRun(manifest *SpaceSessionManifest, run SpaceOpenRun) {
	for i := range manifest.OpenRuns {
		if manifest.OpenRuns[i].RunID == run.RunID {
			manifest.OpenRuns[i] = run
			return
		}
	}
	manifest.OpenRuns = append(manifest.OpenRuns, run)
}

func removeSpaceMigrationOpenRun(manifest *SpaceSessionManifest, runID string) {
	for i := range manifest.OpenRuns {
		if manifest.OpenRuns[i].RunID == runID {
			manifest.OpenRuns = append(manifest.OpenRuns[:i], manifest.OpenRuns[i+1:]...)
			return
		}
	}
}

func upsertSpaceMigrationPermission(manifest *SpaceSessionManifest, permission SpacePendingPermission) {
	for i := range manifest.PendingPermissions {
		if manifest.PendingPermissions[i].RequestID == permission.RequestID {
			manifest.PendingPermissions[i] = permission
			return
		}
	}
	manifest.PendingPermissions = append(manifest.PendingPermissions, permission)
}

func removeSpaceMigrationPermission(manifest *SpaceSessionManifest, requestID string) {
	for i := range manifest.PendingPermissions {
		if manifest.PendingPermissions[i].RequestID == requestID {
			manifest.PendingPermissions = append(manifest.PendingPermissions[:i], manifest.PendingPermissions[i+1:]...)
			return
		}
	}
}

func makeSpaceMigrationPages(repo *spaceSessionRepository, items []SpaceIndexItem) []*SpaceIndexPage {
	var pages []*SpaceIndexPage
	page := &SpaceIndexPage{PageID: migrationSpacePageID(1), SpaceID: repo.spaceID, SessionID: repo.sessionID, Items: []SpaceIndexItem{}}
	// The repository's normal constructor derives IDs from its sequence. Use a
	// small local writer so migration never opens one file descriptor per item.
	estimated := spaceV2IndexMaxBytes - 1
	for _, item := range items {
		cost := len(item.Preview) + len(item.ItemID) + 256
		if len(page.Items) > 0 && (len(page.Items) >= spaceV2IndexMaxItems || estimated-cost <= 0) {
			pages = append(pages, page)
			page = &SpaceIndexPage{PageID: migrationSpacePageID(len(pages) + 1), SpaceID: repo.spaceID, SessionID: repo.sessionID, Items: []SpaceIndexItem{}}
			estimated = spaceV2IndexMaxBytes - 1
		}
		page.Items = append(page.Items, item)
		if len(page.Items) == 1 || item.SeqStart < page.SeqStart {
			page.SeqStart = item.SeqStart
		}
		if item.SeqEnd > page.SeqEnd {
			page.SeqEnd = item.SeqEnd
		}
		estimated -= cost
	}
	return append(pages, page)
}

func migrationSpacePageID(number int) string {
	return fmt.Sprintf("page-%020d-%020d-%08d", 1, 0, number)
}

func stageSpaceMigrationArtifacts(sourceRoot, stagingRoot string) error {
	return stageSpaceMigrationDirectory(sourceRoot, stagingRoot, "artifacts", func(name string, source io.Reader, destination io.Writer) error {
		if len(name) != 64 || strings.ToLower(name) != name {
			return errors.New("legacy artifact name/hash mismatch")
		}
		hash := sha256.New()
		if _, err := io.Copy(io.MultiWriter(destination, hash), source); err != nil {
			return err
		}
		if hex.EncodeToString(hash.Sum(nil)) != name {
			return errors.New("legacy artifact name/hash mismatch")
		}
		return nil
	})
}

func stageSpaceMigrationToolDetails(sourceRoot, stagingRoot string) error {
	return stageSpaceMigrationDirectory(sourceRoot, stagingRoot, "tool-details", func(_ string, source io.Reader, destination io.Writer) error {
		var detail map[string]any
		decoder := json.NewDecoder(io.TeeReader(source, destination))
		if err := decoder.Decode(&detail); err != nil {
			return fmt.Errorf("invalid legacy tool detail: %w", err)
		}
		var trailing any
		if err := decoder.Decode(&trailing); err != io.EOF {
			if err == nil {
				return errors.New("invalid legacy tool detail: multiple JSON values")
			}
			return fmt.Errorf("invalid legacy tool detail: %w", err)
		}
		return nil
	})
}

func stageSpaceMigrationDirectory(sourceRoot, stagingRoot, directory string, validate func(string, io.Reader, io.Writer) error) error {
	sourceDir := filepath.Join(sourceRoot, directory)
	entries, err := os.ReadDir(sourceDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") && directory == "tool-details" {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("legacy %s contains a non-regular file", directory)
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("legacy %s contains a symlink", directory)
		}
		source, err := os.Open(filepath.Join(sourceDir, entry.Name()))
		if err != nil {
			return err
		}
		full, err := resolveSpaceSessionPath(stagingRoot, path.Join(directory, entry.Name()))
		if err != nil {
			_ = source.Close()
			return err
		}
		err = writeSpaceMigrationAtomicReader(full, func(destination io.Writer) error {
			return validate(entry.Name(), source, destination)
		})
		closeErr := source.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

func writeSpaceMigrationAtomicReader(filePath string, write func(io.Writer) error) error {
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
	if err := write(file); err != nil {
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

func validateSpaceMigrationEventRefs(root string, event Event) error {
	return walkSpaceMigrationRefs(event, func(ref SpaceArtifactRef) error {
		if ref.ArtifactID == "" || ref.Path != path.Join("artifacts", ref.ArtifactID) || ref.Compression != "" && ref.Compression != "none" {
			return errors.New("invalid legacy artifact reference")
		}
		file, err := os.Open(filepath.Join(root, filepath.FromSlash(ref.Path)))
		if err != nil {
			return err
		}
		hash := sha256.New()
		size, copyErr := io.Copy(hash, file)
		closeErr := file.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		digest := hex.EncodeToString(hash.Sum(nil))
		if digest != ref.ArtifactID || ref.SHA256 != "" && ref.SHA256 != ref.ArtifactID || ref.Size != 0 && ref.Size != size {
			return errors.New("legacy artifact reference hash/size mismatch")
		}
		return nil
	}, func(toolCallID, detailPath string) error {
		expected, err := spaceToolDetailPath(toolCallID)
		if err != nil || detailPath != expected {
			return errors.New("invalid legacy tool detail reference")
		}
		file, err := os.Open(filepath.Join(root, filepath.FromSlash(detailPath)))
		if err != nil {
			return err
		}
		defer file.Close()
		var detail SpaceToolDetail
		if err := json.NewDecoder(file).Decode(&detail); err != nil {
			return err
		}
		if detail.ToolCallID != "" && detail.ToolCallID != toolCallID {
			return errors.New("legacy tool detail id mismatch")
		}
		return nil
	})
}

func walkSpaceMigrationRefs(value any, artifact func(SpaceArtifactRef) error, tool func(string, string) error) error {
	switch typed := value.(type) {
	case map[string]any:
		if raw, ok := typed["artifactRef"]; ok {
			data, err := json.Marshal(raw)
			if err != nil {
				return err
			}
			var ref SpaceArtifactRef
			if err := json.Unmarshal(data, &ref); err != nil {
				return err
			}
			if err := artifact(ref); err != nil {
				return err
			}
		}
		if call, ok := typed["toolCall"].(map[string]any); ok {
			if detailPath := spaceString(call, "detailRef"); detailPath != "" {
				if err := tool(spaceString(call, "toolCallId"), detailPath); err != nil {
					return err
				}
			}
		}
		for _, child := range typed {
			if err := walkSpaceMigrationRefs(child, artifact, tool); err != nil {
				return err
			}
		}
	case []any:
		for _, child := range typed {
			if err := walkSpaceMigrationRefs(child, artifact, tool); err != nil {
				return err
			}
		}
	}
	return nil
}

func publishSpaceMigration(stagingRoot, root string) ([]string, error) {
	var created []string
	err := filepath.WalkDir(stagingRoot, func(full string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return errors.New("space migration staging contains a symlink")
		}
		rel, err := filepath.Rel(stagingRoot, full)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == "session.json" {
			return nil // manifest-last
		}
		data, err := os.ReadFile(full)
		if err != nil {
			return err
		}
		destination, err := resolveSpaceSessionPath(root, rel)
		if err != nil {
			return err
		}
		if existing, err := os.ReadFile(destination); err == nil {
			if !bytes.Equal(existing, data) {
				return fmt.Errorf("space migration destination conflicts with existing file: %s", rel)
			}
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := spaceMigrationAtomicWrite(destination, data); err != nil {
			return err
		}
		created = append(created, destination)
		return nil
	})
	if err != nil {
		return created, err
	}
	return created, nil
}

func removeSpaceMigrationFiles(root string, files []string) error {
	var first error
	for i := len(files) - 1; i >= 0; i-- {
		if err := os.Remove(files[i]); err != nil && !errors.Is(err, os.ErrNotExist) && first == nil {
			first = err
		}
	}
	return first
}

func spaceMigrationExpectedEventCount(source []Event) int {
	lastByItem := map[string]Event{}
	toolIDs := map[string]string{}
	permissionIDs := map[string]string{}
	used := map[string]string{}
	identities := map[string]bool{}
	var lastSeq int64
	for i, original := range source {
		event := cloneSpaceEventValue(original).(Event)
		seq := nextSpaceMigrationSeq(original, i, lastSeq)
		lastSeq = seq
		itemID := spaceMigrationItemID(event, seq)
		id := spaceMigrationEventID(event, seq, itemID, lastByItem, toolIDs, permissionIDs, used)
		event["eventId"] = id
		identities[itemID+"\x00"+id] = true
		lastByItem[itemID] = event
	}
	return len(identities)
}

func validateSpaceMigrationEvents(events []Event, expected int) error {
	if len(events) != expected {
		return fmt.Errorf("space migration event count mismatch: got %d, want %d", len(events), expected)
	}
	for i, event := range events {
		if eventSeq(event) <= 0 {
			return fmt.Errorf("space migration event %d has no sequence", i+1)
		}
		if spaceString(event, "eventId") == "" {
			return fmt.Errorf("space migration event %d has no identity", i+1)
		}
	}
	return nil
}

func readSpaceMigrationManifest(filename, spaceID, sessionID string) (SpaceSessionManifest, bool) {
	var manifest SpaceSessionManifest
	data, err := os.ReadFile(filename)
	if err != nil || json.Unmarshal(data, &manifest) != nil {
		return manifest, false
	}
	return manifest, manifest.SchemaVersion == spaceV2SchemaVersion && manifest.SpaceID == spaceID && manifest.SessionID == sessionID
}

func readSpaceMigrationMetadata(filename, spaceID, sessionID string) (spaceMigrationMetadata, bool) {
	var metadata spaceMigrationMetadata
	data, err := os.ReadFile(filename)
	if err != nil || json.Unmarshal(data, &metadata) != nil {
		return metadata, false
	}
	return metadata, metadata.SpaceID == spaceID && metadata.SessionID == sessionID
}

func writeSpaceMigrationMetadata(filename string, metadata spaceMigrationMetadata) error {
	data, err := json.MarshalIndent(metadata, "", "  ")
	if err != nil {
		return err
	}
	return spaceMigrationAtomicWrite(filename, data)
}

func writeSpaceMigrationManifest(filename string, manifest SpaceSessionManifest) error {
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	return spaceMigrationAtomicWrite(filename, data)
}

func appendSpaceMigrationJournal(filename string, record spaceMigrationJournalRecord) error {
	if err := os.MkdirAll(filepath.Dir(filename), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	data = append(data, '\n')
	file, err := os.OpenFile(filename, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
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
	return syncDir(filepath.Dir(filename))
}

func readSpaceMigrationJournalEvents(filename string) ([]Event, error) {
	file, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var events []Event
	reader := bufio.NewReader(file)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 && line[len(line)-1] == '\n' {
			var record spaceMigrationJournalRecord
			if err := json.Unmarshal(line, &record); err != nil {
				return nil, fmt.Errorf("decode space migration journal: %w", err)
			}
			if record.Event != nil {
				events = append(events, record.Event)
			}
		}
		if errors.Is(readErr, io.EOF) {
			break // ignore an incomplete crash tail
		}
		if readErr != nil {
			return nil, readErr
		}
	}
	return events, nil
}

func mustReadSpaceMigrationFile(filename string) []byte {
	data, _ := os.ReadFile(filename)
	return data
}
