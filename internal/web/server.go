package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/charadev96/sen2/internal/agent"
	"github.com/charadev96/sen2/internal/assets"
	"github.com/charadev96/sen2/internal/combat"
	"github.com/charadev96/sen2/internal/component"
	"github.com/charadev96/sen2/internal/config"
	"github.com/charadev96/sen2/internal/log"
	"github.com/charadev96/sen2/internal/registry"
	"github.com/charadev96/sen2/internal/save"
	"github.com/charadev96/sen2/sen"
)

type matchSession struct {
	mu     sync.Mutex
	loaded *save.Loaded
}

// Server serves the mobile-only HTMX 4 + Templ UI for sen2.
type Server struct {
	mu      sync.Mutex
	reg     *registry.Registry
	store   *save.Store
	agents  *agent.Client
	matches map[string]*matchSession
	mux     *http.ServeMux
}

// New creates a Server backed by reg, store, and agents.
func New(reg *registry.Registry, store *save.Store, agents *agent.Client) *Server {
	s := &Server{
		reg:     reg,
		store:   store,
		agents:  agents,
		matches: make(map[string]*matchSession),
		mux:     http.NewServeMux(),
	}
	s.routes()
	return s
}

// Run starts the HTTP server using all statically registered opponents and the
// LLM configuration from configPath. When lan is false and addr has no explicit
// host (e.g. ":8080"), the server binds to 127.0.0.1 only.
func Run(addr, savesDir, configPath string, lan bool) error {
	if addr == "" {
		addr = ":8080"
	}
	if savesDir == "" {
		savesDir = "data/saves"
	}
	if configPath == "" {
		configPath = "data/config.yaml"
	}

	cfg, err := config.Load(configPath)
	if err != nil {
		return err
	}

	reg := registry.FromRegistered()
	store := save.NewStore(savesDir, reg)
	agents := agent.New(cfg)
	srv := New(reg, store, agents)

	listenAddr := resolveListenAddr(addr, lan)
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return err
	}

	host, port, _ := net.SplitHostPort(ln.Addr().String())
	ip := net.ParseIP(host)
	if ids := reg.IDs(); len(ids) == 0 {
		log.Warnf("server: no opponents registered")
	} else {
		log.Infof("server: opponents %v", ids)
	}
	if cfg.ResolveAPIKey() == "" {
		log.Warnf("server: missing OpenRouter API key (set llm.api_key or OPENROUTER_API_KEY)")
	}
	if cfg.Narrator.Enabled {
		log.Infof("server: actor %q, narrator %q", cfg.Actor.Model, cfg.Narrator.Model)
	} else {
		log.Infof("server: actor %q, narrator disabled", cfg.Actor.Model)
	}
	if ip == nil || ip.IsUnspecified() || ip.IsLoopback() {
		log.Infof("server: local http://localhost:%s", port)
	}
	if ip != nil && ip.IsUnspecified() {
		for _, lanIP := range lanIPs() {
			log.Infof("server: lan   http://%s:%s", lanIP, port)
		}
	} else if ip != nil && !ip.IsLoopback() {
		log.Infof("server: lan   http://%s", net.JoinHostPort(host, port))
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	lastCfg := cfg
	go func() {
		err := config.Watch(ctx, configPath, func(next config.Config) {
			if config.RuntimeEqual(lastCfg, next) {
				return
			}
			lastCfg = next
			agents.UpdateConfig(next)
			if next.ResolveAPIKey() == "" {
				log.Warnf("server: missing OpenRouter API key (set llm.api_key or OPENROUTER_API_KEY)")
			}
			if next.Narrator.Enabled {
				log.Infof("server: config reloaded (actor %q, narrator %q)", next.Actor.Model, next.Narrator.Model)
			} else {
				log.Infof("server: config reloaded (actor %q, narrator disabled)", next.Actor.Model)
			}
		}, func(werr error) {
			log.Errorf("server: config reload failed: %v", werr)
		})
		if err != nil {
			log.Warnf("server: config watcher unavailable: %v", err)
		}
	}()

	httpServer := &http.Server{Handler: srv}
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if serr := httpServer.Shutdown(shutCtx); serr != nil {
			log.Warnf("server: shutdown: %v", serr)
		}
	}()

	err = httpServer.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func resolveListenAddr(addr string, lan bool) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if host == "" && !lan {
		return net.JoinHostPort("127.0.0.1", port)
	}
	return addr
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
	s.mux.ServeHTTP(sw, r)

	dur := formatDuration(time.Since(start))
	switch {
	case sw.status >= 500:
		log.Errorf("http: %s %s %d %s", r.Method, r.URL.Path, sw.status, dur)
	case sw.status >= 400:
		log.Warnf("http: %s %s %d %s", r.Method, r.URL.Path, sw.status, dur)
	case !isStaticPath(r.URL.Path):
		log.Infof("http: %s %s %d %s", r.Method, r.URL.Path, sw.status, dur)
	}
}

