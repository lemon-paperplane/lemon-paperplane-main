// Package api 是本机 HTTP 服务：操作调用、SSE 事件流、控制台日志流、插件静态文件、MCP。
package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime/pprof"
	"strconv"
	"strings"
	"time"

	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/engine"
	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/i18n"
	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/mcp"
	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/model"
	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/ops"
	"github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-core/internal/store"
	sdk "github.com/lemon-paperplane/lemon-paperplane-main/lemon-paperplane-main-plugin-sdk"
)

// Runtime 是 runtime.json 的内容。
type Runtime struct {
	Port       int    `json:"port"`
	Token      string `json:"token"`
	PID        int    `json:"pid"`
	Version    string `json:"version"`
	Executable string `json:"executable"`
}

// Server 是 HTTP 服务。
type Server struct {
	E         *engine.Engine
	Reg       *ops.Registry
	MCP       *mcp.Handler
	Token     string
	Port      int
	EditorDir string // 编辑器网页目录
	srv       *http.Server
	ln        net.Listener
	mux       http.Handler
}

// NewToken 生成随机 token。
func NewToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Listen 监听 127.0.0.1:port（被占用则用随机端口）。
func (s *Server) Listen(port int) error {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
	}
	s.ln = ln
	s.Port = ln.Addr().(*net.TCPAddr).Port
	return nil
}

// Base 返回 API 根地址。
func (s *Server) Base() string { return fmt.Sprintf("http://127.0.0.1:%d", s.Port) }

// Handler 返回不含本机令牌校验的接口路由（远程监听在外面套自己的认证）。
func (s *Server) Handler() http.Handler {
	if s.mux == nil {
		s.mux = s.routes()
	}
	return s.mux
}

// Serve 阻塞提供服务。
func (s *Server) Serve() error {
	s.srv = &http.Server{Handler: s.guard(s.Handler()), ReadHeaderTimeout: 10 * time.Second}
	err := s.srv.Serve(s.ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/call/", s.handleCall)
	mux.HandleFunc("/api/v1/ops", s.handleOps)
	mux.HandleFunc("/api/v1/events", s.handleEvents)
	mux.HandleFunc("/api/v1/consoles/", s.handleConsole)
	mux.HandleFunc("/api/v1/terminals/", s.handleTerminal)
	mux.HandleFunc("/api/v1/files/raw", s.handleFileRaw)
	mux.HandleFunc("/api/v1/plugins/", s.handlePluginFile)
	mux.HandleFunc("/plugins/", s.handlePluginFile)
	mux.HandleFunc("/mcp", s.handleMCP)
	mux.HandleFunc("/editor/", s.handleEditor)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok") })
	// 排查卡死：全部协程的调用栈（Windows 没有 SIGQUIT）。同样要令牌；只在设了 PAPERPLANE_DEBUG 时开放
	if os.Getenv("PAPERPLANE_DEBUG") != "" {
		mux.HandleFunc("/debug/goroutines", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_ = pprof.Lookup("goroutine").WriteTo(w, 2)
		})
	}
	return mux
}

// Shutdown 关闭服务。
func (s *Server) Shutdown(ctx context.Context) {
	if s.srv != nil {
		_ = s.srv.Shutdown(ctx)
	}
}

// guard 做 Host/Origin/Token 校验。
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		port := strconv.Itoa(s.Port)
		if host != "127.0.0.1:"+port && host != "localhost:"+port && host != "[::1]:"+port {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if r.URL.Path == "/healthz" || strings.HasPrefix(r.URL.Path, "/editor/") {
			// 编辑器网页是静态资源，不含敏感数据；网页调用 API 时仍须带 token
			next.ServeHTTP(w, r)
			return
		}
		static := strings.HasPrefix(r.URL.Path, "/plugins/") || strings.HasPrefix(r.URL.Path, "/api/v1/plugins/")
		if origin := r.Header.Get("Origin"); origin != "" && origin != s.Base() && origin != "http://localhost:"+port {
			http.Error(w, "forbidden origin", http.StatusForbidden)
			return
		}
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if tok == "" && (static || r.Method == http.MethodGet) {
			tok = r.URL.Query().Get("token")
		}
		if subtle.ConstantTimeCompare([]byte(tok), []byte(s.Token)) != 1 {
			writeErr(w, http.StatusUnauthorized, "unauthorized", "invalid token")
			return
		}
		next.ServeHTTP(w, r)
	})
}

