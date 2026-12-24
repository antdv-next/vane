package host

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const (
	spaceArtifactInlineLimit = 16 << 10
	spaceArtifactTextPreview = 1000
)

type spaceArtifactStore struct {
	root string
}

func resolveSpaceSessionPath(root, rel string) (string, error) {
	if rel == "" || strings.ContainsRune(rel, 0) || path.IsAbs(rel) || strings.Contains(rel, "\\") {
		return "", errors.New("invalid session-relative path")
	}
	clean := path.Clean(rel)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", errors.New("session path escapes root")
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(rootAbs); err == nil {
		rootAbs = resolved
	}
	fullAbs, err := filepath.Abs(filepath.Join(rootAbs, filepath.FromSlash(clean)))
	if err != nil {
		return "", err
	}
	relCheck, err := filepath.Rel(rootAbs, fullAbs)
	if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
		return "", errors.New("session path escapes root")
	}
	current := rootAbs
	for _, part := range strings.Split(relCheck, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		resolved, err := filepath.EvalSymlinks(current)
		if err != nil {
			return "", err
		}
		resolvedRel, err := filepath.Rel(rootAbs, resolved)
		if err != nil || resolvedRel == ".." || strings.HasPrefix(resolvedRel, ".."+string(filepath.Separator)) {
			return "", errors.New("session symlink escapes root")
		}
	}
	return fullAbs, nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (s *spaceArtifactStore) Put(data []byte, mimeType string) (SpaceArtifactRef, error) {
	id := sha256Hex(data)
	rel := path.Join("artifacts", id)
	full, err := resolveSpaceSessionPath(s.root, rel)
	if err != nil {
		return SpaceArtifactRef{}, err
	}
	if _, err := os.Stat(full); err == nil {
		existing, readErr := os.ReadFile(full)
		if readErr != nil {
			return SpaceArtifactRef{}, readErr
		}
		if sha256Hex(existing) != id {
			return SpaceArtifactRef{}, errors.New("artifact hash mismatch")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return SpaceArtifactRef{}, err
	} else {
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			return SpaceArtifactRef{}, err
		}
		if err := writeSpaceArtifactAtomic(full, data); err != nil {
			return SpaceArtifactRef{}, err
		}
	}
	return SpaceArtifactRef{
		ArtifactID:  id,
		Path:        rel,
		MIMEType:    mimeType,
		Size:        int64(len(data)),
		SHA256:      id,
		Compression: "none",
	}, nil
}

func writeSpaceArtifactAtomic(filePath string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(filePath), "."+filepath.Base(filePath)+".tmp-*")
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
	return nil
}

func (s *spaceArtifactStore) Get(artifactID string) ([]byte, error) {
	if len(artifactID) != sha256.Size*2 {
		return nil, errors.New("invalid artifact id")
	}
	if _, err := hex.DecodeString(artifactID); err != nil {
		return nil, errors.New("invalid artifact id")
	}
	full, err := resolveSpaceSessionPath(s.root, path.Join("artifacts", artifactID))
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return nil, err
	}
	if sha256Hex(data) != artifactID {
		return nil, errors.New("artifact hash mismatch")
	}
	return data, nil
}

func (h *Host) getSpaceArtifact(spaceID, sessionID, artifactID string) (SpaceArtifact, error) {
	if _, ok := h.spaces.get(spaceID); !ok {
		return SpaceArtifact{}, errors.New("协作空间不存在")
	}
	found := false
	for _, session := range h.spaces.sessionsOf(spaceID) {
		if session.ID == sessionID {
			found = true
			break
		}
	}
	if !found {
		return SpaceArtifact{}, errors.New("协作会话不存在")
	}
	store := &spaceArtifactStore{root: h.spaces.sessionDir(spaceID, sessionID)}
	data, err := store.Get(artifactID)
	if err != nil {
		return SpaceArtifact{}, err
	}
	return SpaceArtifact{
		Ref: SpaceArtifactRef{
			ArtifactID:  artifactID,
			Path:        path.Join("artifacts", artifactID),
			MIMEType:    http.DetectContentType(data),
			Size:        int64(len(data)),
			SHA256:      artifactID,
			Compression: "none",
		},
		Data: base64.StdEncoding.EncodeToString(data),
	}, nil
}

