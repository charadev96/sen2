package web

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"log"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"

	"github.com/charadev96/sen2/internal/assets"
	"github.com/charadev96/sen2/internal/combat"
	"github.com/charadev96/sen2/internal/component"
	"github.com/charadev96/sen2/internal/registry"
	"github.com/charadev96/sen2/internal/save"
	"github.com/charadev96/sen2/sen"
)

type matchSession struct {
	loaded *save.Loaded
	foeRNG *rand.Rand
}

// Server serves the mobile-only HTMX 4 + Templ UI for sen2.
type Server struct {
	mu      sync.Mutex
	reg     *registry.Registry
	store   *save.Store
	matches map[string]*matchSession
	mux     *http.ServeMux
}

// New creates a Server backed by reg and store.
func New(reg *registry.Registry, store *save.Store) *Server {
	s := &Server{
		reg:     reg,
		store:   store,
		matches: make(map[string]*matchSession),
		mux:     http.NewServeMux(),
	}
	s.routes()
	return s
}

// Run starts the HTTP server using all statically registered opponents.
func Run(addr, savesDir string) error {
	if addr == "" {
		addr = ":8080"
	}
	if savesDir == "" {
		savesDir = "data/saves"
	}

	reg := registry.FromRegistered()
	store := save.NewStore(savesDir, reg)
	srv := New(reg, store)

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}

	_, port, _ := net.SplitHostPort(ln.Addr().String())
	log.Printf("sen2 opponents: %v", reg.IDs())
	log.Printf("local: http://localhost:%s", port)
	for _, ip := range lanIPs() {
		log.Printf("lan:   http://%s:%s", ip, port)
	}

	return http.Serve(ln, srv)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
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
}

