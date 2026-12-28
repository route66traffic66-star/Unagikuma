package server

import (
	"net/http"
	"sort"

	"github.com/githubflyideas/unagikuma/internal/config"
	"github.com/githubflyideas/unagikuma/internal/probe"
)

// scriptCell is one EXEC check's script on one node.
type scriptCell struct {
	Node  string `json:"node"`
	State string `json:"state"` // ok | missing | not_executable | differs | offline
	Hash  string `json:"hash,omitempty"`
}

type scriptCheck struct {
	Monitor string       `json:"monitor"`
	Plugin  string       `json:"plugin"`
	Area    string       `json:"area,omitempty"`
	Paused  bool         `json:"paused"`
	Problem bool         `json:"problem"` // a node that should run it cannot
	Nodes   []scriptCell `json:"nodes"`
}

type nodeScripts struct {
	Node    string         `json:"node"`
	Local   bool           `json:"local"`
	Online  bool           `json:"online"`
	Scripts []probe.Script `json:"scripts"`
}

// scriptInventory is what this site knows of each node's scripts: its own,
// read here, and — on the master — what each agent last reported. A member
// is told nothing of the other nodes' scripts (agents report to the
// master), so its inventory is this node alone, under its own name: the
// master's name on a member would credit the master with this machine's
// scripts and leave this machine out of its own report.
func (s *Server) scriptInventory() (self string, inv map[string]nodeScripts, order []string) {
	cfg := s.app.EffectiveConfig()
	self = s.app.SiteName()
	if self == "" {
		self = cfg.MName
	}
	if self == "" {
		self = "local"
	}
	inv = map[string]nodeScripts{self: {Node: self, Local: true, Online: true, Scripts: probe.Scripts()}}
	order = []string{self}
	if s.app.IsMember() {
		return self, inv, order
	}
	for _, n := range s.app.Engine().Nodes() {
		if n.Node == self {
			continue
		}
		inv[n.Node] = nodeScripts{Node: n.Node, Online: n.Online, Scripts: n.Scripts}
		order = append(order, n.Node)
	}
	return self, inv, order
}

// scriptCells judges one plugin on the given nodes (empty: every probing
// node this site knows of). An offline node's last report is stale: its
// cell stays "offline" whatever that report held, since whether the
// script is there now is unknown.
func (s *Server) scriptCells(plugin string, nodes []string, self string, inv map[string]nodeScripts, order []string) ([]scriptCell, bool) {
	cfg := s.app.EffectiveConfig()
	if len(nodes) == 0 {
		for _, n := range order {
			if nd := cfg.FindNode(n); nd != nil && !nd.Probe {
				continue
			}
			nodes = append(nodes, n)
		}
		if len(nodes) == 0 {
			nodes = []string{self}
		}
	}
	if s.app.IsMember() {
		// Only this node's scripts are known here (see scriptInventory):
		// a check that does not run here has no cell, not a borrowed one.
		var kept []string
		for _, n := range nodes {
			if n == self {
				kept = append(kept, n)
			}
		}
		nodes = kept
	}
	problem := false
	hashes := map[string]int{}
	var cells []scriptCell
	for _, n := range nodes {
		ns, known := inv[n]
		if !known {
			ns = inv[self] // a name the engine does not track runs here
		}
		cell := scriptCell{Node: n, State: "missing"}
		if !ns.Online {
			cell.State = "offline"
		}
		for _, sc := range ns.Scripts {
			if sc.Name != plugin {
				continue
			}
			cell.Hash = sc.Hash
			if !ns.Online {
				continue // stale: last known, not known now
			}
			cell.State = "ok"
			if !sc.Exec {
				cell.State = "not_executable"
			}
			hashes[sc.Hash]++
		}
		if cell.State == "missing" || cell.State == "not_executable" {
			problem = true
		}
		cells = append(cells, cell)
	}
	if len(hashes) > 1 {
		// Not the version most nodes run.
		best, bestN := "", 0
		for h, n := range hashes {
			if n > bestN || (n == bestN && h < best) {
				best, bestN = h, n
			}
		}
		for i := range cells {
			if cells[i].State == "ok" && cells[i].Hash != best {
				cells[i].State = "differs"
			}
		}
	}
	if cells == nil {
		cells = []scriptCell{}
	}
	return cells, problem
}