type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"` // 插件给出的结构化信息，如 {"reason":"identityMissing"}
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeErrData(w, status, code, msg, nil)
}

func writeErrData(w http.ResponseWriter, status int, code, msg string, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": apiError{Code: code, Message: msg, Data: data}})
}

// codedError 是自带错误码的错误（远程网关等）。
type codedError interface {
	error
	Code() string
	Status() int
	Data() any
}

// ErrorData 取插件错误里的结构化 data。
func ErrorData(err error) any {
	var ce codedError
	if errors.As(err, &ce) {
		return ce.Data()
	}
	var re *sdk.Error
	if errors.As(err, &re) {
		return re.Data
	}
	return nil
}

// ErrorInfo 把错误映射为 HTTP 状态与错误码。
func ErrorInfo(err error) (int, string, string) {
	var ce codedError
	if errors.As(err, &ce) {
		return ce.Status(), ce.Code(), ce.Error()
	}
	var ue *engine.UserError
	var br *ops.BadRequest
	var re *sdk.Error
	switch {
	case errors.Is(err, engine.ErrNotFound), errors.Is(err, store.ErrNotFound):
		return 404, "not_found", i18n.T("err.notFound")
	case errors.Is(err, ops.ErrUnknownOp):
		return 404, "not_found", err.Error()
	case errors.As(err, &ue):
		return 400, "user_error", ue.Msg
	case errors.As(err, &br):
		return 400, "bad_request", br.Msg
	case errors.As(err, &re):
		switch re.Code {
		case sdk.ErrCodeNotSupported:
			return 400, "not_supported", re.Message
		case sdk.ErrCodeUserError:
			return 400, "user_error", re.Message
		case sdk.ErrCodeCancelled:
			return 409, "cancelled", re.Message
		}
		return 502, "plugin_error", re.Message
	case errors.Is(err, context.Canceled):
		return 409, "cancelled", "cancelled"
	}
	return 500, "internal", err.Error()
}

func (s *Server) handleCall(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "bad_request", "POST only")
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/api/v1/call/")
	body, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	if err != nil {
		writeErr(w, 400, "bad_request", err.Error())
		return
	}
	res, err := s.Reg.Call(r.Context(), name, body)
	if err != nil {
		st, code, msg := ErrorInfo(err)
		writeErrData(w, st, code, msg, ErrorData(err))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"result": res})
}

// CallHandler 是 /api/v1/call/<名称> 的处理（网关用它在本机处理「这台电脑上」的取回操作）。
func (s *Server) CallHandler() http.Handler { return http.HandlerFunc(s.handleCall) }

// handleFileRaw：GET /api/v1/files/raw?projectId=…&path=… 流式下载一个文件（取回用；支持 Range 断点）。
// path 用 fetch.match 给的：工程内是相对工程根的路径，工程外是绝对路径。
func (s *Server) handleFileRaw(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeErr(w, http.StatusMethodNotAllowed, "bad_request", "GET only")
		return
	}
	q := r.URL.Query()
	f, st, err := s.E.OpenFetchFile(q.Get("projectId"), q.Get("path"))
	if err != nil {
		code, c, msg := ErrorInfo(err)
		writeErr(w, code, c, msg)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, st.Name(), st.ModTime(), f)
}

func (s *Server) handleOps(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.Reg.All())
}