func (s *Server) handlePortrait(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	rel := path.Clean(strings.TrimPrefix(r.PathValue("path"), "/"))
	if !fs.ValidPath(rel) || rel == "." {
		http.NotFound(w, r)
		return
	}

	fsys, ok := s.reg.PortraitFS(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=86400")
	http.ServeFileFS(w, r, fsys, rel)
}

func (s *Server) handleMatchList(w http.ResponseWriter, r *http.Request) {
	summaries, err := s.store.List()
	if err != nil {
		http.Error(w, "failed to list matches", http.StatusInternalServerError)
		return
	}

	cards := make([]component.MatchCardView, len(summaries))
	for i, sm := range summaries {
		cards[i] = component.MatchCardView{
			ID:          sm.ID,
			PlayerName:  sm.PlayerName,
			FoeName:     sm.FoeName,
			FoePortrait: portraitURL(sm.FoeID, sm.FoePortrait),
			Turn:        sm.Turn,
			Outcome:     sm.Outcome,
			Date:        sm.Date,
		}
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = component.MatchListPage(cards).Render(r.Context(), w)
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
	s.matches[lm.ID] = newSession(lm)
	s.mu.Unlock()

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

	remaining := 0
	if summaries, lerr := s.store.List(); lerr == nil {
		remaining = len(summaries)
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = component.MatchDeleted(id, remaining).Render(r.Context(), w)
}

func (s *Server) handleMatchPage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	s.mu.Lock()
	sess, err := s.getSessionLocked(id)
	if err != nil {
		s.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	data := buildPageData(sess.loaded)
	s.mu.Unlock()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = component.Page(data).Render(r.Context(), w)
}

func (s *Server) handleActions(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")

	s.mu.Lock()
	sess, err := s.getSessionLocked(id)
	if err != nil {
		s.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	actions := buildActions(sess.loaded.Match)
	ended := sess.loaded.Match.Outcome != combat.OutcomeOngoing
	s.mu.Unlock()

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = component.ActionList(id, actions, ended).Render(r.Context(), w)
}

func (s *Server) handleActionTargets(w http.ResponseWriter, r *http.Request) {
	matchID := r.PathValue("id")
	actionID := r.PathValue("action")

	s.mu.Lock()
	sess, err := s.getSessionLocked(matchID)
	if err != nil {
		s.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	data, ok := buildTargetPicker(matchID, sess.loaded.Match, actionID, "")
	s.mu.Unlock()

	if !ok {
		http.NotFound(w, r)
		return
	}

	trigger, _ := json.Marshal(map[string]string{
		"sen2:focus-side": data.FocusSide,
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

	actionID := r.FormValue("action")
	targets := r.Form["target"]

	s.mu.Lock()
	sess, err := s.getSessionLocked(matchID)
	if err != nil {
		s.mu.Unlock()
		http.NotFound(w, r)
		return
	}

	m := sess.loaded.Match
	foeChoice, ok := pickFoeChoice(m, sess.foeRNG)
	if !ok {
		s.mu.Unlock()
		http.Error(w, "foe has no usable actions", http.StatusConflict)
		return
	}

	delta, err := m.Step(combat.Choice{
		Action:  actionID,
		Targets: targets,
	}, foeChoice)
	if err != nil {
		picker, found := buildTargetPicker(matchID, m, actionID, err.Error())
		actions := buildActions(m)
		ended := m.Outcome != combat.OutcomeOngoing
		s.mu.Unlock()

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if found && picker.Action.Target.NeedsChoice() {
			_ = component.TargetPicker(picker).Render(r.Context(), w)
			return
		}
		_ = component.ActionList(matchID, actions, ended).Render(r.Context(), w)
		return
	}

	if err := s.store.Save(sess.loaded); err != nil {
		log.Printf("save match %q: %v", matchID, err)
	}

	update := component.TurnUpdateData{
		MatchID: matchID,
		Turn:    m.Turn,
		Outcome: m.Outcome,
		NewTurn: component.TurnView{
			Delta:   delta,
			Summary: component.SummarizeTurn(delta),
		},
		Player:  buildSide(sess.loaded, combat.SidePlayer),
		Foe:     buildSide(sess.loaded, combat.SideFoe),
		Actions: buildActions(m),
	}
	s.mu.Unlock()

	w.Header().Set("HX-Trigger", `{"sen2:turn-committed":true}`)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = component.TurnUpdate(update).Render(r.Context(), w)
}

func (s *Server) getSessionLocked(id string) (*matchSession, error) {
	if sess, ok := s.matches[id]; ok {
		return sess, nil
	}
	lm, err := s.store.Load(id)
	if err != nil {
		return nil, err
	}
	sess := newSession(lm)
	s.matches[id] = sess
	return sess, nil
}

func newSession(lm *save.Loaded) *matchSession {
	seed := lm.Match.Seed ^ 0x517cc1b727220a95
	return &matchSession{
		loaded: lm,
		foeRNG: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)),
	}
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

func buildPageData(lm *save.Loaded) component.PageData {
	m := lm.Match
	turns := make([]component.TurnView, len(m.History))
	for i, d := range m.History {
		turns[i] = component.TurnView{
			Delta:   d,
			Summary: component.SummarizeTurn(d),
		}
	}
	return component.PageData{
		MatchID: lm.ID,
		Turn:    m.Turn,
		Outcome: m.Outcome,
		Player:  buildSide(lm, combat.SidePlayer),
		Foe:     buildSide(lm, combat.SideFoe),
		Turns:   turns,
		Actions: buildActions(m),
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
			Changed: changed[strings.ToLower(mt.ID)],
		}
	}

	oppID := lm.PlayerID
	tabKey, label := "you", "YOU"
	if side == combat.SideFoe {
		oppID = lm.FoeID
		tabKey, label = "foe", "FOE"
	}

	return component.SideView{
		Side:     side,
		TabKey:   tabKey,
		Label:    label,
		Name:     opp.Name(),
		Portrait: portraitURL(oppID, m.Portrait(side)),
		Meters:   meters,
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
			Usable:     a.IsUsable(),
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
		u := t.IsUsable()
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
			Usable:     found.IsUsable(),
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

func pickFoeChoice(m *combat.Match, rng *rand.Rand) (combat.Choice, bool) {
	usable := m.UsableActions(combat.SideFoe)
	if len(usable) == 0 {
		return combat.Choice{}, false
	}

	act := usable[rng.IntN(len(usable))]
	choice := combat.Choice{Action: act.ID}

	if act.Target.NeedsChoice() {
		pool := m.ActionTargets(combat.SideFoe, act)
		var avail []sen.Target
		for _, t := range pool {
			if t.IsUsable() {
				avail = append(avail, t)
			}
		}
		if len(avail) > 0 {
			minC, maxC := act.Target.Min, act.Target.Max
			if !act.Target.Duplicates {
				minC = min(minC, len(avail))
				maxC = min(maxC, len(avail))
			}
			count := minC
			if maxC > minC {
				count = minC + rng.IntN(maxC-minC+1)
			}
			if act.Target.Duplicates {
				choice.Targets = make([]string, count)
				for i := range count {
					choice.Targets[i] = avail[rng.IntN(len(avail))].ID
				}
			} else {
				perm := rng.Perm(len(avail))
				choice.Targets = make([]string, count)
				for i := range count {
					choice.Targets[i] = avail[perm[i]].ID
				}
			}
		}
	}

	return choice, true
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
		if root, _, ok := strings.Cut(key, "."); ok {
			out[root] = true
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