// scriptReport compares every EXEC check with the scripts each node that
// runs it reported. Scripts are copied to each node by its administrator;
// this is where a node that lacks one, or has another version, shows.
// This site's own EXEC checks are in it too: they run here, so their
// script must be here.
func (s *Server) scriptReport() ([]scriptCheck, []nodeScripts, int) {
	cfg := s.app.EffectiveConfig()
	self, inv, order := s.scriptInventory()
	var checks []scriptCheck
	problems := 0
	add := func(m *config.Monitor, nodes []string) {
		c := scriptCheck{Monitor: m.Name, Plugin: probe.PluginOf(m.Target, m.Opts), Area: m.Area, Paused: s.app.EffectivelyPaused(m.Name)}
		c.Nodes, c.Problem = s.scriptCells(c.Plugin, nodes, self, inv, order)
		if c.Problem && !c.Paused {
			problems++
		}
		checks = append(checks, c)
	}
	for _, m := range cfg.Monitors {
		if m.Type == "EXEC" {
			add(m, m.Nodes)
		}
	}
	if lc := s.app.SiteLocalConfig(); lc != nil {
		for _, m := range lc.Monitors {
			if m.Type == "EXEC" && cfg.FindMonitor(m.Name) == nil {
				add(m, []string{self})
			}
		}
	}
	sort.Slice(checks, func(i, j int) bool {
		if checks[i].Problem != checks[j].Problem {
			return checks[i].Problem
		}
		return checks[i].Monitor < checks[j].Monitor
	})
	var nodes []nodeScripts
	for _, n := range order {
		ns := inv[n]
		if ns.Scripts == nil {
			ns.Scripts = []probe.Script{}
		}
		nodes = append(nodes, ns)
	}
	return checks, nodes, problems
}

func (s *Server) scripts(w http.ResponseWriter, r *http.Request) (any, error) {
	checks, nodes, problems := s.scriptReport()
	if checks == nil {
		checks = []scriptCheck{}
	}
	return map[string]any{"dirs": probe.PluginDirs(), "checks": checks, "nodes": nodes, "problems": problems}, nil
}

// badCells are the cells that refuse an enable: a node that cannot run
// the script, or is offline so whether it has it is unknown.
func badCells(cells []scriptCell) []scriptCell {
	var bad []scriptCell
	for _, n := range cells {
		if n.State == "missing" || n.State == "not_executable" || n.State == "offline" {
			bad = append(bad, n)
		}
	}
	return bad
}

// scriptProblems says which nodes cannot run a monitor's script, or
// are offline so whether they have it is unknown: enabling refuses
// either way unless forced. Enabling where the shared configuration
// cannot be written (a member, a superseded master) runs the check on
// this site only, so only this node's script can refuse it: another
// node's missing script, or a peer this site cannot even see, is not
// this site's to answer for.
func (s *Server) scriptProblems(name string) []scriptCell {
	checks, _, _ := s.scriptReport()
	for _, c := range checks {
		if c.Monitor != name {
			continue
		}
		bad := badCells(c.Nodes)
		if s.app.ConfigAuthority() {
			return bad
		}
		self, _, _ := s.scriptInventory() // the name the cells were judged under
		kept := bad[:0]
		for _, n := range bad {
			if n.Node == self {
				kept = append(kept, n)
			}
		}
		return kept
	}
	return nil
}

// scriptProblemsFor is scriptProblems for a monitor as it would be after
// an edit, before the edit is saved.
func (s *Server) scriptProblemsFor(m *config.Monitor, siteLocal bool) []scriptCell {
	self, inv, order := s.scriptInventory()
	nodes := m.Nodes
	if siteLocal {
		nodes = []string{self}
	}
	cells, _ := s.scriptCells(probe.PluginOf(m.Target, m.Opts), nodes, self, inv, order)
	bad := badCells(cells)
	if siteLocal || s.app.ConfigAuthority() {
		return bad
	}
	kept := bad[:0]
	for _, n := range bad {
		if n.Node == self {
			kept = append(kept, n)
		}
	}
	return kept
}

// scriptCount is the number of enabled script checks some node cannot
// run, for the warning badge.
func (s *Server) scriptCount() int {
	_, _, n := s.scriptReport()
	return n
}
