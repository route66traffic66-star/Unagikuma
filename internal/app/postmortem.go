package app

import (
	"os"
	"path/filepath"
	"time"

	"github.com/githubflyideas/unagikuma/internal/config"
	"github.com/githubflyideas/unagikuma/internal/postmortem"
	"github.com/githubflyideas/unagikuma/internal/probe"
	"github.com/githubflyideas/unagikuma/internal/store"
)

// CoverageOf says what a configured monitor checks, for the incident
// report; one that none of the configurations has gives an unknown
// coverage. The shared configuration comes before the site's own, as a
// name both have is the shared one's.
func CoverageOf(monitor string, cfgs ...*config.Config) postmortem.Coverage {
	for _, cfg := range cfgs {
		if cfg == nil || monitor == "" {
			continue
		}
		if c := coverageIn(cfg, monitor); c.Known {
			return c
		}
	}
	return postmortem.Coverage{}
}

func coverageIn(cfg *config.Config, monitor string) postmortem.Coverage {
	for _, m := range cfg.Monitors {
		if m.Name != monitor {
			continue
		}
		c := postmortem.Coverage{Known: true, Type: m.Written, Target: m.Target, Interval: m.Interval, Timeout: m.Timeout,
			Attempts: m.Attempts, Nodes: m.Nodes, Policy: m.Policy}
		if c.Type == "" {
			c.Type = m.Type
		}
		if s, err := ProbeSpec(m, nil); err == nil {
			c.Depth = string(probe.DepthOf(s))
		}
		if m.Type == "PUSH" {
			c.Interval, c.Depth = m.Period, ""
		}
		return c
	}
	return postmortem.Coverage{}
}

// ReportLang is the language reports are written in: the one given, else
// the notification language.
func (a *App) ReportLang(lang string) string {
	if lang != "" {
		return lang
	}
	return a.messageLang()
}

// Postmortem builds the report of an incident.
func (a *App) Postmortem(id int64, lang string) (*postmortem.Report, error) {
	return a.PostmortemFor(id, lang, false)
}

// PostmortemFor is Postmortem; ownChangesOnly leaves out configuration
// changes that did not touch the incident's monitor.
func (a *App) PostmortemFor(id int64, lang string, ownChangesOnly bool) (*postmortem.Report, error) {
	return postmortem.Build(a.store, id, postmortem.Options{
		Lang: a.ReportLang(lang), Location: a.opts.Location, Now: time.Now(),
		Coverage: CoverageOf(a.incidentMonitor(id), a.EffectiveConfig(), a.appliedSiteLocal()), OwnChangesOnly: ownChangesOnly,
	})
}

func (a *App) incidentMonitor(id int64) string {
	if inc, err := a.store.Incident(id); err == nil && inc != nil {
		return inc.Monitor
	}
	return ""
}

// ConfigsIn reads the configurations a data directory runs, for a command
// that works on it without the server: the shared one (a member's is its
// master's, path the file otherwise) and the site's own.
func ConfigsIn(dir, path string) []*config.Config {
	if _, err := os.Stat(filepath.Join(dir, agentFile)); err == nil {
		if p := filepath.Join(dir, replicaDir, replicaConfig); fileExists(p) {
			path = p
		}
	}
	var out []*config.Config
	for _, p := range []string{path, filepath.Join(dir, SiteLocalFile)} {
		if text, err := os.ReadFile(p); err == nil {
			_, cfg, _, _ := config.LoadUsable(p, text, config.Options{})
			out = append(out, cfg)
		}
	}
	return out
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// PostmortemFrom builds a report straight from a data directory's store
// and configurations, the shared one and the site's own (the command line,
// with the server running or not).
func PostmortemFrom(st *store.Store, id int64, lang string, loc *time.Location, cfgs ...*config.Config) (*postmortem.Report, error) {
	if lang == "" {
		lang, _ = st.Setting("message_lang")
	}
	if lang == "" {
		lang = "en"
	}
	mon := ""
	if inc, err := st.Incident(id); err == nil && inc != nil {
		mon = inc.Monitor
	}
	return postmortem.Build(st, id, postmortem.Options{Lang: lang, Location: loc, Now: time.Now(), Coverage: CoverageOf(mon, cfgs...)})
}