func sseHeaders(w http.ResponseWriter) (http.Flusher, bool) {
	f, ok := w.(http.Flusher)
	if !ok {
		return nil, false
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(200)
	f.Flush()
	return f, true
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	ch, cancel := s.E.Bus.Subscribe()
	defer cancel()
	f, ok := sseHeaders(w)
	if !ok {
		return
	}
	hello, _ := json.Marshal(model.Event{Type: "hello", Data: s.E.SystemInfo(os.Getpid(), i18n.Locale(), s.Base()+"/mcp")})
	fmt.Fprintf(w, "data: %s\n\n", hello)
	f.Flush()
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			f.Flush()
		case ev, ok := <-ch:
			if !ok {
				return
			}
			b, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			fmt.Fprintf(w, "data: %s\n\n", b)
			f.Flush()
		}
	}
}

func (s *Server) handleConsole(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/consoles/")
	id, tail, _ := strings.Cut(rest, "/")
	if tail != "stream" {
		writeErr(w, 404, "not_found", "not found")
		return
	}
	c := s.E.Console(id)
	if c == nil {
		writeErr(w, 404, "not_found", "console not found")
		return
	}
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	backlog, ch, cancel, done := c.Subscribe(since)
	defer cancel()
	f, ok := sseHeaders(w)
	if !ok {
		return
	}
	// 每批：定型行 lines + 实时尾部 live（伪终端里原地刷新的末尾几行，变了才带，带了就整体替换）。
	// 实时尾部与「此刻最新行号」在控制台的同一把锁下取得，这批只发不超过这个行号的定型行，
	// 更新的留到下一批（下一批会带上对应的新实时尾部），界面上同一行不会既是定型行又在实时尾部里。
	pending := backlog
	lastVer := int64(-1)
	sendBatch := func(final bool) {
		live, ver, upTo := c.Live()
	drain:
		for {
			select {
			case l := <-ch:
				pending = append(pending, l)
			default:
				break drain
			}
		}
		now := pending
		if !final {
			n := 0
			for n < len(pending) && pending[n].Seq <= upTo {
				n++
			}
			now = pending[:n]
			pending = append([]model.LogLine(nil), pending[n:]...)
		} else {
			pending = nil
		}
		withLive := ver != lastVer
		if len(now) == 0 && !withLive {
			return
		}
		for {
			n := min(len(now), 500)
			chunk := now[:n]
			if chunk == nil {
				chunk = []model.LogLine{} // 只有实时尾部的批次也发 "lines": []，老界面按数组解码
			}
			batch := map[string]any{"lines": chunk}
			if n == len(now) && withLive {
				if live == nil {
					live = []model.LogLine{}
				}
				batch["live"] = live
				lastVer = ver
			}
			b, _ := json.Marshal(batch)
			fmt.Fprintf(w, "data: %s\n\n", b)
			now = now[n:]
			if len(now) == 0 {
				break
			}
		}
		f.Flush()
	}
	sendBatch(false)
	flush := time.NewTicker(100 * time.Millisecond)
	defer flush.Stop()
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case l := <-ch:
			pending = append(pending, l)
		case <-flush.C:
			sendBatch(false)
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			f.Flush()
		case <-done:
			sendBatch(true)
			fmt.Fprint(w, "event: end\ndata: {}\n\n")
			f.Flush()
			return
		}
	}
}

