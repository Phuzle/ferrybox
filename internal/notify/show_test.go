package notify

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/notify/notifier"
)

func TestShow(t *testing.T) {
	e := newEnv(t)
	server := httptest.NewServer(api.NewHTTPHandler(testHost{}, e.s.Routes()...))
	defer server.Close()
	socket := httptest.NewServer(api.NewHandler(testHost{}, e.s.Routes()...))
	defer socket.Close()
	srv := server.URL
	type answer struct {
		tab  notifier.Tab
		took time.Duration
	}
	click := func(body string) <-chan answer {
		c := make(chan answer, 1)
		go func() {
			began := time.Now()
			var a answer
			resp, err := http.Post(socket.URL+"/v1/tabs/show", "application/json", strings.NewReader(body))
			if err == nil {
				json.NewDecoder(resp.Body).Decode(&a.tab)
				resp.Body.Close()
			}
			a.took = time.Since(began)
			c <- a
		}()
		return c
	}
	take := func(id, origin, url string) int {
		r, _ := http.NewRequest("POST", srv+"/v1/tabs/show/"+id, strings.NewReader(`{"url": "`+url+`"}`))
		r.Header.Set("Origin", origin)
		resp, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	if resp, _ := req(t, "POST", socket.URL+"/v1/tabs/show", `{"path": "https://example.com/"}`); resp.StatusCode != 400 {
		t.Errorf("a page elsewhere: %d", resp.StatusCode)
	}

	// Nobody has the dashboard open: no waiting.
	if a := <-click(`{"path": "/alerts/now"}`); a.tab.URL != "" || a.took > showFor/2 {
		t.Errorf("no tab: %+v", a)
	}

	r1, one := openStream(t, srv)
	defer r1.Body.Close()
	r2, two := openStream(t, srv)
	defer r2.Body.Close()
	next := func(lines <-chan string) (s Show) {
		waitLine(t, lines, "event: show")
		if err := json.Unmarshal([]byte(strings.TrimPrefix(waitLine(t, lines, "data: "), "data: ")), &s); err != nil {
			t.Fatal(err)
		}
		return s
	}

	// Every tab is asked, and the first that answers has it.
	c := click(`{"path": "/alerts/docker%3A%3A8?x=1"}`)
	s := next(one)
	if next(two) != s || s.Path != "/alerts/docker%3A%3A8?x=1" || s.Stay || len(s.ID) < 20 {
		t.Fatalf("%+v", s)
	}
	const at = "http://localhost:7319/alerts/docker%3A%3A8?x=1"
	if code := take(s.ID, "http://127.0.0.1:7319", at); code != 400 {
		t.Errorf("another tab's address: %d", code)
	}
	if a, b := take(s.ID, "http://localhost:7319", at), take(s.ID, "http://localhost:7319", at); a != 204 || b != 409 {
		t.Errorf("answers: %d, then %d", a, b)
	}
	if a := <-c; a.tab.URL != at {
		t.Errorf("the click got %+v", a)
	}

	// Busy tabs say nothing, and an answer that comes too late gets nothing.
	c = click(`{"path": "/", "stay": true}`)
	if s = next(one); !s.Stay {
		t.Errorf("%+v", s)
	}
	if a := <-c; a.tab.URL != "" || a.took < showFor/2 {
		t.Errorf("busy: %+v", a)
	}
	if code := take(s.ID, "http://localhost:7319", at); code != 409 {
		t.Errorf("late: %d", code)
	}
}
