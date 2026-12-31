package apps_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/apps/appstest"
	kstore "github.com/Phuzle/ferrybox/internal/keys/store"
)

func mk(t *testing.T) (*apps.Store, int64) {
	st := appstest.Store(t)
	a, err := st.CreateApp(context.Background(), apps.App{Name: "shop", Services: []apps.Service{{Name: "web", Kind: apps.KindWeb, Port: 80}}}, "h1")
	if err != nil {
		t.Fatal(err)
	}
	return st, a.Environments[0].ID
}

func TestLeadSumRoundTrip(t *testing.T) {
	st, env := mk(t)
	in := apps.Version{Compose: "x", Services: []apps.Service{{Name: "web", Kind: apps.KindWeb, Containers: []apps.Container{{}}}}}
	v, err := st.AddVersion(context.Background(), env, in)
	if err != nil {
		t.Fatal(err)
	}
	sum, code := apps.VersionSums(v)
	if sum != v.Sum || code != v.CodeSum {
		t.Errorf("read back gives another sum: %s %s", sum, v.Sum)
	}
	w, _ := st.AddVersion(context.Background(), env, v)
	if w.Number != v.Number {
		t.Errorf("same version stored again as %d", w.Number)
	}
	if in.Services[0].Containers == nil {
		t.Error("AddVersion changed the caller's services")
	}
}

func TestLeadPlainBecomesSecret(t *testing.T) {
	st, env := mk(t)
	ctx := context.Background()
	r, _ := st.SaveVariables(ctx, env, 0, []apps.VariableChange{{Name: "TOKEN", Value: "hunter-two"}})
	if _, err := st.SaveVariables(ctx, env, r, []apps.VariableChange{{Name: "TOKEN", Value: "hunter-two", Secret: true}}); err != nil {
		t.Fatal(err)
	}
	h, _ := st.VariableHistory(ctx, env)
	b, _ := json.Marshal(h)
	if strings.Contains(string(b), "hunter-two") {
		t.Error("history gives the value of a variable that is secret now")
	}
}

type slow struct {
	kstore.Store
	in, out chan struct{}
}

func (s slow) Put(id string, b []byte) error { close(s.in); <-s.out; return s.Store.Put(id, b) }

func TestLeadPutHoldsDatabase(t *testing.T) {
	st, env := mk(t)
	ctx := context.Background()
	sl := slow{st.Secrets, make(chan struct{}), make(chan struct{})}
	st.Secrets = sl
	done := make(chan error, 1)
	go func() {
		_, err := st.SaveVariables(ctx, env, 0, []apps.VariableChange{{Name: "A", Value: "b", Secret: true}})
		done <- err
	}()
	<-sl.in
	c, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	t0 := time.Now()
	_, rerr := st.Apps(c, "")
	t.Logf("read while the secret store waits: %v after %v", rerr, time.Since(t0).Round(time.Millisecond))
	t0 = time.Now()
	err := st.UpdateApp(c, apps.App{Name: "shop", Title: "x"})
	if err != nil {
		t.Errorf("another write while the secret store waits: %v after %v", err, time.Since(t0).Round(time.Millisecond))
	}
	close(sl.out)
	<-done
}

func TestLeadStaleCert(t *testing.T) {
	st, env := mk(t)
	ctx := context.Background()
	st.AddDomain(ctx, env, apps.Domain{Name: "a.example.com", Service: "web"})
	st.SaveCertificate(ctx, apps.Certificate{Domain: "a.example.com", NotBefore: time.Now(), NotAfter: time.Now()})
	st.DeleteDomain(ctx, "a.example.com")
	st.AddDomain(ctx, env, apps.Domain{Name: "a.example.com", Service: "web"})
	e, _ := st.Environment(ctx, "shop", "production")
	if e.Domains[0].Cert != nil {
		t.Error("a domain added again has the old certificate")
	}
}