func (s *Server) routes() {
	s.mux.Handle("GET /assets/main.css", component.StylesHandler())
	s.mux.Handle("GET /assets/", assets.Handler())
	s.mux.HandleFunc("GET /opponents/{id}/portrait/{path...}", s.handlePortrait)

	s.mux.HandleFunc("GET /{$}", s.handleMatchList)
	s.mux.HandleFunc("GET /new", s.handleNewMatchPage)
	s.mux.HandleFunc("POST /matches", s.handleCreateMatch)

	s.mux.HandleFunc("GET /matches/{id}", s.handleMatchPage)
	s.mux.HandleFunc("DELETE /matches/{id}", s.handleDeleteMatch)
	s.mux.HandleFunc("GET /matches/{id}/actions", s.handleActions)
	s.mux.HandleFunc("GET /matches/{id}/actions/{action}", s.handleActionTargets)
	s.mux.HandleFunc("POST /matches/{id}/turn", s.handleTurn)

	s.mux.HandleFunc("POST /matches/{id}/pending/retry", s.handlePendingRetry)
	s.mux.HandleFunc("POST /matches/{id}/pending/skip", s.handlePendingSkip)
	s.mux.HandleFunc("POST /matches/{id}/pending/revert", s.handlePendingRevert)

	s.mux.HandleFunc("POST /matches/{id}/opening/generate", s.handleOpeningGenerate)
	s.mux.HandleFunc("POST /matches/{id}/opening/rewrite", s.handleOpeningRewrite)
	s.mux.HandleFunc("POST /matches/{id}/turns/{turn}/rewrite", s.handleTurnRewrite)
	s.mux.HandleFunc("POST /matches/{id}/turns/{turn}/revert", s.handleTurnRevert)
}

