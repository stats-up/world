package deploy

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"world/internal/config"
	"world/internal/store"
)

func queueEngine(t *testing.T, sites int) (*Engine, *store.Store, []int64) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	var ids []int64
	for i := range sites {
		id, err := st.CreateSite(&store.Site{Name: fmt.Sprintf("s%d", i), RepoURL: "https://x/y.git", Branch: "main", Kind: store.KindStatic})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return New(config.Config{DataDir: dir}, st, nil, nil), st, ids
}

func recv(t *testing.T, ch chan job) job {
	t.Helper()
	select {
	case j := <-ch:
		return j
	case <-time.After(5 * time.Second):
		t.Fatal("el deploy siguiente no empezó")
		return job{}
	}
}

func TestQueueOneAtATime(t *testing.T) {
	e, st, sites := queueEngine(t, 3)
	started, finish := make(chan job), make(chan struct{})
	e.runJob = func(j job) {
		st.StartDeployment(j.deployID)
		started <- j
		<-finish
		st.FinishDeployment(j.deployID, store.DeploySuccess, "", "")
	}
	var deps []int64
	for _, s := range sites {
		id, err := e.Start(s, store.SourceManual)
		if err != nil {
			t.Fatal(err)
		}
		deps = append(deps, id)
	}
	if j := recv(t, started); j.deployID != deps[0] {
		t.Fatalf("empezó #%d, want #%d", j.deployID, deps[0])
	}
	if _, err := e.Start(sites[2], store.SourceManual); err != ErrBusy {
		t.Errorf("un sitio en cola debe rechazar otro deploy: %v", err)
	}
	if a, b, c := e.Ahead(deps[0]), e.Ahead(deps[1]), e.Ahead(deps[2]); a != 0 || b != 1 || c != 2 {
		t.Errorf("Ahead = %d, %d, %d", a, b, c)
	}
	select {
	case j := <-started:
		t.Fatalf("#%d empezó sin esperar su turno", j.deployID)
	case <-time.After(50 * time.Millisecond):
	}
	if d, _ := st.Deployment(deps[1]); !d.Queued() || !d.Running() {
		t.Errorf("#%d: estado %q", d.ID, d.Status)
	}
	for _, want := range deps[1:] {
		finish <- struct{}{}
		if j := recv(t, started); j.deployID != want {
			t.Fatalf("empezó #%d, want #%d", j.deployID, want)
		}
	}
	finish <- struct{}{}
}

func TestQueueResume(t *testing.T) {
	e, st, sites := queueEngine(t, 3)
	started, finish := make(chan job, 3), make(chan struct{})
	e.runJob = func(j job) { st.StartDeployment(j.deployID); started <- j; <-finish }
	first, _ := e.Start(sites[0], store.SourceManual)
	second, _ := e.Start(sites[1], store.SourceAuto)
	renamed, _ := e.Rename(sites[2], "otro")
	recv(t, started)

	// El panel se cierra: el que corría muere y nadie toma el siguiente.
	e.Stop()
	close(finish)
	time.Sleep(50 * time.Millisecond)
	if len(started) != 0 {
		t.Fatal("tras Stop no debe empezar otro deploy")
	}

	// Arranque siguiente.
	st.FailInterrupted()
	e2 := New(e.cfg, st, nil, nil)
	again := make(chan job, 3)
	e2.runJob = func(j job) { again <- j }
	if err := e2.Resume(); err != nil {
		t.Fatal(err)
	}
	if j := recv(t, again); j.deployID != second {
		t.Errorf("retomó #%d, want #%d", j.deployID, second)
	}
	for _, id := range []int64{first, renamed} {
		if d, _ := st.Deployment(id); d.Status != store.DeployFailed {
			t.Errorf("#%d: estado %q", id, d.Status)
		}
	}
}
