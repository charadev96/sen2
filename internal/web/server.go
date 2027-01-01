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
	if cfg.ResolveAPIKey() == "" && (cfg.Actor.Enabled || cfg.Narrator.Enabled) {
		log.Warnf("server: missing OpenRouter API key (set llm.api_key or OPENROUTER_API_KEY)")
	}
	log.Infof("server: %s", formatAgentSummary(cfg))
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
			if next.ResolveAPIKey() == "" && (next.Actor.Enabled || next.Narrator.Enabled) {
				log.Warnf("server: missing OpenRouter API key (set llm.api_key or OPENROUTER_API_KEY)")
			}
			log.Infof("server: config reloaded (%s)", formatAgentSummary(next))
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
	s.mux.HandleFunc("GET /matches/{id}/options", s.handleOptionsModal)
	s.mux.HandleFunc("POST /matches/{id}/options", s.handleUpdateOptions)
	s.mux.HandleFunc("GET /matches/{id}/actions", s.handleActions)
	s.mux.HandleFunc("GET /matches/{id}/actions/{action}", s.handleActionTargets)
	s.mux.HandleFunc("POST /matches/{id}/turn", s.handleTurn)
	s.mux.HandleFunc("POST /matches/{id}/turn/cancel", s.handleTurnCancel)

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
			Controller:  s.effectiveController(sm.Options),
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
	actorEnabled := s.agents.ActorEnabled(agent.Override{})
	ctrl := save.ControllerHumanVsAgent
	if !actorEnabled {
		ctrl = save.ControllerHumanVsHuman
	}
	data := component.NewMatchData{
		Opponents:    s.buildOpponentOptions(),
		Controller:   ctrl,
		ActorEnabled: actorEnabled,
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
	actorEnabled := s.agents.ActorEnabled(agent.Override{})
	controller := save.ParseController(r.FormValue("controller"))
	if !actorEnabled {
		controller = save.ControllerHumanVsHuman
	}

	lm, err := s.store.Create(playerID, foeID, save.Options{
		Controller: controller,
	})
	if err != nil {
		data := component.NewMatchData{
			Opponents:    s.buildOpponentOptions(),
			Controller:   controller,
			ActorEnabled: actorEnabled,
			Error:        err.Error(),
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusBadRequest)
		_ = component.NewMatchPage(data).Render(r.Context(), w)
		return
	}

	s.mu.Lock()
	s.matches[lm.ID] = &matchSession{loaded: lm}
	s.mu.Unlock()

	log.Infof("server: match %s created (%s vs %s, %s)", lm.ID, playerID, foeID, controller)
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

func (s *Server) handleOptionsModal(w http.ResponseWriter, r *http.Request) {
	sess, err := s.getSession(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}

	sess.mu.Lock()
	lm := sess.loaded
	active := lm.Match.Outcome == combat.OutcomeOngoing && lm.Pending == nil
	var data component.OptionsModalData
	if active {
		data = s.buildOptionsModalData(lm)
	}
	sess.mu.Unlock()

	if !active {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = component.OptionsModal(data).Render(r.Context(), w)
}

func (s *Server) handleUpdateOptions(w http.ResponseWriter, r *http.Request) {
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
	if lm.Match.Outcome != combat.OutcomeOngoing || lm.Pending != nil {
		s.renderAppShell(w, r, lm)
		return
	}

	cfg := s.agents.Config()
	actorEnabled := r.FormValue("actor_enabled") == "1"
	actorModel := strings.TrimSpace(r.FormValue("actor_model"))
	narratorEnabled := r.FormValue("narrator_enabled") == "1"
	narratorModel := strings.TrimSpace(r.FormValue("narrator_model"))
	controller := save.ParseController(r.FormValue("controller"))
	if !actorEnabled {
		controller = save.ControllerHumanVsHuman
	}

	lm.Options = save.Options{
		Controller: controller,
		Actor:      buildAgentOptions(actorEnabled, cfg.Actor.Enabled, actorModel),
		Narrator:   buildAgentOptions(narratorEnabled, cfg.Narrator.Enabled, narratorModel),
	}
	if controller != save.ControllerHumanVsHuman {
		lm.StagedChoice = nil
	}

	if serr := s.store.Save(lm); serr != nil {
		log.Errorf("server: save options %q: %v", lm.ID, serr)
	} else {
		log.Infof("server: match %s options updated (controller=%s, actor=%v, narrator=%v)",
			lm.ID, controller, actorEnabled, narratorEnabled)
	}

	s.renderAppShell(w, r, lm)
}

func (s *Server) handleActions(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sess, err := s.getSession(id)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	sess.mu.Lock()
	data := s.buildActionListData(sess.loaded)
	sess.mu.Unlock()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = component.ActionList(data).Render(r.Context(), w)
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
	side := s.actingSide(sess.loaded)
	data, ok := buildTargetPicker(matchID, sess.loaded.Match, side, actionID, "")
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

func (s *Server) handleTurnCancel(w http.ResponseWriter, r *http.Request) {
	sess, err := s.getSession(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}

	sess.mu.Lock()
	defer sess.mu.Unlock()

	lm := sess.loaded
	if lm.StagedChoice != nil {
		lm.StagedChoice = nil
		if serr := s.store.Save(lm); serr != nil {
			log.Errorf("server: save turn cancel %q: %v", lm.ID, serr)
		}
	}
	s.renderAppShell(w, r, lm)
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

	if lm.Pending != nil || m.Outcome != combat.OutcomeOngoing {
		s.renderTurnResult(w, r, lm)
		return
	}

	switch s.effectiveController(lm.Options) {
	case save.ControllerAgentVsAgent:
		s.executeAgentVsAgentTurnLocked(r.Context(), lm)
		s.renderTurnResult(w, r, lm)
		return

	case save.ControllerHumanVsHuman:
		side := s.actingSide(lm)
		if err := m.ValidateChoice(side, choice); err != nil {
			picker, found := buildTargetPicker(matchID, m, side, choice.Action, err.Error())
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if found && picker.Action.Target.NeedsChoice() {
				_ = component.TargetPicker(picker).Render(r.Context(), w)
				return
			}
			_ = component.ActionList(s.buildActionListData(lm)).Render(r.Context(), w)
			return
		}

		if side == combat.SidePlayer {
			c := choice
			lm.StagedChoice = &c
			if serr := s.store.Save(lm); serr != nil {
				log.Errorf("server: save staged choice %q: %v", lm.ID, serr)
			}
			s.renderTurnResult(w, r, lm)
			return
		}

		playerChoice := *lm.StagedChoice
		lm.StagedChoice = nil
		s.resolveSteppedTurnLocked(r.Context(), lm, playerChoice, choice)
		s.renderTurnResult(w, r, lm)
		return

	default:
		if err := m.ValidateChoice(combat.SidePlayer, choice); err != nil {
			picker, found := buildTargetPicker(matchID, m, combat.SidePlayer, choice.Action, err.Error())
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if found && picker.Action.Target.NeedsChoice() {
				_ = component.TargetPicker(picker).Render(r.Context(), w)
				return
			}
			_ = component.ActionList(s.buildActionListData(lm)).Render(r.Context(), w)
			return
		}

		s.executeHumanVsAgentTurnLocked(r.Context(), lm, choice)
		s.renderTurnResult(w, r, lm)
	}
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
		if p.PlayerChoice != nil {
			choice := *p.PlayerChoice
			lm.Pending = nil
			s.executeHumanVsAgentTurnLocked(r.Context(), lm, choice)
		} else if lm.Options.EffectiveController() == save.ControllerAgentVsAgent {
			lm.Pending = nil
			s.executeAgentVsAgentTurnLocked(r.Context(), lm)
		} else {
			lm.Pending = nil
			_ = s.store.Save(lm)
		}

	case save.FailureNarrator:
		text, nerr := s.agents.NarrateTurn(r.Context(), lm.Match, lm.PlayerID, lm.FoeID, lm.Opening, lm.OpeningPrompt, p.Turn, nil, nil, narratorOverride(lm))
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
		text, oerr := s.agents.NarrateOpening(r.Context(), lm.Match, lm.PlayerID, lm.FoeID, lm.OpeningPrompt, narratorOverride(lm))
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
	narrOv := narratorOverride(lm)
	if !s.agents.OpeningEnabled(narrOv) || len(lm.Match.History) > 0 || lm.Pending != nil {
		s.renderAppShell(w, r, lm)
		return
	}

	lm.OpeningPrompt = strings.TrimSpace(r.FormValue("prompt"))

	text, oerr := s.agents.NarrateOpening(r.Context(), lm.Match, lm.PlayerID, lm.FoeID, lm.OpeningPrompt, narrOv)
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
	if !s.agents.NarratorEnabled(narratorOverride(lm)) || lm.Pending != nil {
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
	if !s.agents.NarratorEnabled(narratorOverride(lm)) || lm.Pending != nil || turnNum < 1 || turnNum > len(lm.Match.History) {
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

func (s *Server) executeAgentVsAgentTurnLocked(ctx context.Context, lm *save.Loaded) {
	m := lm.Match

	playerChoice, err := s.agents.ChooseAction(ctx, m, combat.SidePlayer, actorOverride(lm))
	if err != nil {
		log.Errorf("server: match %s player actor failed: %v", lm.ID, err)
		lm.Pending = &save.PendingFailure{
			Kind:  save.FailureActor,
			Side:  combat.SidePlayer,
			Error: err.Error(),
		}
		if serr := s.store.Save(lm); serr != nil {
			log.Errorf("server: save player actor failure %q: %v", lm.ID, serr)
		}
		return
	}

	s.executeHumanVsAgentTurnLocked(ctx, lm, playerChoice)
}

func (s *Server) executeHumanVsAgentTurnLocked(ctx context.Context, lm *save.Loaded, playerChoice combat.Choice) {
	m := lm.Match

	foeChoice, err := s.agents.ChooseAction(ctx, m, combat.SideFoe, actorOverride(lm))
	if err != nil {
		log.Errorf("server: match %s foe actor failed: %v", lm.ID, err)
		c := playerChoice
		lm.Pending = &save.PendingFailure{
			Kind:         save.FailureActor,
			Side:         combat.SideFoe,
			PlayerChoice: &c,
			Error:        err.Error(),
		}
		if serr := s.store.Save(lm); serr != nil {
			log.Errorf("server: save actor failure %q: %v", lm.ID, serr)
		}
		return
	}

	s.resolveSteppedTurnLocked(ctx, lm, playerChoice, foeChoice)
}

func (s *Server) resolveSteppedTurnLocked(ctx context.Context, lm *save.Loaded, playerChoice, foeChoice combat.Choice) {
	m := lm.Match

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

	narrOv := narratorOverride(lm)
	if !s.agents.NarratorEnabled(narrOv) {
		return
	}

	text, nerr := s.agents.NarrateTurn(ctx, m, lm.PlayerID, lm.FoeID, lm.Opening, lm.OpeningPrompt, m.Turn, nil, nil, narrOv)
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
	narrOv := narratorOverride(lm)

	if startAt == 0 {
		text, err := s.agents.NarrateOpening(ctx, m, lm.PlayerID, lm.FoeID, lm.OpeningPrompt, narrOv)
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
		text, err := s.agents.NarrateTurn(ctx, m, lm.PlayerID, lm.FoeID, lm.Opening, lm.OpeningPrompt, k, postYou, postFoe, narrOv)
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

func (s *Server) previousOpponents(lm *save.Loaded) (sen.Opponent, sen.Opponent) {
	turn := len(lm.Match.History)
	if turn == 0 {
		return nil, nil
	}
	if turn == 1 {
		_, p, errP := s.reg.Load(lm.Initial.Player)
		_, f, errF := s.reg.Load(lm.Initial.Foe)
		if errP != nil || errF != nil {
			return nil, nil
		}
		return p, f
	}
	return s.snapshotOpponents(lm, turn-1)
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
	narrOv := narratorOverride(lm)
	narrEnabled := s.agents.NarratorEnabled(narrOv)
	ctrl := s.effectiveController(lm.Options)
	pLabel, fLabel := sideLabels(ctrl)

	turns := make([]component.TurnView, total)
	for i, d := range m.History {
		turnNum := i + 1
		turns[i] = component.TurnView{
			MatchID:     lm.ID,
			Delta:       d,
			PlayerLabel: pLabel,
			FoeLabel:    fLabel,
			CanRewrite:  narrEnabled && !hasPending,
			CanRevert:   !hasPending && turnNum < total && turnNum <= len(lm.States),
		}
	}

	prevPlayer, prevFoe := s.previousOpponents(lm)

	return component.PageData{
		MatchID:         lm.ID,
		Turn:            m.Turn,
		Outcome:         m.Outcome,
		Controller:      ctrl,
		ActingSide:      s.actingSide(lm),
		HasStagedChoice: lm.StagedChoice != nil,
		Opening:         lm.Opening,
		OpeningPrompt:   lm.OpeningPrompt,
		OpeningAllowed:  s.agents.OpeningEnabled(narrOv),
		NarratorEnabled: narrEnabled,
		Pending:         component.BuildPendingView(lm.Pending),
		Player:          buildSide(lm, combat.SidePlayer, prevPlayer),
		Foe:             buildSide(lm, combat.SideFoe, prevFoe),
		Turns:           turns,
		ActionList:      s.buildActionListData(lm),
	}
}

func (s *Server) buildOptionsModalData(lm *save.Loaded) component.OptionsModalData {
	cfg := s.agents.Config()
	actorOv := actorOverride(lm)
	narrOv := narratorOverride(lm)

	rawModels := cfg.AvailableModels()
	seen := make(map[string]struct{}, len(rawModels)+2)
	models := make([]component.ModelOptionView, 0, len(rawModels)+2)
	for _, mc := range rawModels {
		seen[mc.ID] = struct{}{}
		models = append(models, component.ModelOptionView{
			ID:    mc.ID,
			Label: formatModelOptionLabel(mc),
		})
	}
	for _, savedID := range []string{actorOv.Model, narrOv.Model} {
		id := strings.TrimSpace(savedID)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		models = append(models, component.ModelOptionView{
			ID:    id,
			Label: id,
		})
	}

	return component.OptionsModalData{
		MatchID:              lm.ID,
		Controller:           s.effectiveController(lm.Options),
		ActorEnabled:         s.agents.ActorEnabled(actorOv),
		ActorModel:           actorOv.Model,
		ActorDefaultModel:    cfg.Actor.Model,
		NarratorEnabled:      s.agents.NarratorEnabled(narrOv),
		NarratorModel:        narrOv.Model,
		NarratorDefaultModel: cfg.Narrator.Model,
		Models:               models,
	}
}

func formatModelOptionLabel(m config.ModelConfig) string {
	var tags []string
	if m.Think != "" {
		tags = append(tags, m.Think)
	}
	if m.Tier != "" {
		tags = append(tags, m.Tier)
	}
	if len(tags) == 0 {
		return m.ID
	}
	return m.ID + " · " + strings.Join(tags, "/")
}

func buildAgentOptions(enabled, globalEnabled bool, model string) *save.AgentOptions {
	model = strings.TrimSpace(model)
	var enPtr *bool
	if enabled != globalEnabled {
		v := enabled
		enPtr = &v
	}
	if enPtr == nil && model == "" {
		return nil
	}
	return &save.AgentOptions{
		Enabled: enPtr,
		Model:   model,
	}
}

func actorOverride(lm *save.Loaded) agent.Override {
	return actorOverrideFromOptions(lm.Options)
}

func actorOverrideFromOptions(opts save.Options) agent.Override {
	if opts.Actor == nil {
		return agent.Override{}
	}
	return agent.Override{
		Enabled: opts.Actor.Enabled,
		Model:   opts.Actor.Model,
	}
}

func narratorOverride(lm *save.Loaded) agent.Override {
	if lm.Options.Narrator == nil {
		return agent.Override{}
	}
	return agent.Override{
		Enabled: lm.Options.Narrator.Enabled,
		Model:   lm.Options.Narrator.Model,
	}
}

func (s *Server) effectiveController(opts save.Options) save.ControllerMode {
	if !s.agents.ActorEnabled(actorOverrideFromOptions(opts)) {
		return save.ControllerHumanVsHuman
	}
	return opts.EffectiveController()
}

func (s *Server) actingSide(lm *save.Loaded) combat.Side {
	if s.effectiveController(lm.Options) == save.ControllerHumanVsHuman && lm.StagedChoice != nil {
		return combat.SideFoe
	}
	return combat.SidePlayer
}

func sideLabels(ctrl save.ControllerMode) (string, string) {
	switch ctrl {
	case save.ControllerHumanVsHuman:
		return "p1", "p2"
	case save.ControllerAgentVsAgent:
		return "a1", "a2"
	default:
		return "you", "foe"
	}
}

func (s *Server) buildActionListData(lm *save.Loaded) component.ActionListData {
	side := s.actingSide(lm)
	return component.ActionListData{
		MatchID:         lm.ID,
		Controller:      s.effectiveController(lm.Options),
		ActingSide:      side,
		ActingName:      lm.Match.Opponent(side).Name(),
		HasStagedChoice: lm.StagedChoice != nil,
		Actions:         buildActions(lm.Match, side),
		Ended:           lm.Match.Outcome != combat.OutcomeOngoing || lm.Pending != nil,
	}
}

func formatAgentSummary(cfg config.Config) string {
	actorPart := "actor disabled"
	if cfg.Actor.Enabled {
		actorPart = fmt.Sprintf("actor %q", cfg.Actor.Model)
	}
	narrPart := "narrator disabled"
	if cfg.Narrator.Enabled {
		narrPart = fmt.Sprintf("narrator %q", cfg.Narrator.Model)
	}
	return actorPart + ", " + narrPart
}

func buildSide(lm *save.Loaded, side combat.Side, prevOpp sen.Opponent) component.SideView {
	m := lm.Match
	opp := m.Opponent(side)
	prevMeters := meterDisplays(prevOpp)

	rawMeters := opp.Meters()
	meters := make([]component.MeterView, len(rawMeters))
	for i, mt := range rawMeters {
		changed := false
		if prevMeters != nil {
			prev, ok := prevMeters[makeMeterKey(mt)]
			changed = !ok || prev != mt.Display
		}
		meters[i] = component.MeterView{
			ID:      mt.ID,
			Display: mt.Display,
			Group:   mt.Group,
			Changed: changed,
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

func buildActions(m *combat.Match, side combat.Side) []component.ActionView {
	all := m.Opponent(side).Actions()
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

func buildTargetPicker(matchID string, m *combat.Match, side combat.Side, actionID, errMsg string) (component.TargetPickerData, bool) {
	var found *sen.Action
	for _, a := range m.Opponent(side).Actions() {
		if a.ID == actionID {
			aCopy := a
			found = &aCopy
			break
		}
	}
	if found == nil {
		return component.TargetPickerData{}, false
	}

	pool := m.ActionTargets(side, *found)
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

	targetSide := combat.OtherSide(side)
	if found.Target.Side == sen.TargetSideSelf {
		targetSide = side
	}
	focusSide := "you"
	if targetSide == combat.SideFoe {
		focusSide = "foe"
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

type meterKey struct {
	group string
	id    string
}

func makeMeterKey(mt sen.Meter) meterKey {
	return meterKey{
		group: strings.TrimSpace(mt.Group),
		id:    strings.TrimSpace(mt.ID),
	}
}

func meterDisplays(opp sen.Opponent) map[meterKey]string {
	if opp == nil {
		return nil
	}
	raw := opp.Meters()
	out := make(map[meterKey]string, len(raw))
	for _, mt := range raw {
		out[makeMeterKey(mt)] = mt.Display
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