func (s *Server) handlePortrait(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	rel := path.Clean(strings.TrimPrefix(r.PathValue("path"), "/"))
	if !fs.ValidPath(rel) || rel == "." {
		http.NotFound(w, r)
		return
	}

	fsys, ok := s.reg.AssetFS(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=86400")
	http.ServeFileFS(w, r, fsys, rel)
}

func (s *Server) handleMatchList(w http.ResponseWriter, r *http.Request) {
	listed, err := s.store.List()
	if err != nil {
		log.Errorf("server: list matches: %v", err)
		http.Error(w, "failed to list matches", http.StatusInternalServerError)
		return
	}

	cards := make([]component.MatchCardView, len(listed.Matches))
	for i, sm := range listed.Matches {
		cards[i] = component.MatchCardView{
			ID:          sm.ID,
			PlayerName:  sm.PlayerName,
			FoeName:     sm.FoeName,
			FoePortrait: portraitURL(sm.FoeID, sm.FoePortrait),
			Turn:        sm.Turn,
			Outcome:     sm.Outcome,
			Date:        sm.Date,
			HasPending:  sm.HasPending,
		}
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = component.MatchListPage(component.MatchListData{
		Matches:        cards,
		SkippedSaves:   listed.SkippedSaves,
		MissingPlugins: listed.MissingPlugins,
	}).Render(r.Context(), w)
}

func (s *Server) handleNewMatchPage(w http.ResponseWriter, r *http.Request) {
	data := component.NewMatchData{
		Opponents: s.buildOpponentOptions(),
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = component.NewMatchPage(data).Render(r.Context(), w)
}

func (s *Server) handleCreateMatch(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}

	playerID := strings.TrimSpace(r.FormValue("player"))
	foeID := strings.TrimSpace(r.FormValue("foe"))

	lm, err := s.store.Create(playerID, foeID)
	if err != nil {
		data := component.NewMatchData{
			Opponents: s.buildOpponentOptions(),
			Error:     err.Error(),
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_ = component.NewMatchPage(data).Render(r.Context(), w)
		return
	}

	s.mu.Lock()
	s.matches[lm.ID] = &matchSession{loaded: lm}
	s.mu.Unlock()

	log.Infof("server: match %s created (%s vs %s)", lm.ID, playerID, foeID)
	http.Redirect(w, r, "/matches/"+lm.ID, http.StatusSeeOther)
}

func (s *Server) handleDeleteMatch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	s.mu.Lock()
	err := s.store.Delete(id)
	if err == nil {
		delete(s.matches, id)
	}
	s.mu.Unlock()

	if err != nil {
		http.NotFound(w, r)
		return
	}

	log.Infof("server: match %s deleted", id)

	remaining := 0
	showEmpty := true
	if listed, lerr := s.store.List(); lerr == nil {
		remaining = len(listed.Matches)
		showEmpty = remaining == 0 && listed.SkippedSaves == 0
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = component.MatchDeleted(id, remaining, showEmpty).Render(r.Context(), w)
}

func (s *Server) handleMatchPage(w http.ResponseWriter, r *http.Request) {
	sess, err := s.getSession(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}

	sess.mu.Lock()
	data := s.buildPageData(sess.loaded)
	sess.mu.Unlock()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = component.Page(data).Render(r.Context(), w)
}

func (s *Server) handleActions(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sess, err := s.getSession(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	sess.mu.Lock()
	actions := buildActions(sess.loaded.Match)
	disabled := sess.loaded.Match.Outcome != combat.OutcomeOngoing || sess.loaded.Pending != nil
	sess.mu.Unlock()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = component.ActionList(id, actions, disabled).Render(r.Context(), w)
}

func (s *Server) handleActionTargets(w http.ResponseWriter, r *http.Request) {
	matchID := r.PathValue("id")
	actionID := r.PathValue("action")

	sess, err := s.getSession(matchID)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	sess.mu.Lock()
	data, ok := buildTargetPicker(matchID, sess.loaded.Match, actionID, "")
	sess.mu.Unlock()

	if !ok {
		http.NotFound(w, r)
		return
	}

	trigger, _ := json.Marshal(map[string]any{
		"sen2:focus-side": map[string]string{
			"target": "body",
			"side":   data.FocusSide,
		},
	})
	w.Header().Set("HX-Trigger", string(trigger))
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = component.TargetPicker(data).Render(r.Context(), w)
}

func (s *Server) handleTurn(w http.ResponseWriter, r *http.Request) {
	matchID := r.PathValue("id")
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}

	sess, err := s.getSession(matchID)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	choice := combat.Choice{
		Action:  r.FormValue("action"),
		Targets: r.Form["target"],
	}

	sess.mu.Lock()
	defer sess.mu.Unlock()

	lm := sess.loaded
	m := lm.Match

	if lm.Pending != nil {
		s.renderTurnResult(w, r, lm)
		return
	}

	if err := m.ValidateChoice(combat.SidePlayer, choice); err != nil {
		picker, found := buildTargetPicker(matchID, m, choice.Action, err.Error())
		actions := buildActions(m)
		disabled := m.Outcome != combat.OutcomeOngoing

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if found && picker.Action.Target.NeedsChoice() {
			_ = component.TargetPicker(picker).Render(r.Context(), w)
			return
		}
		_ = component.ActionList(matchID, actions, disabled).Render(r.Context(), w)
		return
	}

	s.executeTurnLocked(r.Context(), lm, choice)
	s.renderTurnResult(w, r, lm)
}

func (s *Server) handlePendingRetry(w http.ResponseWriter, r *http.Request) {
	sess, err := s.getSession(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}

	sess.mu.Lock()
	defer sess.mu.Unlock()

	lm := sess.loaded
	p := lm.Pending
	if p == nil {
		s.renderAppShell(w, r, lm)
		return
	}

	switch p.Kind {
	case save.FailureActor:
		if p.PlayerChoice == nil {
			lm.Pending = nil
			_ = s.store.Save(lm)
		} else {
			choice := *p.PlayerChoice
			lm.Pending = nil
			s.executeTurnLocked(r.Context(), lm, choice)
		}

	case save.FailureNarrator:
		text, nerr := s.agents.NarrateTurn(r.Context(), lm.Match, lm.PlayerID, lm.FoeID, lm.Opening, lm.OpeningPrompt, p.Turn, nil, nil)
		if nerr != nil {
			log.Errorf("server: match %s retry narrator turn %d failed: %v", lm.ID, p.Turn, nerr)
			p.Error = nerr.Error()
		} else {
			if p.Turn >= 1 && p.Turn <= len(lm.Match.History) {
				lm.Match.History[p.Turn-1].Narration = text
			}
			lm.Pending = nil
		}
		if serr := s.store.Save(lm); serr != nil {
			log.Errorf("server: save retry narrator %q: %v", lm.ID, serr)
		}

	case save.FailureOpening:
		text, oerr := s.agents.NarrateOpening(r.Context(), lm.Match, lm.PlayerID, lm.FoeID, lm.OpeningPrompt)
		if oerr != nil {
			log.Errorf("server: match %s retry opening failed: %v", lm.ID, oerr)
			p.Error = oerr.Error()
		} else {
			lm.Opening = text
			lm.Pending = nil
		}
		if serr := s.store.Save(lm); serr != nil {
			log.Errorf("server: save retry opening %q: %v", lm.ID, serr)
		}

	case save.FailureRewrite:
		s.runSequentialRewriteLocked(r.Context(), lm, p.Turn, p.RewriteFrom, p.BackupOpening, p.BackupNarrations)
	}

	s.renderAppShell(w, r, lm)
}

func (s *Server) handlePendingSkip(w http.ResponseWriter, r *http.Request) {
	sess, err := s.getSession(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}

	sess.mu.Lock()
	defer sess.mu.Unlock()

	lm := sess.loaded
	p := lm.Pending
	if p == nil {
		s.renderAppShell(w, r, lm)
		return
	}

	switch p.Kind {
	case save.FailureNarrator:
		lm.Pending = nil
		if serr := s.store.Save(lm); serr != nil {
			log.Errorf("server: save skip narrator %q: %v", lm.ID, serr)
		}

	case save.FailureOpening:
		lm.Opening = ""
		lm.Pending = nil
		if serr := s.store.Save(lm); serr != nil {
			log.Errorf("server: save skip opening %q: %v", lm.ID, serr)
		}

	case save.FailureRewrite:
		if p.Turn == 0 {
			lm.Opening = ""
		} else if p.Turn >= 1 && p.Turn <= len(lm.Match.History) {
			lm.Match.History[p.Turn-1].Narration = ""
		}
		nextTurn := p.Turn + 1
		if nextTurn > len(lm.Match.History) {
			lm.Pending = nil
			if serr := s.store.Save(lm); serr != nil {
				log.Errorf("server: save skip rewrite %q: %v", lm.ID, serr)
			}
		} else {
			s.runSequentialRewriteLocked(r.Context(), lm, nextTurn, p.RewriteFrom, p.BackupOpening, p.BackupNarrations)
		}
	}

	s.renderAppShell(w, r, lm)
}

func (s *Server) handlePendingRevert(w http.ResponseWriter, r *http.Request) {
	sess, err := s.getSession(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}

	sess.mu.Lock()
	defer sess.mu.Unlock()

	lm := sess.loaded
	p := lm.Pending
	if p == nil {
		s.renderAppShell(w, r, lm)
		return
	}

	switch p.Kind {
	case save.FailureActor:
		lm.Pending = nil
		if serr := s.store.Save(lm); serr != nil {
			log.Errorf("server: save revert actor %q: %v", lm.ID, serr)
		}

	case save.FailureNarrator:
		if rerr := s.store.RevertToTurn(lm, max(0, p.Turn-1)); rerr != nil {
			log.Errorf("server: revert narrator turn %q: %v", lm.ID, rerr)
			p.Error = "revert failed: " + rerr.Error()
			_ = s.store.Save(lm)
		}

	case save.FailureOpening:
		lm.Opening = ""
		lm.Pending = nil
		if serr := s.store.Save(lm); serr != nil {
			log.Errorf("server: save revert opening %q: %v", lm.ID, serr)
		}

	case save.FailureRewrite:
		if p.RewriteFrom == 0 {
			lm.Opening = p.BackupOpening
		}
		startTurn := max(1, p.RewriteFrom)
		for i, orig := range p.BackupNarrations {
			idx := startTurn - 1 + i
			if idx >= 0 && idx < len(lm.Match.History) {
				lm.Match.History[idx].Narration = orig
			}
		}
		lm.Pending = nil
		if serr := s.store.Save(lm); serr != nil {
			log.Errorf("server: save revert rewrite %q: %v", lm.ID, serr)
		}
	}

	s.renderAppShell(w, r, lm)
}

func (s *Server) handleOpeningGenerate(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}

	sess, err := s.getSession(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}

	sess.mu.Lock()
	defer sess.mu.Unlock()

	lm := sess.loaded
	if !s.agents.OpeningEnabled() || len(lm.Match.History) > 0 || lm.Pending != nil {
		s.renderAppShell(w, r, lm)
		return
	}

	lm.OpeningPrompt = strings.TrimSpace(r.FormValue("prompt"))

	text, oerr := s.agents.NarrateOpening(r.Context(), lm.Match, lm.PlayerID, lm.FoeID, lm.OpeningPrompt)
	if oerr != nil {
		log.Errorf("server: match %s opening failed: %v", lm.ID, oerr)
		lm.Pending = &save.PendingFailure{
			Kind:  save.FailureOpening,
			Error: oerr.Error(),
		}
	} else {
		lm.Opening = text
		lm.Pending = nil
	}
	if serr := s.store.Save(lm); serr != nil {
		log.Errorf("server: save opening %q: %v", lm.ID, serr)
	}
	s.renderAppShell(w, r, lm)
}

func (s *Server) handleOpeningRewrite(w http.ResponseWriter, r *http.Request) {
	sess, err := s.getSession(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}

	sess.mu.Lock()
	defer sess.mu.Unlock()

	lm := sess.loaded
	if !s.agents.NarratorEnabled() || lm.Pending != nil {
		s.renderAppShell(w, r, lm)
		return
	}

	backup := make([]string, len(lm.Match.History))
	for i, d := range lm.Match.History {
		backup[i] = d.Narration
	}
	s.runSequentialRewriteLocked(r.Context(), lm, 0, 0, lm.Opening, backup)
	s.renderAppShell(w, r, lm)
}

func (s *Server) handleTurnRewrite(w http.ResponseWriter, r *http.Request) {
	sess, err := s.getSession(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	turnNum, err := strconv.Atoi(r.PathValue("turn"))
	if err != nil {
		http.Error(w, "invalid turn", http.StatusBadRequest)
		return
	}

	sess.mu.Lock()
	defer sess.mu.Unlock()

	lm := sess.loaded
	if !s.agents.NarratorEnabled() || lm.Pending != nil || turnNum < 1 || turnNum > len(lm.Match.History) {
		s.renderAppShell(w, r, lm)
		return
	}

	backup := make([]string, len(lm.Match.History)-(turnNum-1))
	for i := turnNum - 1; i < len(lm.Match.History); i++ {
		backup[i-(turnNum-1)] = lm.Match.History[i].Narration
	}
	s.runSequentialRewriteLocked(r.Context(), lm, turnNum, turnNum, "", backup)
	s.renderAppShell(w, r, lm)
}

func (s *Server) handleTurnRevert(w http.ResponseWriter, r *http.Request) {
	sess, err := s.getSession(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	turnNum, err := strconv.Atoi(r.PathValue("turn"))
	if err != nil {
		http.Error(w, "invalid turn", http.StatusBadRequest)
		return
	}

	sess.mu.Lock()
	defer sess.mu.Unlock()

	lm := sess.loaded
	if rerr := s.store.RevertToTurn(lm, turnNum); rerr != nil {
		http.Error(w, rerr.Error(), http.StatusBadRequest)
		return
	}
	log.Infof("server: match %s reverted to turn %d", lm.ID, turnNum)
	s.renderAppShell(w, r, lm)
}

func (s *Server) executeTurnLocked(ctx context.Context, lm *save.Loaded, playerChoice combat.Choice) {
	m := lm.Match

	foeChoice, err := s.agents.ChooseAction(ctx, m)
	if err != nil {
		log.Errorf("server: match %s actor failed: %v", lm.ID, err)
		c := playerChoice
		lm.Pending = &save.PendingFailure{
			Kind:         save.FailureActor,
			PlayerChoice: &c,
			Error:        err.Error(),
		}
		if serr := s.store.Save(lm); serr != nil {
			log.Errorf("server: save actor failure %q: %v", lm.ID, serr)
		}
		return
	}

	if _, err := m.Step(playerChoice, foeChoice); err != nil {
		log.Errorf("server: match %s step failed: %v", lm.ID, err)
		c := playerChoice
		lm.Pending = &save.PendingFailure{
			Kind:         save.FailureActor,
			PlayerChoice: &c,
			Error:        err.Error(),
		}
		if serr := s.store.Save(lm); serr != nil {
			log.Errorf("server: save step failure %q: %v", lm.ID, serr)
		}
		return
	}

	if m.Outcome != combat.OutcomeOngoing {
		log.Infof("server: match %s finished on turn %d (%s)", lm.ID, m.Turn, m.Outcome)
	}

	if err := s.store.RecordTurnState(lm); err != nil {
		log.Errorf("server: record turn snapshot %q: %v", lm.ID, err)
	}
	if err := s.store.Save(lm); err != nil {
		log.Errorf("server: save turn %q: %v", lm.ID, err)
	}

	if !s.agents.NarratorEnabled() {
		return
	}

	text, nerr := s.agents.NarrateTurn(ctx, m, lm.PlayerID, lm.FoeID, lm.Opening, lm.OpeningPrompt, m.Turn, nil, nil)
	if nerr != nil {
		log.Errorf("server: match %s narrator turn %d failed: %v", lm.ID, m.Turn, nerr)
		lm.Pending = &save.PendingFailure{
			Kind:  save.FailureNarrator,
			Turn:  m.Turn,
			Error: nerr.Error(),
		}
		if serr := s.store.Save(lm); serr != nil {
			log.Errorf("server: save narrator failure %q: %v", lm.ID, serr)
		}
		return
	}

	m.History[m.Turn-1].Narration = text
	if err := s.store.Save(lm); err != nil {
		log.Errorf("server: save narration %q: %v", lm.ID, err)
	}
}

func (s *Server) runSequentialRewriteLocked(
	ctx context.Context,
	lm *save.Loaded,
	startAt, rewriteFrom int,
	backupOpening string,
	backupNarrations []string,
) {
	m := lm.Match

	if startAt == 0 {
		text, err := s.agents.NarrateOpening(ctx, m, lm.PlayerID, lm.FoeID, lm.OpeningPrompt)
		if err != nil {
			log.Errorf("server: match %s rewrite opening failed: %v", lm.ID, err)
			lm.Pending = &save.PendingFailure{
				Kind:             save.FailureRewrite,
				Turn:             0,
				RewriteFrom:      rewriteFrom,
				BackupOpening:    backupOpening,
				BackupNarrations: backupNarrations,
				Error:            err.Error(),
			}
			_ = s.store.Save(lm)
			return
		}
		lm.Opening = text
		lm.Pending = nil
		_ = s.store.Save(lm)
		startAt = 1
	}

	for k := startAt; k <= len(m.History); k++ {
		postYou, postFoe := s.snapshotOpponents(lm, k)
		text, err := s.agents.NarrateTurn(ctx, m, lm.PlayerID, lm.FoeID, lm.Opening, lm.OpeningPrompt, k, postYou, postFoe)
		if err != nil {
			log.Errorf("server: match %s rewrite turn %d failed: %v", lm.ID, k, err)
			lm.Pending = &save.PendingFailure{
				Kind:             save.FailureRewrite,
				Turn:             k,
				RewriteFrom:      rewriteFrom,
				BackupOpening:    backupOpening,
				BackupNarrations: backupNarrations,
				Error:            err.Error(),
			}
			_ = s.store.Save(lm)
			return
		}
		m.History[k-1].Narration = text
		lm.Pending = nil
		_ = s.store.Save(lm)
	}
}

func (s *Server) snapshotOpponents(lm *save.Loaded, turnNum int) (sen.Opponent, sen.Opponent) {
	if turnNum < 1 || turnNum > len(lm.States) {
		return nil, nil
	}
	st := lm.States[turnNum-1]
	_, p, errP := s.reg.Load(st.Player)
	_, f, errF := s.reg.Load(st.Foe)
	if errP != nil || errF != nil {
		return nil, nil
	}
	return p, f
}

func (s *Server) renderTurnResult(w http.ResponseWriter, r *http.Request, lm *save.Loaded) {
	data := s.buildPageData(lm)
	w.Header().Set("HX-Trigger", `{"sen2:turn-committed":{"target":"body"}}`)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = component.TurnResult(data).Render(r.Context(), w)
}

func (s *Server) renderAppShell(w http.ResponseWriter, r *http.Request, lm *save.Loaded) {
	data := s.buildPageData(lm)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = component.AppShell(data).Render(r.Context(), w)
}

func (s *Server) getSession(id string) (*matchSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if sess, ok := s.matches[id]; ok {
		return sess, nil
	}
	lm, err := s.store.Load(id)
	if err != nil {
		return nil, err
	}
	sess := &matchSession{loaded: lm}
	s.matches[id] = sess
	return sess, nil
}

func (s *Server) buildOpponentOptions() []component.OpponentOptionView {
	infos := s.reg.ListInfo()
	out := make([]component.OpponentOptionView, len(infos))
	for i, info := range infos {
		out[i] = component.OpponentOptionView{
			ID:       info.ID,
			Name:     info.Name,
			Portrait: portraitURL(info.ID, info.PortraitPath),
		}
	}
	return out
}

func (s *Server) buildPageData(lm *save.Loaded) component.PageData {
	m := lm.Match
	total := len(m.History)
	hasPending := lm.Pending != nil
	narrEnabled := s.agents.NarratorEnabled()

	turns := make([]component.TurnView, total)
	for i, d := range m.History {
		turnNum := i + 1
		turns[i] = component.TurnView{
			MatchID:    lm.ID,
			Delta:      d,
			CanRewrite: narrEnabled && !hasPending,
			CanRevert:  !hasPending && turnNum < total && turnNum <= len(lm.States),
		}
	}

	return component.PageData{
		MatchID:         lm.ID,
		Turn:            m.Turn,
		Outcome:         m.Outcome,
		Opening:         lm.Opening,
		OpeningPrompt:   lm.OpeningPrompt,
		OpeningAllowed:  s.agents.OpeningEnabled(),
		NarratorEnabled: narrEnabled,
		Pending:         component.BuildPendingView(lm.Pending),
		Player:          buildSide(lm, combat.SidePlayer),
		Foe:             buildSide(lm, combat.SideFoe),
		Turns:           turns,
		Actions:         buildActions(m),
	}
}

func buildSide(lm *save.Loaded, side combat.Side) component.SideView {
	m := lm.Match
	opp := m.Opponent(side)
	changed := changedMeterPaths(m.History, side)

	rawMeters := opp.Meters()
	meters := make([]component.MeterView, len(rawMeters))
	for i, mt := range rawMeters {
		meters[i] = component.MeterView{
			ID:      mt.ID,
			Display: mt.Display,
			Group:   mt.Group,
			Changed: meterChanged(changed, mt),
		}
	}

	oppID := lm.PlayerID
	tabKey, label := "you", "YOU"
	if side == combat.SideFoe {
		oppID = lm.FoeID
		tabKey, label = "foe", "FOE"
	}

	return component.SideView{
		Side:      side,
		TabKey:    tabKey,
		Label:     label,
		Name:      opp.Name(),
		Portrait:  portraitURL(oppID, m.Portrait(side)),
		Meters:    meters,
		MeterCols: component.BuildMeterCols(meters),
	}
}

func buildActions(m *combat.Match) []component.ActionView {
	all := m.Player.Actions()
	out := make([]component.ActionView, len(all))
	for i, a := range all {
		badge, cls := component.TargetBadge(a.Target)
		out[i] = component.ActionView{
			ID:         a.ID,
			Desc:       a.Desc,
			Usable:     !a.Disabled,
			Target:     a.Target,
			Badge:      badge,
			BadgeClass: cls,
		}
	}
	return out
}

func buildTargetPicker(matchID string, m *combat.Match, actionID, errMsg string) (component.TargetPickerData, bool) {
	var found *sen.Action
	for _, a := range m.Player.Actions() {
		if a.ID == actionID {
			aCopy := a
			found = &aCopy
			break
		}
	}
	if found == nil {
		return component.TargetPickerData{}, false
	}

	pool := m.ActionTargets(combat.SidePlayer, *found)
	targets := make([]component.TargetView, len(pool))
	usableCount := 0
	for i, t := range pool {
		u := !t.Disabled
		if u {
			usableCount++
		}
		targets[i] = component.TargetView{
			ID:     t.ID,
			Desc:   t.Desc,
			Usable: u,
		}
	}

	minCount, maxCount := found.Target.Min, found.Target.Max
	if !found.Target.Duplicates && usableCount > 0 {
		minCount = min(minCount, usableCount)
		maxCount = min(maxCount, usableCount)
	}

	focusSide := "foe"
	if found.Target.Side == sen.TargetSideSelf {
		focusSide = "you"
	}

	badge, cls := component.TargetBadge(found.Target)
	return component.TargetPickerData{
		MatchID: matchID,
		Action: component.ActionView{
			ID:         found.ID,
			Desc:       found.Desc,
			Usable:     !found.Disabled,
			Target:     found.Target,
			Badge:      badge,
			BadgeClass: cls,
		},
		FocusSide: focusSide,
		Targets:   targets,
		Min:       minCount,
		Max:       maxCount,
		Multi:     maxCount > 1,
		Error:     errMsg,
	}, true
}

func portraitURL(oppID, relPath string) string {
	if oppID == "" || relPath == "" {
		return ""
	}
	clean := path.Clean(strings.TrimPrefix(relPath, "/"))
	if !fs.ValidPath(clean) || clean == "." {
		return ""
	}
	return fmt.Sprintf("/opponents/%s/portrait/%s", url.PathEscape(oppID), clean)
}

func normalizeMeterKey(s string) string {
	return strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), "_", "")
}

func meterChanged(changed map[string]bool, mt sen.Meter) bool {
	if len(changed) == 0 {
		return false
	}
	id := strings.ToLower(strings.TrimSpace(mt.ID))
	if changed[id] || changed[normalizeMeterKey(id)] {
		return true
	}
	if g := strings.ToLower(strings.TrimSpace(mt.Group)); g != "" {
		if changed[g+"."+id] || changed[normalizeMeterKey(g)+"."+normalizeMeterKey(id)] {
			return true
		}
	}
	return false
}

func changedMeterPaths(history []combat.TurnDelta, side combat.Side) map[string]bool {
	out := make(map[string]bool)
	if len(history) == 0 {
		return out
	}
	last := history[len(history)-1]

	record := func(p string) {
		key := strings.ToLower(p)
		out[key] = true
		out[normalizeMeterKey(key)] = true
		if root, _, ok := strings.Cut(key, "."); ok {
			out[root] = true
			out[normalizeMeterKey(root)] = true
		}
	}

	if side == combat.SidePlayer {
		for _, c := range last.Actions.Player.Diff {
			record(c.Path)
		}
		if last.Ticks != nil && last.Ticks.Player != nil {
			for _, c := range last.Ticks.Player.Diff {
				record(c.Path)
			}
		}
	} else {
		for _, c := range last.Actions.Foe.Diff {
			record(c.Path)
		}
		if last.Ticks != nil && last.Ticks.Foe != nil {
			for _, c := range last.Ticks.Foe.Diff {
				record(c.Path)
			}
		}
	}

	for _, d := range last.Deliveries {
		if d.To != side {
			continue
		}
		if d.Counter != nil {
			for _, c := range d.Counter.Diff {
				record(c.Path)
			}
		}
		if d.Intercept != nil {
			for _, c := range d.Intercept.Diff {
				record(c.Path)
			}
		}
		for _, t := range d.Targets {
			for _, c := range t.Diff {
				record(c.Path)
			}
		}
	}

	return out
}

func lanIPs() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}

	var ips []string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			v4 := ipNet.IP.To4()
			if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() {
				continue
			}
			ips = append(ips, v4.String())
		}
	}
	return ips
}

func isStaticPath(p string) bool {
	return strings.HasPrefix(p, "/assets/") || strings.Contains(p, "/portrait/")
}

func formatDuration(d time.Duration) string {
	switch {
	case d >= time.Second:
		return d.Round(10 * time.Millisecond).String()
	case d >= time.Millisecond:
		return d.Round(time.Millisecond).String()
	default:
		return d.Round(time.Microsecond).String()
	}
}
