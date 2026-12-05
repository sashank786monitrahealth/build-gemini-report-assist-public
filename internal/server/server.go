// Package server exposes the single-origin web application, its API and the call socket.
package server

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"

	"upbeat-report-assist/internal/budget"
	"upbeat-report-assist/internal/call"
	"upbeat-report-assist/internal/checker"
	"upbeat-report-assist/internal/config"
	"upbeat-report-assist/internal/evidence"
	"upbeat-report-assist/internal/records"
	"upbeat-report-assist/internal/safety"
	"upbeat-report-assist/internal/speech"
	"upbeat-report-assist/internal/store"
	"upbeat-report-assist/internal/voice"
)

// speaker turns the application's own sentences into audio.
type speaker interface {
	Cached(text string) ([]byte, bool)
	Fetch(ctx context.Context, text string) ([]byte, error)
}

type Server struct {
	cfg     config.Config
	repo    *evidence.Repo
	rec     *records.Service
	ledger  *budget.Ledger
	checker *checker.Checker
	live    *voice.Live
	tts     speaker // nil: the browser voice reads the app's own messages
	web     fs.FS
	secret  []byte

	mu     sync.Mutex
	active map[*callSession]bool
	starts int
	logins []time.Time
}

func New(ctx context.Context, cfg config.Config, repo *evidence.Repo, st store.Store, web fs.FS) (*Server, error) {
	rec, err := records.Open(ctx, st, repo)
	if err != nil {
		return nil, err
	}
	ch, err := checker.New(ctx, cfg)
	if err != nil {
		return nil, err
	}
	s := &Server{cfg: cfg, repo: repo, rec: rec, ledger: budget.NewLedger(st, cfg), checker: ch, web: web, active: map[*callSession]bool{}}
	if cfg.Mode == "live" {
		if s.live, err = voice.New(ctx, cfg); err != nil {
			return nil, err
		}
	}
	s.secret = []byte(cfg.SessionSecret)
	if len(s.secret) == 0 {
		s.secret = make([]byte, 32)
		if _, err := rand.Read(s.secret); err != nil {
			return nil, err
		}
	}
	sp, err := speech.New(ctx, cfg, st, s.ledger.Add)
	if err != nil {
		return nil, err
	}
	if sp != nil {
		s.tts = sp
		go sp.Prepare(ctx, safety.FixedSentences())
	}
	return s, nil
}

const cookie = "ura_session"

func (s *Server) sign(role string, expiry int64) string {
	body := role + "." + strconv.FormatInt(expiry, 10)
	m := hmac.New(sha256.New, s.secret)
	m.Write([]byte(body))
	return body + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (s *Server) role(r *http.Request) string {
	c, err := r.Cookie(cookie)
	if err != nil {
		return ""
	}
	p := strings.Split(c.Value, ".")
	if len(p) != 3 {
		return ""
	}
	exp, err := strconv.ParseInt(p[1], 10, 64)
	if err != nil || time.Now().Unix() > exp || !hmac.Equal([]byte(s.sign(p[0], exp)), []byte(c.Value)) {
		return ""
	}
	return p[0]
}

func (s *Server) require(roles ...string) gin.HandlerFunc {
	return func(g *gin.Context) {
		got := s.role(g.Request)
		for _, r := range roles {
			if got == r {
				return
			}
		}
		g.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "enter the access code"})
	}
}

