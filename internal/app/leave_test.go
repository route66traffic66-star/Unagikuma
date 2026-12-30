package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/githubflyideas/unagikuma/internal/cluster"
	"github.com/githubflyideas/unagikuma/internal/config"
)

// aMaster is a master other servers join over the network.
func aMaster(t *testing.T) (*App, *httptest.Server) {
	t.Helper()
	m := newNodeApp(t, nodeConfig(0))
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+cluster.JoinPath, func(w http.ResponseWriter, r *http.Request) {
		var req cluster.JoinRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		resp, err := m.AcceptJoin(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		_ = json.NewEncoder(w).Encode(resp)
	})
	mux.HandleFunc("GET "+cluster.ReachPath, m.ServeReach)
	srv := trustedReachServer(t, m, mux)
	t.Cleanup(srv.Close)
	return m, srv
}

func joinAs(t *testing.T, a, m *App, srv *httptest.Server, node string) {
	t.Helper()
	code, _, err := m.CreateJoinCode(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := a.JoinCluster(context.Background(), JoinOptions{Code: code, Node: node, Author: "test"})
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the join never ends")
	}
}

// A server that already runs a master's configuration by itself joins (the
// master that was replaced and follows, a node that left and comes back):
// applying the emptied configuration asks for the member's name, and must
// not wait for the join that applies it.
func TestJoinWhileRunningACopyOfTheMaster(t *testing.T) {
	m, srv := aMaster(t)
	a := newNodeApp(t, nodeConfig(1))
	_, cfg, _, _ := config.LoadUsable("master.conf", []byte(nodeConfig(1)), a.validators())
	a.replica.mu.Lock()
	a.replica.cfg, a.replica.local = cfg, true
	a.replica.mu.Unlock()
	joinAs(t, a, m, srv, "b")
	if st := a.Agent(); st.Member == nil || st.Member.Node != "b" {
		t.Fatalf("not a member: %+v", st.Member)
	}
}

// While a join waits for a master that does not answer, everything that
// asks who this server is still gets its answer.
func TestAJoinThatWaitsHoldsNobodyUp(t *testing.T) {
	a := newNodeApp(t, nodeConfig(0))
	entered, release := make(chan struct{}), make(chan struct{})
	srv := trustedReachServer(t, a, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		close(entered)
		<-release
	}))
	defer srv.Close()
	defer close(release)
	code := cluster.EncodeJoin(cluster.JoinInfo{Server: srv.URL, Fingerprint: a.pki.Fingerprint(), Code: "x", Expires: time.Now().Add(time.Hour)})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go a.JoinCluster(ctx, JoinOptions{Code: code, Node: "b"})
	<-entered
	answered := make(chan struct{})
	go func() { a.Agent(); a.nodeName(); a.ReplicaStatus(); close(answered) }()
	select {
	case <-answered:
	case <-time.After(5 * time.Second):
		t.Fatal("the name of this server waits for the join")
	}
}

// A replaced master that follows the new one and then leaves is a server
// of its own: it may be edited, and nothing brings it back.
func TestAReplacedMasterThatLeavesStaysOut(t *testing.T) {
	m, srv := aMaster(t)
	a, _, _, dir := newApp(t, testConfig+"b IN NODE \"b\"\n")
	defer a.Store().Close()
	a.supersede(3, "b")
	if err := a.useReplica([]byte(testConfig), time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{pendingRejoinFile, previousFile} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(`["`+srv.URL+`"]`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	joinAs(t, a, m, srv, "a")
	if err := a.LeaveCluster(); err != nil {
		t.Fatal(err)
	}
	if s := a.SupersededBy(); s != nil || a.isMember() || !a.ConfigAuthority() {
		t.Fatalf("still of the cluster: superseded %+v, member %v", s, a.isMember())
	}
	for _, f := range []string{pendingRejoinFile, previousFile, agentFile, agentTokenFile} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			t.Errorf("%s stays", f)
		}
	}
	if _, local := a.localEngineConfig(); local {
		t.Error("it goes on with the master's checks")
	}
	a.watchSupersededRejoin()
	if a.isMember() {
		t.Fatal("it is back in the cluster by itself")
	}
	if _, err := a.EditConfig("test", "", func(f *config.File) error {
		return f.UpsertRecord(config.RecordSpec{Name: "mine", Type: "HTTP", Target: "https://example.com"})
	}); err != nil {
		t.Fatalf("its own configuration cannot be edited: %v", err)
	}
	if a.Config().Config.FindMonitor("mine") == nil {
		t.Fatal("the monitor added after leaving is not there")
	}
}

// A node that left takes no part in the cluster: the master there is not a
// second one of its own, and it answers the others as no node of theirs.
func TestANodeThatLeftIsNobodysSecondMaster(t *testing.T) {
	m, srv := aMaster(t)
	b := newNodeApp(t, nodeConfig(0))
	addr := strings.TrimPrefix(srv.URL, "https://")
	joinAs(t, b, m, srv, "zz")
	b.rememberReachKey(m.ReachKey())
	_ = writeFileAtomic(b.dataPath(peersFile), mustJSON([]string{addr}), 0o600)
	_ = writeFileAtomic(b.dataPath(peerIdentityFile), mustJSON([]cluster.PeerAddr{{Addr: addr, Fingerprint: m.pki.Fingerprint()}}), 0o600)
	// The former master is one of a higher term.
	if err := os.WriteFile(m.dataPath(termFile), []byte("5\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	proof := cluster.SignReach(m.ReachKey(), "n1", b.now())
	if err := b.LeaveCluster(); err != nil {
		t.Fatal(err)
	}
	b.watchForeignMasters()
	b.probeForeignMastersAtStart()
	if s := b.SupersededBy(); s != nil {
		t.Fatalf("it gave way to its former master: %+v", s)
	}
	req := httptest.NewRequest(http.MethodGet, cluster.ReachPath, nil)
	req.Header.Set(cluster.ReachHeader, proof)
	w := httptest.NewRecorder()
	b.ServeReach(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("it answers the cluster it left: %d %s", w.Code, w.Body)
	}
	// Another cluster starts afresh.
	joinAs(t, b, m, srv, "zz2")
	if _, err := os.Stat(b.dataPath(peersFile)); err == nil {
		t.Error("the peers of the former cluster stay")
	}
}
