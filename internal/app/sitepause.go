package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/githubflyideas/unagikuma/internal/config"
	"github.com/githubflyideas/unagikuma/internal/engine"
	"github.com/githubflyideas/unagikuma/internal/observation"
	"github.com/githubflyideas/unagikuma/internal/store"
)

// Site-local pause: pausing or resuming a monitor on this node stops or
// starts checks and alerts here only. It is stored in its own file, never
// sent to other nodes, never part of the master's state copy, and neither
// the master's sync, a join nor a promotion overwrites it.
//
// The overlay is a map of monitor name → wanted pause. true forces a
// pause; false forces a run on this site (overrides shared disabled=yes
// without writing monitors.conf). Absent means follow the shared
// disabled= flag. Master and replica behave the same: pause/resume never
// edits monitors.conf and never propagates to other sites.

const sitePausesFile = "site-pauses.json"

func (a *App) sitePausesPath() string { return a.dataPath(sitePausesFile) }

func (a *App) loadSitePauses() map[string]bool {
	b, err := os.ReadFile(a.sitePausesPath())
	if err != nil {
		return map[string]bool{}
	}
	var asMap map[string]bool
	if err := json.Unmarshal(b, &asMap); err != nil {
		return map[string]bool{}
	}
	out := make(map[string]bool, len(asMap))
	for k, v := range asMap {
		if k != "" {
			out[k] = v
		}
	}
	return out
}

