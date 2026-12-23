package host

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/antdv-next/x-chat/internal/sidecar"
)

// sidecarProc is the Node process that runs acp-hub. It speaks NDJSON:
// requests with an id get a response with that id; frames without an id
// are notifications (events of a session, a session closing).
type sidecarProc struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	writeMu sync.Mutex
	nextID  atomic.Int64

	mu      sync.Mutex
	pending map[int64]chan rpcResponse
	closed  bool
	dead    chan struct{}
	err     error
	// onCall answers sidecar-initiated requests (id + method). It must never
	// block on the sidecar itself.
	onCall func(method string, params json.RawMessage) (any, error)
}

// answer executes one sidecar-initiated call and writes the response frame.
func (p *sidecarProc) answer(id int64, method string, params json.RawMessage) {
	resp := map[string]any{"id": id}
	if p.onCall == nil {
		resp["error"] = map[string]any{"message": "host does not handle " + method, "code": "unsupported"}
	} else if result, err := p.onCall(method, params); err != nil {
		resp["error"] = map[string]any{"message": err.Error(), "code": "host_error"}
	} else {
		resp["result"] = result
	}
	b, err := json.Marshal(resp)
	if err != nil {
		return
	}
	p.writeMu.Lock()
	_, _ = p.stdin.Write(append(b, '\n'))
	p.writeMu.Unlock()
}

type rpcResponse struct {
	Result json.RawMessage `json:"result"`
	Error  *RPCError       `json:"error"`
}

// RPCError is an error the sidecar reported for a call.
type RPCError struct {
	Message string `json:"message"`
	Code    string `json:"code"`
}

func (e *RPCError) Error() string { return e.Message }

