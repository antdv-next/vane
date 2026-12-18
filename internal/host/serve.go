package host

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Hub fans pushes out to the pages connected over HTTP (web mode) and retains
// a bounded global-seq replay buffer so slow or reconnecting SSE clients can
// resume from afterSeq / Last-Event-ID without losing real-time window events.
type Hub struct {
	mu       sync.Mutex
	subs     map[chan []byte]struct{}
	subCount atomic.Int32
	log      *pushLog
}

func NewHub() *Hub {
	return &Hub{
		subs: map[chan []byte]struct{}{},
		log:  newPushLog(defaultPushReplayCapacity),
	}
}

// Push records p in the global replay log and fans it out to connected pages.
func (h *Hub) Push(p Push) {
	if h.log == nil {
		h.log = newPushLog(defaultPushReplayCapacity)
	}
	h.mu.Lock()
	p = h.log.record(p)
	if len(h.subs) == 0 {
		h.mu.Unlock()
		return
	}
	b, err := json.Marshal(p)
	if err != nil {
		h.mu.Unlock()
		return
	}
	for ch := range h.subs {
		select {
		case ch <- b:
		default:
			// Slow subscriber is disconnected cleanly; its missed events stay
			// in h.log so it catches up via ?afterSeq=<lastSeq> on reconnect.
			close(ch)
			delete(h.subs, ch)
			h.subCount.Store(int32(len(h.subs)))
		}
	}
	h.mu.Unlock()
}

func (h *Hub) subscribe() chan []byte {
	ch := make(chan []byte, 1024)
	h.mu.Lock()
	h.subs[ch] = struct{}{}
	h.subCount.Store(int32(len(h.subs)))
	h.mu.Unlock()
	return ch
}

// subscribeAfter atomically captures missed pushes after afterSeq and registers
// a live subscription channel under the same lock so no push can be missed or
// duplicated across the replay/live boundary.
func (h *Hub) subscribeAfter(afterSeq uint64, pushEpoch string) (chan []byte, PushReplayResult) {
	ch := make(chan []byte, 1024)
	h.mu.Lock()
	if h.log == nil {
		h.log = newPushLog(defaultPushReplayCapacity)
	}
	replay := h.log.replay(afterSeq, pushEpoch)
	h.subs[ch] = struct{}{}
	h.subCount.Store(int32(len(h.subs)))
	h.mu.Unlock()
	return ch, replay
}

func (h *Hub) unsubscribe(ch chan []byte) {
	h.mu.Lock()
	if _, ok := h.subs[ch]; ok {
		delete(h.subs, ch)
		h.subCount.Store(int32(len(h.subs)))
		close(ch)
	}
	h.mu.Unlock()
}