func (a *App) saveSitePauses(paused map[string]bool) error {
	if len(paused) == 0 {
		_ = os.Remove(a.sitePausesPath())
		return nil
	}
	keys := make([]string, 0, len(paused))
	for n := range paused {
		keys = append(keys, n)
	}
	sort.Strings(keys)
	ordered := make(map[string]bool, len(paused))
	for _, k := range keys {
		ordered[k] = paused[k]
	}
	b, err := json.MarshalIndent(ordered, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return writePeerAtomic(a.sitePausesPath(), b)
}

// LocalPaused reports whether this site's overlay currently forces a pause.
func (a *App) LocalPaused(name string) bool {
	v, ok := a.LocalPause(name)
	return ok && v
}

// LocalPause is this site's overlay entry for a monitor, when it has one:
// true forces a pause here, false forces a run here.
func (a *App) LocalPause(name string) (paused, ok bool) {
	paused, ok = a.loadSitePauses()[name]
	return paused, ok
}

// pauseMonitor is the monitor a pause acts on: the shared configuration's,
// or this site's own zone's when the shared one has no such name (the
// seeded gateway monitors live there). A shared record shadows a
// site-local one of the same name, as in the engine.
func (a *App) pauseMonitor(name string) *config.Monitor {
	if cfg := a.EffectiveConfig(); cfg != nil {
		if m := cfg.FindMonitor(name); m != nil {
			return m
		}
	}
	return a.SiteLocalMonitor(name)
}

// renameSitePause carries this site's overlay entry over a rename, as
// the history is carried: a check paused (or forced to run) here stays
// that way under its new name, instead of the rename quietly starting
// or stopping it on this site.
// It reports whether an entry moved, so a caller whose rename already
// applied can apply again with the overlay under the new name.
func (a *App) renameSitePause(oldName, newName string) bool {
	if oldName == "" || newName == "" || oldName == newName {
		return false
	}
	a.sitePauseMu.Lock()
	defer a.sitePauseMu.Unlock()
	cur := a.loadSitePauses()
	v, ok := cur[oldName]
	if !ok {
		return false
	}
	delete(cur, oldName)
	cur[newName] = v
	if err := a.saveSitePauses(cur); err != nil {
		a.log.Warn("could not carry the site pause over a rename", "from", oldName, "to", newName, "err", err)
		return false
	}
	return true
}

// EffectivelyPaused is the pause state this site applies.
func (a *App) EffectivelyPaused(name string) bool {
	disabled := false
	if m := a.pauseMonitor(name); m != nil {
		disabled = m.Disabled
	}
	if v, ok := a.loadSitePauses()[name]; ok {
		return v
	}
	return disabled
}

// applySitePauses applies the site-local pause overlay onto the engine config.
func (a *App) applySitePauses(ec *engine.Config) {
	overlay := a.loadSitePauses()
	if len(overlay) == 0 {
		return
	}
	for i := range ec.Monitors {
		if v, ok := overlay[ec.Monitors[i].Name]; ok {
			ec.Monitors[i].Paused = v
		}
	}
}

func (a *App) recordLocalPauseObservation(m *config.Monitor, node string, paused bool) {
	if m == nil || a.store == nil || node == "" {
		return
	}
	interval := m.Interval
	if interval <= 0 {
		interval = time.Minute
	}
	status := "unknown"
	if paused {
		status = "paused"
	}
	_ = a.store.RecordSiteObservation(observation.Row{
		MonitorID:  m.Name,
		NodeID:     node,
		Status:     status,
		CheckedAt:  a.now(),
		IntervalMS: interval.Milliseconds(),
		DefHash:    m.DefHash,
	})
}

func (a *App) syncLocalPauseObservations(cfg *config.Config, node string) {
	if cfg == nil || a.store == nil || node == "" {
		return
	}
	now := a.now()
	for name, paused := range a.loadSitePauses() {
		if !paused {
			continue
		}
		m := a.pauseMonitor(name) // shared, or this site's own (the gateway monitors)
		if m == nil {
			continue
		}
		snap, err := a.store.SiteObservationSnapshot(m.Name, m.DefHash, []string{node}, now)
		if err == nil && snap != nil && len(snap.Rows) == 1 && snap.Rows[0].Status == "paused" && !snap.Rows[0].Stale {
			continue
		}
		a.recordLocalPauseObservation(m, node, true)
	}
}

// SetLocalPaused pauses or resumes monitors on this site only.
// It never writes monitors.conf.
func (a *App) SetLocalPaused(names []string, paused bool, actor string) (changed int, err error) {
	if len(names) == 0 {
		return 0, nil
	}
	if len(names) > 1000 {
		return 0, fmt.Errorf("too many monitors")
	}
	if a.EffectiveConfig() == nil {
		return 0, errors.New("no configuration")
	}
	for _, n := range names {
		if a.pauseMonitor(n) == nil {
			return 0, engine.ErrNotFound
		}
	}

	a.sitePauseMu.Lock()
	cur := a.loadSitePauses()
	var did []string
	for _, n := range names {
		m := a.pauseMonitor(n)
		disabled := m != nil && m.Disabled
		if effectivelyPausedOf(cur, n, disabled) == paused {
			continue
		}
		if paused {
			cur[n] = true
		} else if disabled {
			// Force a run here without clearing shared disabled=.
			cur[n] = false
		} else {
			delete(cur, n)
		}
		did = append(did, n)
	}
	if len(did) > 0 {
		if err = a.saveSitePauses(cur); err != nil {
			a.sitePauseMu.Unlock()
			return 0, err
		}
	}
	a.sitePauseMu.Unlock()

	if len(did) == 0 {
		return 0, nil
	}
	a.reapply()
	node := a.nodeName()
	for _, n := range did {
		a.recordLocalPauseObservation(a.pauseMonitor(n), node, paused)
		a.emit("state", map[string]any{"name": n})
	}
	verb := "resume"
	if paused {
		verb = "pause"
	}
	_ = a.store.Audit(store.AuditEntry{
		Actor:  actor,
		Action: "monitor." + verb,
		Target: strings.Join(did, ", "),
		Detail: map[string]any{"site_local": true, "paused": paused},
	})
	return len(did), nil
}

func effectivelyPausedOf(cur map[string]bool, name string, disabled bool) bool {
	if v, ok := cur[name]; ok {
		return v
	}
	return disabled
}
