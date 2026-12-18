// Package webtest signs tests in to a daemon's dashboard.
package webtest

import (
	"context"
	"database/sql"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/web"
)

// Password is the dashboard password SignIn sets.
const Password = "test password"

// SignIn sets the dashboard password in db and returns a client signed in
// to the daemon's HTTP address addr (host:port). Its idle connections are
// closed when the test ends.
func SignIn(t testing.TB, db *sql.DB, addr string) *http.Client {
	t.Helper()
	if err := web.NewAuth(db).SetPassword(context.Background(), Password); err != nil {
		t.Fatal(err)
	}
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, Transport: &http.Transport{}}
	t.Cleanup(c.CloseIdleConnections)
	resp, err := c.Post("http://"+addr+"/v1/auth/login", "application/json", strings.NewReader(`{"password":"`+Password+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("dashboard sign-in: %s", resp.Status)
	}
	return c
}