func normalizeSpaceEvent(event Event, artifacts *spaceArtifactStore) (Event, error) {
	cp := cloneSpaceEventValue(event).(map[string]any)
	if eventType, _ := cp["type"].(string); eventType == "permission_request" {
		if call, ok := cp["toolCall"].(map[string]any); ok {
			slim := slimPermissionToolCall(call)
			if id, _ := slim["toolCallId"].(string); id != "" {
				cp["toolCallId"] = id
			}
			cp["toolCall"] = slim
		}
		return cp, nil
	}
	if call, ok := cp["toolCall"].(map[string]any); ok {
		delete(call, "rawOutput")
		if err := normalizeSpaceToolContent(call, artifacts); err != nil {
			return nil, err
		}
	}
	switch blocks := cp["blocks"].(type) {
	case []any:
		for _, raw := range blocks {
			if block, ok := raw.(map[string]any); ok && block["type"] == "image" {
				if err := normalizeSpaceImageBlock(block, artifacts); err != nil {
					return nil, err
				}
			}
		}
	case []map[string]any:
		for _, block := range blocks {
			if block["type"] == "image" {
				if err := normalizeSpaceImageBlock(block, artifacts); err != nil {
					return nil, err
				}
			}
		}
	}
	return cp, nil
}

func normalizeSpaceToolContent(call map[string]any, artifacts *spaceArtifactStore) error {
	if artifacts == nil {
		return nil
	}
	content, ok := call["content"].([]any)
	if !ok {
		return nil
	}
	for _, raw := range content {
		item, ok := raw.(map[string]any)
		if !ok || item["type"] != "content" {
			continue
		}
		inner, ok := item["content"].(map[string]any)
		if !ok {
			continue
		}
		switch inner["type"] {
		case "image":
			if err := normalizeSpaceImageBlock(inner, artifacts); err != nil {
				return err
			}
		case "text":
			text, _ := inner["text"].(string)
			if len(text) <= spaceArtifactInlineLimit {
				continue
			}
			ref, err := artifacts.Put([]byte(text), "text/plain; charset=utf-8")
			if err != nil {
				return err
			}
			ref.Preview = truncateSpaceArtifactText(text)
			inner["text"] = ref.Preview
			inner["textTruncated"] = true
			inner["artifactRef"] = ref
		}
	}
	return nil
}

func normalizeSpaceImageBlock(block map[string]any, artifacts *spaceArtifactStore) error {
	if artifacts == nil {
		return nil
	}
	data, _ := block["data"].(string)
	if data == "" || len(data) <= spaceArtifactInlineLimit {
		return nil
	}
	raw := data
	mimeType, _ := block["mimeType"].(string)
	if strings.HasPrefix(data, "data:") {
		comma := strings.IndexByte(data, ',')
		if comma < 0 {
			return errors.New("invalid image data URL")
		}
		metadata := data[5:comma]
		if parsed, _, err := mime.ParseMediaType(metadata); err == nil && mimeType == "" {
			mimeType = parsed
		}
		raw = data[comma+1:]
	}
	decoded, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return fmt.Errorf("decode image artifact: %w", err)
	}
	if mimeType == "" {
		mimeType = http.DetectContentType(decoded)
	}
	ref, err := artifacts.Put(decoded, mimeType)
	if err != nil {
		return err
	}
	delete(block, "data")
	block["artifactRef"] = ref
	return nil
}

func slimPermissionToolCall(call map[string]any) map[string]any {
	out := make(map[string]any, 5)
	for _, key := range []string{"toolCallId", "title", "kind", "status", "locations"} {
		if v, ok := call[key]; ok && v != nil {
			out[key] = v
		}
	}
	return out
}

func truncateSpaceArtifactText(text string) string {
	runes := []rune(text)
	if len(runes) <= spaceArtifactTextPreview {
		return text
	}
	return string(runes[:spaceArtifactTextPreview]) + "…"
}