func same(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func (s *Server) login(g *gin.Context) {
	s.mu.Lock()
	now := time.Now()
	keep := s.logins[:0]
	for _, t := range s.logins {
		if now.Sub(t) < time.Minute {
			keep = append(keep, t)
		}
	}
	s.logins = keep
	limited := len(keep) >= 20
	s.mu.Unlock()
	if limited {
		g.JSON(http.StatusTooManyRequests, gin.H{"error": "too many attempts, wait a minute"})
		return
	}
	var in struct{ Code string }
	if g.ContentType() != "application/json" || g.ShouldBindJSON(&in) != nil {
		g.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	role := ""
	if same(in.Code, s.cfg.StaffCode) || (s.cfg.JudgeCode != "" && same(in.Code, s.cfg.JudgeCode)) {
		role = "staff"
	} else if same(in.Code, s.cfg.AccessCode) {
		role = "caller"
	}
	if role == "" {
		s.mu.Lock()
		s.logins = append(s.logins, now)
		s.mu.Unlock()
		g.JSON(http.StatusUnauthorized, gin.H{"error": "that code is not correct"})
		return
	}
	secure := g.Request.TLS != nil || g.GetHeader("X-Forwarded-Proto") == "https"
	http.SetCookie(g.Writer, &http.Cookie{Name: cookie, Value: s.sign(role, now.Add(8*time.Hour).Unix()), Path: "/", HttpOnly: true, Secure: secure, SameSite: http.SameSiteStrictMode, MaxAge: 8 * 3600})
	g.JSON(http.StatusOK, gin.H{"role": role})
}

func (s *Server) me(g *gin.Context) {
	g.JSON(http.StatusOK, gin.H{"role": s.role(g.Request), "mode": s.cfg.Mode, "voiceMode": s.cfg.VoiceMode, "silenceSeconds": int(s.cfg.SilenceEnd.Seconds())})
}

func (s *Server) Handler() http.Handler {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(gin.Recovery(), func(g *gin.Context) {
		h := g.Writer.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self' ws: wss:; media-src 'self' blob:; worker-src 'self' blob:; frame-ancestors 'none'")
		if strings.HasPrefix(g.Request.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
		g.Request.Body = http.MaxBytesReader(g.Writer, g.Request.Body, 16<<10)
	})
	_ = r.SetTrustedProxies(nil)

	r.GET("/health", func(g *gin.Context) { g.JSON(http.StatusOK, gin.H{"status": "ok"}) })
	r.GET("/api/health", func(g *gin.Context) { g.JSON(http.StatusOK, gin.H{"ok": true, "mode": s.cfg.Mode}) })
	r.POST("/api/login", s.login)
	r.POST("/api/logout", func(g *gin.Context) {
		http.SetCookie(g.Writer, &http.Cookie{Name: cookie, Path: "/", MaxAge: -1})
		g.Status(http.StatusNoContent)
	})
	r.GET("/api/me", s.me)

	caller := r.Group("/", s.require("caller", "staff"))
	caller.GET("/api/sessions", s.sessions)
	caller.GET("/ws/call", s.callSocket)

	staff := r.Group("/api/staff", s.require("staff"))
	staff.GET("/state", s.state)
	staff.POST("/drafts/:id/approve", s.approve)
	staff.POST("/drafts/:id/dismiss", s.dismiss)
	staff.GET("/transcript/:call", s.transcript)
	staff.GET("/strip/:rental/:template/:episode", func(g *gin.Context) {
		b, err := s.repo.Strip(g.Request.Context(), g.Param("rental"), g.Param("template"), g.Param("episode"))
		s.file(g, "image/png", b, err)
	})
	staff.GET("/report/:rental/:template", func(g *gin.Context) {
		b, err := s.repo.Report(g.Request.Context(), g.Param("rental"), g.Param("template"))
		s.file(g, "application/pdf", b, err)
	})

	r.NoRoute(s.static)
	return r
}

func (s *Server) static(g *gin.Context) {
	p := g.Request.URL.Path
	if g.Request.Method != http.MethodGet || strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/ws/") {
		g.JSON(http.StatusNotFound, gin.H{"error": "not found"})
		return
	}
	name := strings.TrimPrefix(path.Clean(p), "/")
	if name != "" {
		if st, err := fs.Stat(s.web, name); err == nil && !st.IsDir() {
			http.ServeFileFS(g.Writer, g.Request, s.web, name)
			return
		}
	}
	b, err := fs.ReadFile(s.web, "index.html") // Vue page addresses
	if err != nil {
		g.String(http.StatusNotFound, "the web interface has not been built")
		return
	}
	g.Data(http.StatusOK, "text/html; charset=utf-8", b)
}

func (s *Server) file(g *gin.Context, ct string, b []byte, err error) {
	if errors.Is(err, evidence.ErrNotFound) {
		g.JSON(http.StatusNotFound, gin.H{"error": "this evidence is not available for this session"})
		return
	}
	if err != nil {
		log.Printf("evidence: %v", err)
		g.JSON(http.StatusBadGateway, gin.H{"error": "the evidence could not be loaded"})
		return
	}
	g.Data(http.StatusOK, ct, b)
}

func (s *Server) sessions(g *gin.Context) {
	list, err := s.repo.Sessions(g.Request.Context())
	if err != nil {
		log.Printf("sessions: %v", err)
		g.JSON(http.StatusBadGateway, gin.H{"error": "sessions could not be loaded"})
		return
	}
	type diaryLine struct {
		Time  string `json:"time"`
		Words string `json:"words"`
	}
	type view struct {
		evidence.Session
		Diary []diaryLine `json:"diary"`
	}
	out := []view{}
	for _, x := range list {
		v := view{Session: x, Diary: []diaryLine{}}
		entries, err := s.repo.Entries(g.Request.Context(), x.RentalID, x.TemplateID)
		if err != nil {
			log.Printf("diary: %v", err)
		}
		for _, e := range entries {
			v.Diary = append(v.Diary, diaryLine{e.LocalTime, e.Words})
		}
		out = append(out, v)
	}
	g.JSON(http.StatusOK, gin.H{"sessions": out})
}

func (s *Server) calls() []*callSession {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*callSession
	for c := range s.active {
		out = append(out, c)
	}
	return out
}

func (s *Server) state(g *gin.Context) {
	active := []records.Call{}
	for _, c := range s.calls() {
		c.mu.Lock()
		if !c.ended {
			rec, _ := c.snapshot()
			active = append(active, rec)
		}
		c.mu.Unlock()
	}
	spend, err := s.ledger.Status(g.Request.Context())
	spendError := ""
	if err != nil {
		log.Printf("spend: %v", err)
		spendError = "spend cannot be read; new calls are refused"
	}
	drafts := []records.Draft{}
	for _, d := range s.rec.Drafts() {
		// Drafts stay out of the inbox while their call is still in progress.
		if d.Status != records.StatusHeld {
			drafts = append(drafts, d)
		}
	}
	calls := s.rec.Calls()
	if len(calls) > 50 {
		calls = calls[:50]
	}
	g.JSON(http.StatusOK, gin.H{"mode": s.cfg.Mode, "active": active, "drafts": drafts, "queue": s.rec.Queue(), "calls": calls,
		"spend": spend, "spendError": spendError, "guidance": s.checker.Guidance(), "glossary": gin.H{"version": s.repo.Glossary.Version, "status": s.repo.Glossary.Status},
		"models": gin.H{"live": s.cfg.LiveModel, "checker": s.cfg.CheckerModel}})
}

func (s *Server) approve(g *gin.Context) {
	var a records.Approval
	if g.ContentType() != "application/json" || json.NewDecoder(g.Request.Body).Decode(&a) != nil {
		g.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	r, err := s.rec.Approve(ctx, g.Param("id"), a)
	if err != nil {
		code := http.StatusBadRequest
		switch {
		case errors.Is(err, records.ErrNotFound):
			code = http.StatusNotFound
		case errors.Is(err, records.ErrStale), errors.Is(err, records.ErrNotPending), errors.Is(err, records.ErrUnresolved):
			code = http.StatusConflict
		case errors.Is(err, records.ErrWrite):
			code = http.StatusServiceUnavailable
			log.Printf("approve: %v", err)
			err = records.ErrWrite
		}
		g.JSON(code, gin.H{"error": err.Error()})
		return
	}
	g.JSON(http.StatusOK, r)
}

func (s *Server) dismiss(g *gin.Context) {
	if err := s.rec.Dismiss(g.Request.Context(), g.Param("id")); err != nil {
		g.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	g.Status(http.StatusNoContent)
}

func (s *Server) transcript(g *gin.Context) {
	for _, c := range s.rec.Calls() {
		if c.CallID == g.Param("call") {
			b, err := s.rec.Transcript(g.Request.Context(), c)
			if err != nil {
				g.JSON(http.StatusNotFound, gin.H{"error": "transcript not available"})
				return
			}
			g.Data(http.StatusOK, "application/x-ndjson; charset=utf-8", b)
			return
		}
	}
	g.JSON(http.StatusNotFound, gin.H{"error": "call not found"})
}

var upgrader = websocket.Upgrader{ReadBufferSize: 8192, WriteBufferSize: 8192} // default origin check: same host only

func (s *Server) callSocket(g *gin.Context) {
	ws, err := upgrader.Upgrade(g.Writer, g.Request, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	ws.SetReadLimit(64 << 10)

	out := make(chan msg, 256)
	writerDone := make(chan struct{})
	quit := make(chan struct{})
	write := func(m msg) bool {
		_ = ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if err := ws.WriteJSON(m); err != nil {
			ws.Close()
			return false
		}
		return true
	}
	go func() { // the only writer on this connection
		defer close(writerDone)
		for {
			select {
			case m := <-out:
				if !write(m) {
					return
				}
				if m["type"] == "ended" || m["type"] == "refused" {
					_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
					time.AfterFunc(3*time.Second, func() { ws.Close() })
					return
				}
			case <-quit:
				return
			}
		}
	}()
	defer func() { close(quit); <-writerDone }()
	send := func(m msg) {
		select {
		case out <- m:
		default:
			ws.Close()
		}
	}

	var start struct{ Type, RentalID, TemplateID, Lang string }
	_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	if err := ws.ReadJSON(&start); err != nil || start.Type != "start" {
		return
	}
	c, err := s.startCall(g.Request.Context(), start.RentalID, start.TemplateID, start.Lang, send)
	if err != nil {
		send(msg{"type": "refused", "message": err.Error()})
		<-writerDone
		return
	}
	go func() {
		t := time.NewTicker(250 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				c.tick()
			case <-c.done:
				return
			}
		}
	}()
	_ = ws.SetReadDeadline(time.Now().Add(s.cfg.CallMax + 30*time.Second))
	window, bytes := time.Now(), 0
	for {
		kind, data, err := ws.ReadMessage()
		if err != nil {
			break
		}
		if kind == websocket.BinaryMessage {
			if time.Since(window) > time.Second {
				window, bytes = time.Now(), 0
			}
			// 16 kHz 16-bit mono is 32 kB/s. Anything far above that is dropped.
			if bytes += len(data); bytes <= 96<<10 && len(data)%2 == 0 {
				c.audio(data)
			}
			continue
		}
		var in struct{ Type, Text, ID string }
		if json.Unmarshal(data, &in) != nil {
			continue
		}
		switch in.Type {
		case "text":
			c.typed(in.Text)
		case "typing":
			c.activity()
		case "playback_done":
			c.played(in.ID)
		case "human":
			c.askHuman()
		case "hangup":
			c.end("ended by caller", "")
		}
	}
	c.end("connection closed", "")
	<-c.done
}

func (c *callSession) audio(pcm []byte) {
	c.mu.Lock()
	live, ended := c.live, c.ended || c.endAfter != ""
	c.mu.Unlock()
	if live != nil && !ended {
		c.meter.AudioIn(len(pcm))
		live.Audio(pcm)
	}
}

func (c *callSession) activity() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lastActivity, c.prompted = time.Now(), false
}

func (c *callSession) played(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.outstanding[id]; ok {
		delete(c.outstanding, id)
		c.lastActivity = time.Now()
	}
}

func (c *callSession) askHuman() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.ended && c.endAfter == "" {
		c.apply(c.engine.HumanButton(c.ctx()), false)
	}
}

func (s *Server) startCall(reqCtx context.Context, rental, template, lang string, send func(msg)) (*callSession, error) {
	if _, err := s.repo.Entries(reqCtx, rental, template); err != nil {
		log.Printf("start: %v", err)
		return nil, errors.New("that session is not available")
	}
	s.mu.Lock()
	if len(s.active)+s.starts >= s.cfg.MaxConcurrent {
		s.mu.Unlock()
		return nil, errors.New("another demo call is in progress, please try again shortly")
	}
	s.starts++
	s.mu.Unlock()
	defer func() { s.mu.Lock(); s.starts--; s.mu.Unlock() }()

	now := time.Now()
	c := &callSession{s: s, send: send, meter: budget.NewMeter(s.cfg), outstanding: map[string]time.Time{}, lastActivity: now, lastFlush: now, done: make(chan struct{}),
		rec: records.Call{CallID: records.NewID("CALL"), RentalID: rental, TemplateID: template, Mode: s.cfg.Mode, Start: now.In(evidence.IST), Languages: []string{}, RequestIDs: []string{}}}
	grant, err := s.ledger.Reserve(reqCtx, c.rec.CallID)
	if errors.Is(err, budget.ErrExhausted) {
		return nil, err
	}
	if err != nil {
		log.Printf("reserve: %v", err)
		return nil, errors.New("spending cannot be checked, so no new call can start")
	}
	c.grant = grant
	c.engine = call.New(s.repo, s.rec, &c.rec)
	if lang == "te" {
		c.engine.Lang = "te"
	}
	if err := s.rec.SaveCall(reqCtx, c.rec, nil); err != nil {
		log.Printf("start record: %v", err)
		_ = s.ledger.Settle(context.Background(), c.rec.CallID, 0)
		return nil, errors.New("the call record cannot be written, so no new call can start")
	}
	if s.live != nil {
		// The connection must outlive this HTTP handler's request context.
		conn, err := s.live.Connect(context.Background(), c.rec.CallID, c, c)
		if err != nil {
			log.Printf("live connect: %v", err)
			_ = s.ledger.Settle(context.Background(), c.rec.CallID, 0)
			c.rec.End, c.rec.EndReason = time.Now().In(evidence.IST), "voice connection failed"
			_ = s.rec.SaveCall(context.Background(), c.rec, nil)
			return nil, errors.New("live voice could not be started")
		}
		c.mu.Lock()
		c.live = conn
		c.mu.Unlock()
	}
	s.mu.Lock()
	s.active[c] = true
	s.mu.Unlock()

	c.mu.Lock()
	defer c.mu.Unlock()
	send(msg{"type": "started", "callId": c.rec.CallID, "mode": s.cfg.Mode})
	if say := c.speak(c.engine.Greeting().Say, true); say != "" {
		c.live.Text("SAY: " + say)
	}
	return c, nil
}

func (s *Server) remove(c *callSession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.active, c)
}

// Shutdown ends active calls so their records and drafts are written.
func (s *Server) Shutdown() {
	var wg sync.WaitGroup
	for _, c := range s.calls() {
		wg.Add(1)
		go func() { defer wg.Done(); c.end("server restarting", ""); <-c.done }()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(8 * time.Second):
	}
}