// Handler serves the frontend and the API over HTTP: POST /api/call/<Method>
// with a JSON array of arguments, and GET /api/push, a stream of pushes
// (server-sent events). When token isn't empty every request must carry it,
// as ?token= once (which sets a cookie) or as a bearer token.
func Handler(api *API, hub *Hub, frontend fs.FS, token string) http.Handler {
	const tokenCookie = "x_chat_token"
	mux := http.NewServeMux()
	calls := methodTable(api)

	mux.HandleFunc("POST /api/call/{method}", func(w http.ResponseWriter, r *http.Request) {
		m, ok := calls[r.PathValue("method")]
		if !ok {
			httpError(w, http.StatusNotFound, "no such method")
			return
		}
		var args []json.RawMessage
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<20)).Decode(&args); err != nil {
			httpError(w, http.StatusBadRequest, "body must be a JSON array of arguments")
			return
		}
		out, err := m.call(r.Context(), args)
		w.Header().Set("Content-Type", "application/json")
		if err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": out})
	})

	mux.HandleFunc("GET /api/workspace/file", serveWorkspaceFile)
	mux.HandleFunc("GET /api/space/artifact/{space}/{session}/{artifact}", api.serveSpaceArtifact)
	// When remote control is disabled, authenticated /api/remote/* requests get 404
	// instead of falling through to the SPA index.html fallback.
	disabledRemote := func(w http.ResponseWriter, r *http.Request) {
		httpError(w, http.StatusNotFound, "remote control disabled")
	}
	mux.HandleFunc("GET /api/remote/", disabledRemote)
	mux.HandleFunc("OPTIONS /api/remote/", disabledRemote)
	mux.HandleFunc("POST /api/remote/", disabledRemote)

	// Remote E2EE endpoints perform their own mutual Ed25519 + X25519 authentication,
	// so they bypass the legacy serve-mode cookie/bearer gate.
	remoteMux := http.NewServeMux()
	if api != nil && api.h != nil && api.h.remote != nil {
		api.h.remote.MountRoutes(remoteMux)
	}

	mux.HandleFunc("GET /api/push", func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			httpError(w, http.StatusInternalServerError, "streaming unsupported")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Accel-Buffering", "no")

		var afterSeq uint64
		if raw := strings.TrimSpace(r.URL.Query().Get("afterSeq")); raw != "" {
			if n, err := strconv.ParseUint(raw, 10, 64); err == nil {
				afterSeq = n
			}
		} else if raw := strings.TrimSpace(r.Header.Get("Last-Event-ID")); raw != "" {
			if n, err := strconv.ParseUint(raw, 10, 64); err == nil {
				afterSeq = n
			}
		}
		pushEpoch := strings.TrimSpace(r.URL.Query().Get("pushEpoch"))

		ch, replay := hub.subscribeAfter(afterSeq, pushEpoch)
		defer hub.unsubscribe(ch)
		_, _ = fmt.Fprint(w, ": hello\n\n")
		var lastSentSeq uint64
		if afterSeq > 0 && replay.Truncated {
			resetPayload, _ := json.Marshal(map[string]any{
				"pushEpoch": replay.PushEpoch,
				"latestSeq": replay.LatestSeq,
				"oldestSeq": replay.OldestSeq,
			})
			_, _ = fmt.Fprintf(w, "event: reset\ndata: %s\n\n", resetPayload)
		} else {
			for _, p := range replay.Pushes {
				b, err := json.Marshal(p)
				if err != nil {
					continue
				}
				if p.Seq > 0 {
					_, _ = fmt.Fprintf(w, "id: %d\ndata: %s\n\n", p.Seq, b)
					if p.Seq > lastSentSeq {
						lastSentSeq = p.Seq
					}
				} else {
					_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
				}
			}
		}
		flusher.Flush()
		tick := time.NewTicker(20 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case b, ok := <-ch:
				if !ok {
					return
				}
				var env struct {
					Seq uint64 `json:"seq"`
				}
				if json.Unmarshal(b, &env) == nil && env.Seq > 0 {
					if env.Seq <= lastSentSeq {
						continue
					}
					lastSentSeq = env.Seq
					_, _ = fmt.Fprintf(w, "id: %d\ndata: %s\n\n", env.Seq, b)
				} else {
					_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
				}
				flusher.Flush()
			case <-tick.C:
				_, _ = fmt.Fprint(w, ": ping\n\n")
				flusher.Flush()
			}
		}
	})

	files := http.FileServerFS(frontend)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" {
			p = "index.html"
		}
		if _, err := fs.Stat(frontend, p); err != nil {
			// Client-side routes fall back to the page.
			r = r.Clone(r.Context())
			r.URL.Path = "/"
		}
		if strings.HasPrefix(p, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		files.ServeHTTP(w, r)
	})

	withRemote := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/remote/") &&
				api != nil && api.h != nil && api.h.remote != nil && api.h.remote.IsEnabled() {
				remoteMux.ServeHTTP(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	}

	if token == "" {
		return withRemote(mux)
	}
	return withRemote(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query().Get("token"); q != "" && subtle.ConstantTimeCompare([]byte(q), []byte(token)) == 1 {
			http.SetCookie(w, &http.Cookie{Name: tokenCookie, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 30 * 24 * 3600})
			u := *r.URL
			qs := u.Query()
			qs.Del("token")
			u.RawQuery = qs.Encode()
			http.Redirect(w, r, u.RequestURI(), http.StatusFound)
			return
		}
		got := ""
		if c, err := r.Cookie(tokenCookie); err == nil {
			got = c.Value
		}
		if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
			got = strings.TrimPrefix(auth, "Bearer ")
		}
		if subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = fmt.Fprint(w, unauthorizedPage)
			return
		}
		mux.ServeHTTP(w, r)
	}))
}

const unauthorizedPage = `<!doctype html><meta charset="utf-8"><title>x-chat</title>
<style>body{font:15px/1.6 system-ui,sans-serif;display:grid;place-items:center;height:100vh;margin:0;color:#444;background:#fafaf9}
code{background:#eee;padding:2px 6px;border-radius:4px}</style>
<div><h2>需要访问令牌</h2><p>用 <code>x-chat serve</code> 启动时打印的链接打开（带 <code>?token=</code>）。</p></div>`

func httpError(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

type method struct {
	fn      reflect.Value
	params  []reflect.Type
	withCtx bool
}

var ctxType = reflect.TypeFor[context.Context]()
var errType = reflect.TypeFor[error]()

func methodTable(v any) map[string]method {
	out := map[string]method{}
	rv := reflect.ValueOf(v)
	rt := rv.Type()
	for i := 0; i < rt.NumMethod(); i++ {
		m := rt.Method(i)
		fn := rv.Method(i)
		ft := fn.Type()
		mm := method{fn: fn}
		for j := 0; j < ft.NumIn(); j++ {
			in := ft.In(j)
			if j == 0 && in == ctxType {
				mm.withCtx = true
				continue
			}
			mm.params = append(mm.params, in)
		}
		out[m.Name] = mm
	}
	return out
}

func (m method) call(ctx context.Context, raw []json.RawMessage) (any, error) {
	if len(raw) > len(m.params) {
		return nil, fmt.Errorf("too many arguments")
	}
	in := []reflect.Value{}
	if m.withCtx {
		in = append(in, reflect.ValueOf(ctx))
	}
	for i, t := range m.params {
		p := reflect.New(t)
		if i < len(raw) && len(raw[i]) > 0 {
			if err := json.Unmarshal(raw[i], p.Interface()); err != nil {
				return nil, fmt.Errorf("argument %d: %w", i+1, err)
			}
		}
		in = append(in, p.Elem())
	}
	out := m.fn.Call(in)
	var result any
	for _, o := range out {
		if o.Type() == errType {
			if !o.IsNil() {
				return nil, o.Interface().(error)
			}
			continue
		}
		result = o.Interface()
	}
	return result, nil
}