type frame struct {
	ID     int64           `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *RPCError       `json:"error"`
}

// sidecarScript writes the embedded bundle into the cache directory, named
// by its hash so that concurrent versions of the app never clobber each other.
func sidecarScript(cacheDir string) (string, error) {
	src := sidecar.Script()
	if len(src) == 0 {
		return "", errors.New("sidecar 未构建：先运行 pnpm build:sidecar")
	}
	sum := sha256.Sum256(src)
	dir := filepath.Join(cacheDir, "sidecar")
	path := filepath.Join(dir, "sidecar-"+hex.EncodeToString(sum[:6])+".mjs")
	if b, err := os.ReadFile(path); err == nil && len(b) == len(src) {
		pruneOldSidecarScripts(dir, filepath.Base(path), 7*24*time.Hour)
		return path, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	if err := writeAtomic(path, src); err != nil {
		return "", err
	}
	pruneOldSidecarScripts(dir, filepath.Base(path), 7*24*time.Hour)
	return path, nil
}

// pruneOldSidecarScripts removes stale cached sidecar bundles older than maxAge
// so upgrades do not accumulate old scripts while concurrent instances stay safe.
func pruneOldSidecarScripts(dir, keepName string, maxAge time.Duration) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-maxAge)
	for _, ent := range entries {
		name := ent.Name()
		if name == keepName || ent.IsDir() {
			continue
		}
		if len(name) < len("sidecar-.mjs") || name[:8] != "sidecar-" || name[len(name)-4:] != ".mjs" {
			continue
		}
		info, err := ent.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		_ = os.Remove(filepath.Join(dir, name))
	}
}

func startSidecar(node, script string, env []string, onNotify func(method string, params json.RawMessage), onCall func(method string, params json.RawMessage) (any, error)) (*sidecarProc, error) {
	cmd := execCmd(node, script)
	cmd.Env = env
	cmd.Stderr = os.Stderr
	prepareSidecarProc(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动 node 失败（%s）：%w", node, err)
	}
	p := &sidecarProc{
		cmd:     cmd,
		stdin:   stdin,
		pending: map[int64]chan rpcResponse{},
		dead:    make(chan struct{}),
		onCall:  onCall,
	}
	ready := make(chan struct{})
	var readyOnce sync.Once
	type notifyMsg struct {
		method string
		params json.RawMessage
	}
	var notifyMu sync.Mutex
	notifyCond := sync.NewCond(&notifyMu)
	var notifyQueue []notifyMsg
	notifyClosed := false
	notifyDone := make(chan struct{})
	// Dispatch notifications on a dedicated FIFO goroutine so an onNotify
	// callback that issues an RPC back into the sidecar (e.g. a Leader turn
	// finishing with an interrupting dispatch) can never self-deadlock the
	// stdout frame reader.
	go func() {
		defer close(notifyDone)
		for {
			notifyMu.Lock()
			for len(notifyQueue) == 0 && !notifyClosed {
				notifyCond.Wait()
			}
			if len(notifyQueue) == 0 && notifyClosed {
				notifyMu.Unlock()
				return
			}
			batch := notifyQueue
			notifyQueue = nil
			notifyMu.Unlock()
			for _, msg := range batch {
				onNotify(msg.method, msg.params)
			}
		}
	}()
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
		for sc.Scan() {
			var f frame
			if err := json.Unmarshal(sc.Bytes(), &f); err != nil {
				log.Printf("sidecar: bad frame: %v", err)
				continue
			}
			if f.ID != 0 && f.Method == "" {
				p.mu.Lock()
				ch := p.pending[f.ID]
				delete(p.pending, f.ID)
				p.mu.Unlock()
				if ch != nil {
					ch <- rpcResponse{Result: f.Result, Error: f.Error}
				}
				continue
			}
			if f.Method == "ready" {
				readyOnce.Do(func() { close(ready) })
				continue
			}
			if f.ID != 0 {
				// The sidecar can call back into the host (e.g. an MCP tool
				// requesting a space handoff) and needs a synchronous answer.
				go p.answer(f.ID, f.Method, f.Params)
				continue
			}
			if onNotify != nil {
				notifyMu.Lock()
				notifyQueue = append(notifyQueue, notifyMsg{method: f.Method, params: f.Params})
				notifyMu.Unlock()
				notifyCond.Signal()
			}
		}
		scanErr := sc.Err()
		if scanErr != nil {
			log.Printf("sidecar: stdout scanner error: %v", scanErr)
			_ = killCmdTree(cmd)
		}
		err := cmd.Wait()
		p.mu.Lock()
		p.closed = true
		if scanErr != nil {
			err = fmt.Errorf("sidecar stdout 读取失败: %w", scanErr)
		} else if err == nil {
			err = errors.New("sidecar 已退出")
		}
		p.err = err
		for id, ch := range p.pending {
			ch <- rpcResponse{Error: &RPCError{Message: "sidecar 意外退出：" + err.Error(), Code: "connection_closed"}}
			delete(p.pending, id)
		}
		p.mu.Unlock()
		notifyMu.Lock()
		notifyClosed = true
		notifyMu.Unlock()
		notifyCond.Broadcast()
		<-notifyDone
		close(p.dead)
	}()
	select {
	case <-ready:
		return p, nil
	case <-p.dead:
		return nil, fmt.Errorf("sidecar 启动即退出：%v", p.err)
	case <-time.After(15 * time.Second):
		_ = killCmdTree(cmd)
		return nil, errors.New("sidecar 启动超时")
	}
}

func (p *sidecarProc) alive() bool {
	select {
	case <-p.dead:
		return false
	default:
		return true
	}
}

// call sends a request and waits for its response, or for ctx to end.
func (p *sidecarProc) call(ctx context.Context, method string, params any, out any) error {
	id := p.nextID.Add(1)
	ch := make(chan rpcResponse, 1)
	p.mu.Lock()
	if p.closed || !p.alive() {
		p.mu.Unlock()
		return &RPCError{Message: "sidecar 未运行", Code: "connection_closed"}
	}
	p.pending[id] = ch
	p.mu.Unlock()

	b, err := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
	if err != nil {
		p.mu.Lock()
		delete(p.pending, id)
		p.mu.Unlock()
		return err
	}
	p.writeMu.Lock()
	_, err = p.stdin.Write(append(b, '\n'))
	p.writeMu.Unlock()
	if err != nil {
		p.mu.Lock()
		delete(p.pending, id)
		p.mu.Unlock()
		return err
	}
	select {
	case res := <-ch:
		if res.Error != nil {
			return res.Error
		}
		if out != nil && len(res.Result) > 0 {
			return json.Unmarshal(res.Result, out)
		}
		return nil
	case <-ctx.Done():
		p.mu.Lock()
		delete(p.pending, id)
		p.mu.Unlock()
		return ctx.Err()
	}
}

func (p *sidecarProc) stop() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = p.call(ctx, "shutdown", nil, nil)
	_ = p.stdin.Close()
	select {
	case <-p.dead:
	case <-time.After(4 * time.Second):
		_ = killCmdTree(p.cmd)
	}
}