// handleTerminal 推送终端输出：GET /api/v1/terminals/<id>/stream?since=<字节偏移>。
// 先发缓冲里 since 之后还留着的输出，再实时推送。每条 data: {"o":起始偏移,"d":base64 原始字节}；
// event: state 是终端状态（退出、重新启动）；event: closed 表示终端已关闭。连接断开后带上已收到的末尾偏移重连即可。
func (s *Server) handleTerminal(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/terminals/")
	id, tail, _ := strings.Cut(rest, "/")
	if tail != "stream" {
		writeErr(w, 404, "not_found", "not found")
		return
	}
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	// full=1：内存之前的部分从磁盘补（完整回放）
	backlog, start, info, ch, cancel, err := s.E.TerminalSubscribe(id, since, r.URL.Query().Get("full") == "1")
	if err != nil {
		writeErr(w, 404, "not_found", "terminal not found")
		return
	}
	defer cancel()
	f, ok := sseHeaders(w)
	if !ok {
		return
	}
	sendState := func(t model.Terminal) {
		b, _ := json.Marshal(t)
		fmt.Fprintf(w, "event: state\ndata: %s\n\n", b)
	}
	sendData := func(off int64, d []byte) {
		for len(d) > 0 {
			n := len(d)
			if n > 64<<10 {
				n = 64 << 10
			}
			fmt.Fprintf(w, "data: {\"o\":%d,\"d\":\"%s\"}\n\n", off, base64.StdEncoding.EncodeToString(d[:n]))
			off += int64(n)
			d = d[n:]
		}
	}
	sendState(info)
	sendData(start, backlog)
	f.Flush()
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			fmt.Fprint(w, ": ping\n\n")
			f.Flush()
		case c, ok := <-ch:
			if !ok {
				if !s.E.TerminalExists(id) {
					fmt.Fprint(w, "event: closed\ndata: {}\n\n")
					f.Flush()
				}
				return
			}
			// 把已经到的输出合并成一次发送，大量输出时少刷几次
			for {
				if c.Info != nil {
					sendState(*c.Info)
				} else {
					sendData(c.Off, c.Data)
				}
				select {
				case c, ok = <-ch:
					if ok {
						continue
					}
				default:
				}
				break
			}
			f.Flush()
			if !ok {
				if !s.E.TerminalExists(id) {
					fmt.Fprint(w, "event: closed\ndata: {}\n\n")
					f.Flush()
				}
				return
			}
		}
	}
}

// handlePluginFile 提供插件目录下 icons/ web/ resources/ editor/ keymaps/ themes/ 的文件。
func (s *Server) handlePluginFile(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/api/v1/plugins/"), "/plugins/")
	id, rest, _ := strings.Cut(p, "/")
	rest = strings.TrimPrefix(rest, "files/")
	plug := s.E.Plugins.Get(id)
	if plug == nil {
		http.NotFound(w, r)
		return
	}
	clean := filepath.Clean("/" + rest)[1:]
	top := strings.Split(filepath.ToSlash(clean), "/")[0]
	if top != "icons" && top != "web" && top != "resources" && top != "editor" && top != "keymaps" && top != "themes" {
		http.NotFound(w, r)
		return
	}
	full := filepath.Join(plug.Dir, clean)
	if !strings.HasPrefix(full, plug.Dir+string(filepath.Separator)) {
		http.NotFound(w, r)
		return
	}
	if strings.HasSuffix(full, ".svg") {
		w.Header().Set("Content-Type", "image/svg+xml")
	}
	// 插件升级后文件会变：每次都向内核确认（本机请求，未变时只回 304）
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, full)
}

func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		body, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		out := s.MCP.Handle(r.Context(), body)
		if out == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(out)
	case http.MethodDelete:
		w.WriteHeader(200)
	default:
		w.Header().Set("Allow", "POST, DELETE")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleEditor 提供编辑器网页（静态文件，目录见 Server.EditorDir）。
func (s *Server) handleEditor(w http.ResponseWriter, r *http.Request) {
	if s.EditorDir == "" {
		http.NotFound(w, r)
		return
	}
	rel := filepath.Clean("/" + strings.TrimPrefix(r.URL.Path, "/editor/"))[1:]
	if rel == "" {
		rel = "index.html"
	}
	full := filepath.Join(s.EditorDir, rel)
	if !strings.HasPrefix(full, filepath.Clean(s.EditorDir)+string(filepath.Separator)) {
		http.NotFound(w, r)
		return
	}
	if strings.HasSuffix(rel, ".html") {
		w.Header().Set("Cache-Control", "no-cache")
	} else {
		w.Header().Set("Cache-Control", "max-age=86400")
	}
	http.ServeFile(w, r, full)
}
