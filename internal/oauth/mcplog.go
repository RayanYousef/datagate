package oauth

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/RayanYousef/datagate/internal/clients"
)

// peekLimit is how much of a request body is read to find its JSON-RPC
// method for the log. Bigger bodies (like a write_file call) are passed on
// untouched and logged without a method.
const peekLimit = 64 << 10

// serveSignedIn passes a request that carried a valid access token to the
// MCP handler, then logs one line about it: what was asked, what was
// answered and, for an error, why. It never logs the token, the client key,
// a session ID or the contents of a call.
func (s *Server) serveSignedIn(w http.ResponseWriter, orig, r *http.Request, c clients.Client, next http.Handler) {
	rpc := peekRPC(r)
	rec := &mcpRecorder{ResponseWriter: w}
	start := time.Now()
	next.ServeHTTP(rec, r)
	if s.logf == nil {
		return
	}
	status := rec.status
	if status == 0 {
		status = http.StatusOK
	}
	parts := []string{"oauth:", orig.Method, orig.Host + orig.URL.Path, "->", strconv.Itoa(status)}
	add := func(k, v string) {
		if v == "" {
			return
		}
		if len(v) > 160 {
			v = v[:160] + "…"
		}
		parts = append(parts, k+"="+strconv.Quote(v))
	}
	parts = append(parts, "key="+labelOf(c))
	add("rpc", rpc)
	add("content_type", orig.Header.Get("Content-Type"))
	add("accept", orig.Header.Get("Accept"))
	add("protocol", orig.Header.Get("Mcp-Protocol-Version"))
	session := "no"
	if orig.Header.Get("Mcp-Session-Id") != "" {
		session = "yes"
	}
	parts = append(parts, "session="+session)
	add("answer_type", rec.Header().Get("Content-Type"))
	if status >= 400 {
		add("reason", strings.Join(strings.Fields(rec.errBody.String()), " "))
	}
	add("ua", orig.UserAgent())
	parts = append(parts, "ms="+strconv.FormatInt(time.Since(start).Milliseconds(), 10))
	s.logf("%s", strings.Join(parts, " "))
}

// peekRPC reads the start of a JSON-RPC request to name its method (or
// methods, for a batch), and puts the body back as it was.
func peekRPC(r *http.Request) string {
	if r.Body == nil || r.Body == http.NoBody || r.Method != http.MethodPost {
		return ""
	}
	buf, err := io.ReadAll(io.LimitReader(r.Body, peekLimit+1))
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(buf), r.Body), r.Body}
	if err != nil || len(buf) > peekLimit {
		return ""
	}
	type msg struct {
		Method string          `json:"method"`
		ID     json.RawMessage `json:"id"`
	}
	name := func(m msg) string {
		if m.Method == "" {
			return "(answer)"
		}
		return m.Method
	}
	var one msg
	if json.Unmarshal(buf, &one) == nil {
		return name(one)
	}
	var many []msg
	if json.Unmarshal(buf, &many) == nil {
		names := make([]string, 0, len(many))
		for _, m := range many {
			names = append(names, name(m))
		}
		return "batch:" + strings.Join(names, ",")
	}
	return "(not JSON)"
}

// mcpRecorder notes the status of an MCP answer and the start of an error
// body. It passes Flush and Hijack on, so streamed answers still work.
type mcpRecorder struct {
	http.ResponseWriter
	status  int
	errBody bytes.Buffer
}

func (m *mcpRecorder) WriteHeader(code int) {
	if m.status == 0 {
		m.status = code
	}
	m.ResponseWriter.WriteHeader(code)
}

func (m *mcpRecorder) Write(b []byte) (int, error) {
	if m.status == 0 {
		m.status = http.StatusOK
	}
	if m.status >= 400 && m.errBody.Len() < 300 {
		room := 300 - m.errBody.Len()
		if len(b) < room {
			room = len(b)
		}
		m.errBody.Write(b[:room])
	}
	return m.ResponseWriter.Write(b)
}

func (m *mcpRecorder) Flush() {
	if f, ok := m.ResponseWriter.(http.Flusher); ok {
		if m.status == 0 {
			m.status = http.StatusOK
		}
		f.Flush()
	}
}

func (m *mcpRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := m.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, http.ErrNotSupported
}

func (m *mcpRecorder) Unwrap() http.ResponseWriter { return m.ResponseWriter }

// SetLogger changes where request log lines go (log.Printf by default).
// nil turns the request log off.
func (s *Server) SetLogger(logf func(format string, args ...any)) { s.logf = logf }
