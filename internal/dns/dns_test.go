package dns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/apps/proxy"
)

// both runs a test at each provider, with records of other things around the
// ones it changes.
func both(t *testing.T, f func(t *testing.T, r *rig, zone, domain string)) {
	for _, kind := range []string{KindCloudflare, KindRoute53} {
		t.Run(kind, func(t *testing.T) {
			r := newRig(t)
			r.cf.add("example.test", "NS", "ns-1.example.net")
			r.cf.add("example.test", "MX", "mail.example.test", "priority", 10, "comment", "do not touch", "tags", []any{"team:mail"})
			r.cf.add("example.test", "TXT", `"v=spf1 -all"`, "ttl", 1)
			r.cf.add("shop.example.test", "A", "192.0.2.1", "comment", "the shop", "tags", []any{"team:shop"})
			r.cf.add("shop.example.test", "A", "192.0.2.2")
			r.cf.add("www.example.test", "CNAME", "shop.example.test", "proxied", true, "ttl", 1)
			r.cf.add("mail.example.test", "MX", "a.example.net", "priority", 5)
			r.cf.add("mail.example.test", "TXT", "hello")
			r.editAWS(func(s *awsState) {
				s.Records = append(s.Records, set("example.org.", "MX", 300, "10 mail.example.org."), set("example.org.", "TXT", 300, `"v=spf1 -all" "x\052y"`),
					set("shop.example.org.", "A", 300, "192.0.2.1", "192.0.2.2"), set("www.example.org.", "CNAME", 300, "Shop.Example.org."),
					set("mail.example.org.", "MX", 300, "5 a.example.net."), set("mail.example.org.", "TXT", 300, `"hello"`),
					map[string]any{"Name": "cdn.example.org.", "Type": "A", "AliasTarget": map[string]any{"HostedZoneId": "Z2", "DNSName": "d1.example.net.", "EvaluateTargetHealth": false}})
			})
			f(t, r, r.connect(kind), map[string]string{KindCloudflare: "example.test", KindRoute53: "example.org"}[kind])
		})
	}
}

// how makes the provider's next writes go wrong.
func (r *rig) how(how string) {
	r.cf.how = how
	r.editAWS(func(s *awsState) { s.How = how })
}

// Making, changing and deleting a record, and going back each time, leaves
// every other record byte for byte as it was; and an undo gives back just
// what was there.
func TestOthersStay(t *testing.T) {
	both(t, func(t *testing.T, r *rig, zone, dom string) {
		shop := "shop." + dom
		others, all := r.everything(shop), r.everything("")
		same := func(when string) {
			t.Helper()
			if got := r.everything(shop); got != others {
				t.Fatalf("after %s the other records differ:\n%s\n%s", when, others, got)
			}
		}
		undo := func(c Change) Change {
			t.Helper()
			a, _ := r.yes(fmt.Sprintf("/v1/dns/changes/%d/undo", c.ID), nil)
			return r.done(a)
		}
		was := r.at(zone, shop, "A")
		if was == nil || !slices.Equal(was.Values, []string{"192.0.2.1", "192.0.2.2"}) || was.Ours {
			t.Fatalf("%+v", was)
		}
		c := r.do(zone, change(was, rec(shop, "A", 600, "192.0.2.2", "192.0.2.9")))
		same("a change")
		if now := r.at(zone, shop, "A"); !slices.Equal(now.Values, []string{"192.0.2.2", "192.0.2.9"}) || now.TTL != 600 || now.Ours {
			t.Errorf("changed: %+v", now)
		}
		u := undo(c)
		same("its undo")
		if now := r.at(zone, shop, "A"); !like(*now, *was) {
			t.Errorf("undone: %+v", now)
		}
		// The undo can be undone, and that too.
		undo(undo(u))
		same("undo of an undo")

		d := r.do(zone, change(r.at(zone, shop, "A"), nil))
		same("a delete")
		if r.at(zone, shop, "A") != nil {
			t.Error("still there")
		}
		undo(d)
		same("undo of the delete")
		if now := r.at(zone, shop, "A"); now == nil || !like(*now, *was) || now.Ours {
			t.Errorf("back: %+v", now)
		}
		// At Cloudflare the comment and tags are back too.
		for _, e := range r.cf.records[cfZone] {
			if e["name"] == shop && e["content"] == "192.0.2.1" && (e["comment"] != "the shop" || fmt.Sprint(e["tags"]) != "[team:shop]") {
				t.Errorf("comment and tags are gone: %v", e)
			}
		}

		n := r.do(zone, change(nil, rec("new."+dom, "A", 300, "192.0.2.7")))
		if now := r.at(zone, "new."+dom, "A"); now == nil || !now.Ours {
			t.Errorf("made: %+v", now)
		}
		undo(n)
		if r.at(zone, "new."+dom, "A") != nil {
			t.Error("the undo of making it left it")
		}
		_ = all
	})
}

// What Route 53 had is written back in Route 53's own words.
func TestRoute53Exactly(t *testing.T) {
	both(t, func(t *testing.T, r *rig, zone, dom string) {
		if dom != "example.org" {
			return
		}
		before := readAWS(r.awsDir).Records
		c := r.do(zone, change(r.at(zone, dom, "TXT"), rec(dom, "TXT", 300, `v=spf1 -allx*y`, `it's "q" \ `+strings.Repeat("a", 300))))
		a, asked := r.yes(fmt.Sprintf("/v1/dns/changes/%d/undo", c.ID), nil)
		r.done(a)
		if asked != 2 {
			t.Errorf("undo of a TXT asked %d times", asked)
		}
		index := func(rs []map[string]any, typ string) string {
			for _, x := range rs {
				if x["Name"] == "example.org." && x["Type"] == typ {
					b, _ := json.Marshal(x)
					return string(b)
				}
			}
			return ""
		}
		if a, b := index(before, "TXT"), index(readAWS(r.awsDir).Records, "TXT"); a != b {
			t.Errorf("not exactly back:\n%s\n%s", a, b)
		}
		// A value that stays keeps its form.
		r.do(zone, change(r.at(zone, dom, "TXT"), rec(dom, "TXT", 600, `v=spf1 -allx*y`, "more")))
		if got := index(readAWS(r.awsDir).Records, "TXT"); !strings.Contains(got, `\"v=spf1 -all\" \"x\\052y\"`) {
			t.Errorf("the value that stays was written anew: %s", got)
		}
		r.do(zone, change(nil, rec("*."+dom, "A", 300, "192.0.2.7")))
		if got := r.at(zone, "*."+dom, "A"); got == nil || got.ReadOnly != "" {
			t.Errorf("wildcard: %+v", got)
		}
	})
}

// Where something is, making a record is refused and nothing is written:
// when it was there before, and when it came after the last look.
func TestNeverUpsert(t *testing.T) {
	both(t, func(t *testing.T, r *rig, zone, dom string) {
		path := "/v1/dns/zones/" + zone + "/changes"
		before := r.everything("")
		for _, w := range []map[string]any{
			rec("shop."+dom, "A", 300, "192.0.2.7"), rec("shop."+dom, "CNAME", 300, "x.example.net"), rec("www."+dom, "A", 300, "192.0.2.7"),
			rec("www."+dom, "TXT", 300, "x"), rec("mail."+dom, "TXT", 300, "x"),
		} {
			if a, _ := r.yes(path, change(nil, w)); a.status != 409 || a.str("code") != "exists" {
				t.Errorf("%v: %d %s", w, a.status, a.body)
			}
		}
		if r.writes() != 0 || r.everything("") != before {
			t.Error("something was written")
		}
		if s := r.cf.Server.URL; s == "" || strings.Contains(r.awsLog(), "UPSERT") {
			t.Error("UPSERT")
		}
		// It comes between the question and the yes.
		body := change(nil, rec("late."+dom, "A", 300, "192.0.2.7"))
		ask := r.call("POST", path, body)
		r.cf.add("late."+dom, "A", "192.0.2.99")
		r.editAWS(func(s *awsState) { s.Records = append(s.Records, set("late."+dom+".", "A", 60, "192.0.2.99")) })
		if a := r.call("POST", path+"?confirm="+ask.str("confirm"), body); a.str("code") != "exists" {
			t.Errorf("%d %s", a.status, a.body)
		}
		if r.writes() != 0 {
			t.Error("a write was sent")
		}
	})
}

// A change planned on something else than what is there writes nothing:
// changed before the plan, after the question, and (Route 53) after the last
// look.
func TestChangedInBetween(t *testing.T) {
	both(t, func(t *testing.T, r *rig, zone, dom string) {
		path := "/v1/dns/zones/" + zone + "/changes"
		shop := "shop." + dom
		was := r.at(zone, shop, "A")
		edit := func(ttl int) {
			for _, e := range r.cf.records[cfZone] {
				if e["name"] == shop {
					e["ttl"] = ttl
				}
			}
			r.editAWS(func(s *awsState) {
				for _, e := range s.Records {
					if e["Name"] == shop+"." {
						e["TTL"] = ttl
					}
				}
			})
		}
		edit(120)
		for _, want := range []map[string]any{rec(shop, "A", 300, "192.0.2.7"), nil, rec(shop, "CNAME", 300, "x.example.net")} {
			if a, _ := r.yes(path, change(was, want)); a.status != 409 || a.str("code") != "changed" {
				t.Errorf("%v: %d %s", want, a.status, a.body)
			}
		}
		was = r.at(zone, shop, "A")
		body := change(was, rec(shop, "A", 300, "192.0.2.7"))
		ask := r.call("POST", path, body)
		edit(130)
		if a := r.call("POST", path+"?confirm="+ask.str("confirm"), body); a.str("code") != "changed" {
			t.Errorf("after the question: %d %s", a.status, a.body)
		}
		if r.writes() != 0 {
			t.Fatal("a write was sent")
		}
		// A change without saying what was there.
		if a, _ := r.yes(path, map[string]any{"was": map[string]any{"name": shop, "type": "A"}, "want": rec(shop, "A", 300, "192.0.2.7")}); a.status != 400 {
			t.Errorf("no sum: %d %s", a.status, a.body)
		}
		// An undo when someone changed the record since.
		c := r.do(zone, change(r.at(zone, shop, "A"), rec(shop, "A", 300, "192.0.2.7")))
		edit(140)
		if a, _ := r.yes(fmt.Sprintf("/v1/dns/changes/%d/undo", c.ID), nil); a.str("code") != "changed" {
			t.Errorf("undo: %d %s", a.status, a.body)
		}
		if r.writes() != 1 {
			t.Error("the undo was sent")
		}
	})
}

// The provider part itself compares once more: what differs from the plan
// is refused there too, whoever calls it.
func TestProviderCompares(t *testing.T) {
	both(t, func(t *testing.T, r *rig, zone, dom string) {
		ctx := context.Background()
		_, p, z, err := r.s.zone(ctx, zone)
		if err != nil {
			t.Fatal(err)
		}
		shop := *r.at(zone, "shop."+dom, "A")
		old := shop
		old.Sum = "other"
		want := apps.Record{Name: shop.Name, Type: "A", TTL: 300, Values: []string{"192.0.2.7"}}
		if err := p.Set(ctx, z, nil, want); !errors.Is(err, apps.ErrExists) {
			t.Errorf("set: %v", err)
		}
		if err := p.Set(ctx, z, &old, want); !errors.Is(err, apps.ErrChanged) {
			t.Errorf("set: %v", err)
		}
		if err := p.Delete(ctx, z, old); !errors.Is(err, apps.ErrChanged) {
			t.Errorf("delete: %v", err)
		}
		for _, x := range []apps.Record{{Name: dom, Type: "NS", Values: []string{"ns.example.net"}, TTL: 300}, {Name: dom, Type: "SOA"}, {Name: strings.ToUpper(dom) + ".", Type: "ns"}} {
			if err := p.Set(ctx, z, nil, x); !errors.Is(err, ErrProtected) {
				t.Errorf("%v: %v", x, err)
			}
			if err := p.Delete(ctx, z, x); !errors.Is(err, ErrProtected) {
				t.Errorf("%v: %v", x, err)
			}
		}
		if r.writes() != 0 {
			t.Error("a write was sent")
		}
	})
}

// Someone changes the record after ferrybox's last look, in the moment
// before the write. Route 53 refuses it; at Cloudflare it is seen after.
func TestChangedAtTheLastMoment(t *testing.T) {
	r := newRig(t)
	zone := r.connect(KindRoute53)
	r.editAWS(func(s *awsState) { s.Records = append(s.Records, set("shop.example.org.", "A", 300, "192.0.2.1")) })
	was := r.at(zone, "shop.example.org", "A")
	theirs := append(slices.Clone(readAWS(r.awsDir).Records[:2]), set("shop.example.org.", "A", 300, "192.0.2.50"))
	r.editAWS(func(s *awsState) { s.Change = theirs })
	a, _ := r.yes("/v1/dns/zones/"+zone+"/changes", change(was, rec("shop.example.org", "A", 300, "192.0.2.7")))
	if a.status != 502 || a.str("code") != "not_done" {
		t.Errorf("%d %s", a.status, a.body)
	}
	if now := r.at(zone, "shop.example.org", "A"); now.Values[0] != "192.0.2.50" {
		t.Errorf("their change is gone: %+v", now)
	}

	zone = r.connect(KindCloudflare)
	id := r.cf.add("shop.example.test", "A", "192.0.2.1")
	was = r.at(zone, "shop.example.test", "A")
	r.cf.before = func() { r.cf.add("shop.example.test", "A", "192.0.2.50") }
	a, _ = r.yes("/v1/dns/zones/"+zone+"/changes", change(was, rec("shop.example.test", "A", 300, "192.0.2.7")))
	if a.status != 200 || a.str("state") != StateOther || a.m["can_undo"] != false {
		t.Errorf("%d %s", a.status, a.body)
	}
	// Someone deletes the entry: the whole batch is refused.
	r.cf.before = func() { r.cf.batch(cfZone, []byte(`{"deletes":[{"id":"`+id+`"}]}`)) }
	was = r.at(zone, "shop.example.test", "A")
	a, _ = r.yes("/v1/dns/zones/"+zone+"/changes", change(was, rec("shop.example.test", "A", 300, "192.0.2.8", "192.0.2.9")))
	if a.str("code") != "not_done" || len(r.at(zone, "shop.example.test", "A").Values) != 1 {
		t.Errorf("%d %s", a.status, a.body)
	}
}

// The answer to a write is lost. Done: ferrybox sees it, and sends nothing
// again. Not (yet) there: unknown, and the name is closed, for every type,
// until it is settled.
func TestAnswerLost(t *testing.T) {
	both(t, func(t *testing.T, r *rig, zone, dom string) {
		path := "/v1/dns/zones/" + zone + "/changes"
		for i, how := range []string{"lost", "500", "408"} {
			if how != "lost" && dom == "example.org" {
				continue
			}
			r.how(how)
			before := r.writes()
			c := r.do(zone, change(nil, rec(fmt.Sprintf("lost%d.%s", i, dom), "A", 300, "192.0.2.7")))
			if c.Error != "" || r.writes() != before+1 {
				t.Errorf("%s: %+v, %d writes", how, c, r.writes()-before)
			}
			if now := r.at(zone, c.Name, "A"); now == nil || !now.Ours {
				t.Errorf("%s: made, but not ours: %+v", how, now)
			}
		}

		// A CNAME becomes an A: two types, and the answer is lost before it
		// was done.
		www := "www." + dom
		r.how("dropped")
		was := r.at(zone, www, "CNAME")
		before := r.writes()
		a, _ := r.yes(path, change(was, rec(www, "A", 300, "192.0.2.7")))
		if a.status != 200 || a.str("state") != StateUnknown || a.str("error") == "" || a.m["can_undo"] != false {
			t.Fatalf("%d %s", a.status, a.body)
		}
		if r.writes() != before+1 {
			t.Errorf("%d writes", r.writes()-before)
		}
		id := int(a.m["id"].(float64))
		r.how("")
		cname := r.at(zone, www, "CNAME")
		closed := func(when string) {
			t.Helper()
			for _, b := range []map[string]any{
				change(cname, rec(www, "A", 300, "192.0.2.7")), change(cname, nil), change(cname, rec(www, "CNAME", 300, "y.example.net")),
				change(nil, rec(www, "A", 300, "192.0.2.8")), change(nil, rec(www, "AAAA", 300, "2001:db8::1")),
			} {
				if a, _ := r.yes(path, b); a.status != 409 || a.str("code") != "unsettled" {
					t.Errorf("%s: %v: %d %s", when, b, a.status, a.body)
				}
			}
		}
		closed("unknown")
		// Another name is not closed.
		r.do(zone, change(nil, rec("free."+dom, "A", 300, "192.0.2.7")))
		check := fmt.Sprintf("/v1/dns/changes/%d/check", id)
		sent := r.writes()
		if a := r.call("POST", check, nil); a.str("state") != StateUnknown {
			t.Errorf("too soon: %s", a.body)
		}
		closed("after a look")
		r.clock = r.clock.Add(late)
		if a := r.call("POST", check, nil); a.str("state") != StateNotDone {
			t.Errorf("late: %s", a.body)
		}
		if r.writes() != sent {
			t.Error("a look wrote something")
		}
		c := r.do(zone, change(r.at(zone, www, "CNAME"), rec(www, "A", 300, "192.0.2.7")))
		if r.at(zone, www, "CNAME") != nil || r.at(zone, www, "A") == nil {
			t.Error("the CNAME did not become an A")
		}
		a, _ = r.yes(fmt.Sprintf("/v1/dns/changes/%d/undo", c.ID), nil)
		r.done(a)
		if now := r.at(zone, www, "CNAME"); now == nil || !like(*now, *was) || r.at(zone, www, "A") != nil {
			t.Errorf("not back: %+v", now)
		}
	})
}

// It arrived late: the next look finds it done.
func TestArrivesLate(t *testing.T) {
	both(t, func(t *testing.T, r *rig, zone, dom string) {
		r.how("stuck")
		name := "slow." + dom
		a, _ := r.yes("/v1/dns/zones/"+zone+"/changes", change(nil, rec(name, "A", 300, "192.0.2.7")))
		if a.status != 200 || a.str("state") != StateUnknown {
			t.Fatalf("%d %s", a.status, a.body)
		}
		r.cf.add(name, "A", "192.0.2.7")
		r.editAWS(func(s *awsState) { s.Records = append(s.Records, set(name+".", "A", 300, "192.0.2.7")) })
		b := r.call("POST", fmt.Sprintf("/v1/dns/changes/%v/check", a.m["id"]), nil)
		if b.str("state") != StateDone || b.m["can_undo"] != true || !r.at(zone, name, "A").Ours {
			t.Errorf("%s", b.body)
		}
	})
}

// Two changes of one name at once: one is done, the other is refused, and
// one write is sent.
func TestTwoAtOnce(t *testing.T) {
	both(t, func(t *testing.T, r *rig, zone, dom string) {
		path := "/v1/dns/zones/" + zone + "/changes"
		one, two := change(nil, rec("two."+dom, "A", 300, "192.0.2.7")), change(nil, rec("two."+dom, "CNAME", 300, "x.example.net"))
		a, b := r.call("POST", path, one), r.call("POST", path, two)
		got := make(chan answer, 2)
		go func() { got <- r.call("POST", path+"?confirm="+a.str("confirm"), one) }()
		go func() { got <- r.call("POST", path+"?confirm="+b.str("confirm"), two) }()
		x, y := <-got, <-got
		if x.status != 200 {
			x, y = y, x
		}
		if x.status != 200 || x.str("state") != StateDone || y.status != 409 || y.str("code") != "exists" && y.str("code") != "unsettled" {
			t.Errorf("%s\n%s", x.body, y.body)
		}
		if r.writes() != 1 {
			t.Errorf("%d writes", r.writes())
		}
	})
	// In quick succession, the first one's answer lost: the second waits.
	both(t, func(t *testing.T, r *rig, zone, dom string) {
		path := "/v1/dns/zones/" + zone + "/changes"
		one, two := change(nil, rec("two."+dom, "A", 300, "192.0.2.7")), change(nil, rec("two."+dom, "CNAME", 300, "x.example.net"))
		a, b := r.call("POST", path, one), r.call("POST", path, two)
		r.how("dropped")
		if x := r.call("POST", path+"?confirm="+a.str("confirm"), one); x.str("state") != StateUnknown {
			t.Fatalf("%s", x.body)
		}
		if y := r.call("POST", path+"?confirm="+b.str("confirm"), two); y.str("code") != "unsettled" {
			t.Errorf("%s", y.body)
		}
		if r.writes() != 1 {
			t.Errorf("%d writes", r.writes())
		}
	})
}

// The same check is made under the lock, for a plan made before the other
// change was sent.
func TestUnsettledAtTheWrite(t *testing.T) {
	r := newRig(t)
	zone := r.connect(KindCloudflare)
	ctx := context.Background()
	want := apps.Record{Name: "x.example.test", Type: "A", TTL: 300, Values: []string{"192.0.2.7"}}
	p, err := r.s.plan(ctx, zone, nil, &want, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.addChange(ctx, Change{provider: p.p.ID, zoneID: p.zone.ID, ZoneName: p.zone.Name, Name: want.Name, Want: &want, State: StateUnknown, Made: r.clock}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.run(ctx, p); !errors.Is(err, ErrUnsettled) || r.writes() != 0 {
		t.Errorf("%v, %d writes", err, r.writes())
	}
}

// One way back, two yeses.
func TestUndoOnce(t *testing.T) {
	r := newRig(t)
	zone := r.connect(KindCloudflare)
	c := r.do(zone, change(nil, rec("x.example.test", "A", 300, "192.0.2.7")))
	ctx := context.Background()
	p, err := r.s.undo(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.s.run(ctx, p); err != nil || got.State != StateDone {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := r.s.run(ctx, p); !errors.Is(err, apps.ErrChanged) || r.writes() != 2 {
		t.Errorf("%v, %d writes", err, r.writes())
	}
	a, _ := r.yes(fmt.Sprintf("/v1/dns/changes/%d/undo", c.ID), nil)
	if a.str("code") != "same" {
		t.Errorf("%s", a.body)
	}
	var out struct{ Changes []Change }
	json.Unmarshal([]byte(r.call("GET", "/v1/dns/changes?zone="+zone, nil).body), &out)
	if len(out.Changes) != 2 || out.Changes[1].UndoneBy != out.Changes[0].ID || out.Changes[1].CanUndo {
		t.Errorf("%+v", out.Changes)
	}
}

// A change that was being sent when ferrybox stopped is unknown.
func TestStoppedWhileSending(t *testing.T) {
	r := newRig(t)
	zone := r.connect(KindCloudflare)
	ctx := context.Background()
	if _, err := r.s.db().Exec(`INSERT INTO dns_changes (provider_id, zone_id, zone, name, want, state, made_at) VALUES (1, ?, 'example.test', 'x.example.test', '{"name":"x.example.test","type":"A","values":["192.0.2.7"],"ttl":300}', 'writing', ?)`, cfZone, stamp(r.clock)); err != nil {
		t.Fatal(err)
	}
	body := change(nil, rec("x.example.test", "A", 300, "192.0.2.7"))
	if a, _ := r.yes("/v1/dns/zones/"+zone+"/changes", body); a.str("code") != "unsettled" {
		t.Errorf("while it is sent: %s", a.body)
	}
	if _, err := r.s.Start(ctx, fakeHost{t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	c, err := r.s.change(ctx, 1)
	if err != nil || c.State != StateUnknown || c.Error == "" {
		t.Errorf("%+v %v", c, err)
	}
}

// MX, TXT and NS need two yeses with two tokens, on either side of a change;
// others one. A token is good for one step of one change, once.
func TestSecondYes(t *testing.T) {
	both(t, func(t *testing.T, r *rig, zone, dom string) {
		path := "/v1/dns/zones/" + zone + "/changes"
		for _, c := range []struct {
			body  map[string]any
			asked int
		}{
			{change(nil, rec("a."+dom, "A", 300, "192.0.2.7")), 1},
			{change(nil, rec("a."+dom, "AAAA", 300, "2001:db8::1")), 1},
			{change(nil, rec("c."+dom, "CNAME", 300, "x.example.net")), 1},
			{change(nil, rec("t."+dom, "TXT", 300, "x")), 2},
			{change(nil, rec("t."+dom, "MX", 300, "10 x.example.net")), 2},
			{change(nil, rec("sub."+dom, "NS", 300, "ns.example.net")), 2},
			{change(r.at(zone, "mail."+dom, "MX"), nil), 2},
			{change(r.at(zone, "mail."+dom, "TXT"), rec("mail."+dom, "A", 300, "192.0.2.7")), 2},
			{change(r.at(zone, "shop."+dom, "A"), rec("shop."+dom, "TXT", 300, "x")), 2},
		} {
			before := r.writes()
			ask := r.call("POST", path, c.body)
			if ask.str("code") != "confirm_needed" || ask.m["steps"] != float64(c.asked) || r.writes() != before {
				t.Fatalf("%v: %s", c.body, ask.body)
			}
			if c.asked == 2 {
				again := r.call("POST", path+"?confirm="+ask.str("confirm"), c.body)
				if again.status != 409 || again.str("code") != "confirm_again" || again.str("confirm") == ask.str("confirm") || r.writes() != before {
					t.Fatalf("%v: one yes was enough: %s", c.body, again.body)
				}
				// The first token once more is no second yes.
				if x := r.call("POST", path+"?confirm="+ask.str("confirm"), c.body); x.str("code") != "confirm_needed" || r.writes() != before {
					t.Fatalf("%v: the first token twice: %s", c.body, x.body)
				}
				ask = again
			}
			r.done(r.call("POST", path+"?confirm="+ask.str("confirm"), c.body))
			if r.writes() != before+1 {
				t.Errorf("%v: %d writes", c.body, r.writes()-before)
			}
		}
	})
}

// A yes is for exactly what was shown.
func TestYesIsForOnePlan(t *testing.T) {
	r := newRig(t)
	zone := r.connect(KindCloudflare)
	r.cf.zones = append(r.cf.zones, map[string]any{"id": cfOther, "name": "test", "status": "active", "type": "full"})
	r.call("GET", "/v1/dns/zones", nil)
	path := "/v1/dns/zones/" + zone + "/changes"
	base := rec("x.example.test", "A", 300, "192.0.2.7")
	with := func(k string, v any) map[string]any {
		m := map[string]any{}
		for a, b := range base {
			m[a] = b
		}
		m[k] = v
		return m
	}
	for _, want := range []map[string]any{with("name", "y.example.test"), with("ttl", 301), with("values", []string{"192.0.2.8"}), with("values", []string{"192.0.2.7", "192.0.2.8"}), with("proxied", true), with("type", "TXT")} {
		ask := r.call("POST", path, change(nil, base))
		if a := r.call("POST", path+"?confirm="+ask.str("confirm"), change(nil, want)); a.str("code") != "confirm_needed" {
			t.Errorf("%v with the yes of %v: %s", want, base, a.body)
		}
	}
	ask := r.call("POST", path, change(nil, base))
	if a := r.call("POST", "/v1/dns/zones/1-"+cfOther+"/changes?confirm="+ask.str("confirm"), change(nil, base)); a.str("code") != "confirm_needed" {
		t.Errorf("another zone: %s", a.body)
	}
	if r.writes() != 0 {
		t.Error("something was written")
	}
	// Too late.
	ask = r.call("POST", path, change(nil, base))
	r.clock = r.clock.Add(3 * time.Minute)
	if a := r.call("POST", path+"?confirm="+ask.str("confirm"), change(nil, base)); a.str("code") != "confirm_needed" || r.writes() != 0 {
		t.Errorf("late: %s", a.body)
	}
}

// The zone's own NS and any SOA are refused before a question, however they
// are written, and the undo of none can bring them in.
func TestProtected(t *testing.T) {
	both(t, func(t *testing.T, r *rig, zone, dom string) {
		path := "/v1/dns/zones/" + zone + "/changes"
		ns := r.at(zone, dom, "NS")
		if ns.ReadOnly == "" {
			t.Errorf("%+v", ns)
		}
		for _, b := range []map[string]any{
			change(ns, nil), change(ns, rec(dom, "NS", 300, "ns.example.net")), change(ns, rec(dom, "A", 300, "192.0.2.7")),
			change(nil, rec(dom, "NS", 300, "ns.example.net")), change(nil, rec(strings.ToUpper(dom)+".", "NS", 300, "ns.example.net")),
			change(r.at(zone, dom, "TXT"), rec(dom, "NS", 300, "ns.example.net")),
			change(nil, rec(dom, "SOA", 300, "x")), change(nil, rec("sub."+dom, "SOA", 300, "x")),
			{"was": map[string]any{"name": dom, "type": "SOA", "sum": "x"}},
			{"was": map[string]any{"name": strings.ToUpper(dom), "type": "NS", "sum": ns.Sum}},
		} {
			a, asked := r.yes(path, b)
			if a.status != 422 || a.str("code") != "protected" || asked != 0 {
				t.Errorf("%v: %d %s (asked %d)", b, a.status, a.body, asked)
			}
		}
		if r.writes() != 0 {
			t.Error("something was written")
		}
	})
}

func TestRefusedValues(t *testing.T) {
	both(t, func(t *testing.T, r *rig, zone, dom string) {
		path := "/v1/dns/zones/" + zone + "/changes"
		for _, w := range []map[string]any{
			rec("x.example.com", "A", 300, "192.0.2.7"), rec("x"+dom, "A", 300, "192.0.2.7"), rec("", "A", 300, "192.0.2.7"),
			rec("a b."+dom, "A", 300, "192.0.2.7"), rec("a.*."+dom, "A", 300, "192.0.2.7"), rec("ü."+dom, "A", 300, "192.0.2.7"),
			rec("x."+dom, "A", 300), rec("x."+dom, "A", 300, "2001:db8::1"), rec("x."+dom, "AAAA", 300, "192.0.2.7"), rec("x."+dom, "A", 300, "192.0.2"),
			rec("x."+dom, "A", 300, "192.0.2.7", "192.0.2.7"), rec("x."+dom, "A", 59, "192.0.2.7"), rec("x."+dom, "A", 0, "192.0.2.7"), rec("x."+dom, "A", -1, "192.0.2.7"), rec("x."+dom, "A", 86401, "192.0.2.7"),
			rec("x."+dom, "CNAME", 300, "a.example.net", "b.example.net"), rec("x."+dom, "CNAME", 300, "x."+dom), rec(dom, "CNAME", 300, "a.example.net"),
			rec("x."+dom, "MX", 300, "mail.example.net"), rec("x."+dom, "MX", 300, "70000 mail.example.net"), rec("x."+dom, "TXT", 300, ""), rec("x."+dom, "TXT", 300, "a\nb"),
			rec("x."+dom, "a", 300, "192.0.2.7"), rec("x."+dom, "SRV", 300, "1 2 3 x.example.net"), rec("x."+dom, "CAA", 300, `0 issue "x"`),
		} {
			a, asked := r.yes(path, change(nil, w))
			if a.status != 400 && a.str("code") != "read_only" || asked != 0 {
				t.Errorf("%v: %d %s", w, a.status, a.body)
			}
		}
		// Another name in was and want would be two records.
		if a, _ := r.yes(path, change(r.at(zone, "shop."+dom, "A"), rec("x."+dom, "A", 300, "192.0.2.7"))); a.status != 400 {
			t.Errorf("rename: %s", a.body)
		}
		if a, _ := r.yes(path, map[string]any{}); a.status != 400 {
			t.Errorf("nothing: %s", a.body)
		}
		s := r.at(zone, "shop."+dom, "A")
		if a, _ := r.yes(path, change(s, rec(s.Name, "A", s.TTL, "192.0.2.2", "192.0.2.1"))); a.str("code") != "same" {
			t.Errorf("same: %s", a.body)
		}
		if r.writes() != 0 {
			t.Error("something was written")
		}
	})
	r := newRig(t)
	zone := r.connect(KindRoute53)
	for _, w := range []map[string]any{rec("x.example.org", "A", 1, "192.0.2.7"), {"name": "x.example.org", "type": "A", "ttl": 300, "values": []string{"192.0.2.7"}, "proxied": true}} {
		if a, _ := r.yes("/v1/dns/zones/"+zone+"/changes", change(nil, w)); a.status != 400 {
			t.Errorf("%v: %s", w, a.body)
		}
	}
}

// What can't be written back exactly is shown with the reason, and refused.
func TestReadOnly(t *testing.T) {
	r := newRig(t)
	cf, aw := r.connect(KindCloudflare), r.connect(KindRoute53)
	on := map[string]any{"ipv4_only": true}
	r.cf.add("flags.example.test", "CNAME", "x.example.net", "settings", on)
	r.cf.add("private.example.test", "A", "192.0.2.1", "private_routing", true)
	r.cf.add("mixed.example.test", "A", "192.0.2.1")
	r.cf.add("mixed.example.test", "A", "192.0.2.2", "ttl", 60)
	r.cf.add("half.example.test", "A", "192.0.2.1")
	r.cf.add("half.example.test", "A", "192.0.2.2", "proxied", true)
	r.cf.add("srv.example.test", "SRV", "1 2 3 x", "data", map[string]any{"port": 1})
	r.cf.add("new.example.test", "A", "192.0.2.1", "a_new_setting", "on")
	r.cf.add("odd.example.test", "TXT", `"a\100b"`)
	routed := func(name string, more ...any) map[string]any {
		s := set(name+".example.org.", "A", 60, "192.0.2.1")
		for i := 0; i+1 < len(more); i += 2 {
			s[more[i].(string)] = more[i+1]
		}
		return s
	}
	alias := map[string]any{"Name": "alias.example.org.", "Type": "A", "AliasTarget": map[string]any{"HostedZoneId": "Z2", "DNSName": "lb.example.net.", "EvaluateTargetHealth": true}}
	r.editAWS(func(s *awsState) {
		s.Records = append(s.Records, alias, routed("weighted", "SetIdentifier", "a", "Weight", 10), routed("weighted", "SetIdentifier", "b", "Weight", 0),
			routed("latency", "SetIdentifier", "a", "Region", "eu-west-1"), routed("failover", "SetIdentifier", "a", "Failover", "PRIMARY"),
			routed("geo", "SetIdentifier", "a", "GeoLocation", map[string]any{"CountryCode": "DE"}), routed("near", "SetIdentifier", "a", "GeoProximityLocation", map[string]any{"AWSRegion": "eu-west-1"}),
			routed("cidr", "SetIdentifier", "a", "CidrRoutingConfig", map[string]any{"LocationName": "x"}), routed("multi", "SetIdentifier", "a", "MultiValueAnswer", true),
			routed("health", "HealthCheckId", "h"), routed("policy", "TrafficPolicyInstanceId", "t"), routed("new", "ANewThing", "on"),
			set(`a\057b.example.org.`, "A", 60, "192.0.2.1"), set("caa.example.org.", "CAA", 60, `0 issue "x"`))
	})
	seen := 0
	for zone, words := range map[string]map[string]string{
		cf: {"flags": "settings", "private": "private_routing", "mixed": "TTL or proxy", "half": "TTL or proxy", "srv": "SRV", "new": "a_new_setting", "odd": "does not read"},
		aw: {"alias": "lb.example.net", "weighted": "Weighted 10 (a)", "latency": "latency", "failover": "Failover", "geo": "place", "near": "place", "cidr": "address", "multi": "several", "health": "health check", "policy": "traffic policy", "new": "ANewThing", `a\057b`: "characters", "caa": "CAA"},
	} {
		for _, x := range r.list(zone) {
			label, _, _ := strings.Cut(x.Name, ".")
			word, ok := words[label]
			if !ok {
				continue
			}
			seen++
			if x.ReadOnly == "" || !strings.Contains(x.ReadOnly, word) && x.Values[0] != "192.0.2.1" {
				t.Errorf("%s: %q", x.Name, x.ReadOnly)
			}
			for _, want := range []map[string]any{nil, rec(x.Name, x.Type, 300, "192.0.2.7")} {
				a, asked := r.yes("/v1/dns/zones/"+zone+"/changes", change(&x, want))
				if a.status == 200 || asked != 0 || !slices.Contains([]string{"read_only", "bad_request", "changed"}, a.str("code")) {
					t.Errorf("%s to %v: %d %s", x.Name, want, a.status, a.body)
				}
			}
		}
	}
	if seen != 21 || r.writes() != 0 {
		t.Errorf("%d records seen, %d writes", seen, r.writes())
	}
	// Proxied and automatic are shown as they are.
	r.cf.add("p.example.test", "A", "192.0.2.1", "proxied", true, "ttl", 1)
	if p := r.at(cf, "p.example.test", "A"); !p.Proxied || p.TTL != AutoTTL || p.ReadOnly != "" {
		t.Errorf("%+v", p)
	}
	// A change of the value of a proxied one says so, and keeps it.
	r.do(cf, change(r.at(cf, "p.example.test", "A"), map[string]any{"name": "p.example.test", "type": "A", "ttl": 1, "values": []string{"192.0.2.2"}, "proxied": true}))
	if p := r.at(cf, "p.example.test", "A"); !p.Proxied || p.Values[0] != "192.0.2.2" {
		t.Errorf("%+v", p)
	}
}

// Lists come in pages; one that is not whole is an error, not a zone with
// fewer records.
func TestWholeLists(t *testing.T) {
	r := newRig(t)
	zone := r.connect(KindCloudflare)
	for i := range 7 {
		r.cf.add(fmt.Sprintf("h%d.example.test", i), "A", "192.0.2.1")
	}
	r.cf.per = 2
	if got := len(r.list(zone)); got != 7 {
		t.Errorf("%d of 7", got)
	}
	r.cf.hides = 1
	if a := r.call("GET", "/v1/dns/zones/"+zone+"/records", nil); a.status != 502 {
		t.Errorf("a list that is not whole: %d %s", a.status, a.body)
	}
	r.cf.hides = 0
	r.editAWS(func(s *awsState) { s.Records = nil })
	aw := r.connectBroken(KindRoute53)
	if aw.status != 502 {
		t.Errorf("no records at all: %d %s", aw.status, aw.body)
	}
}

func (r *rig) connectBroken(kind string) answer {
	r.t.Helper()
	return r.call("POST", "/v1/dns/providers", map[string]any{"kind": kind, "name": "x", "profile": "corp"})
}

// The token: in from an unlocked page only, kept in the secret store only,
// checked first, gone with the provider. rig.call looks for it in every
// answer, the log and aws's arguments.
func TestToken(t *testing.T) {
	r := newRig(t)
	body := map[string]any{"kind": "cloudflare", "name": "Mine", "token": cfToken}
	r.unlocked = false
	if a := r.call("POST", "/v1/dns/providers", body); a.status != 423 || a.str("code") != "locked" || len(r.cf.paths) != 0 {
		t.Errorf("locked: %d %s", a.status, a.body)
	}
	r.unlocked = true
	secretsNow := func() int {
		ids, err := r.s.Apps.Store().Secrets.List()
		if err != nil {
			t.Fatal(err)
		}
		return len(ids)
	}
	for _, bad := range []map[string]any{
		{"kind": "cloudflare", "name": "x", "token": strings.Repeat("w", 40)}, {"kind": "cloudflare", "name": "x", "token": "short"},
		{"kind": "cloudflare", "name": "x", "token": cfToken + "\r\nX: y"}, {"kind": "cloudflare", "name": "", "token": cfToken},
		{"kind": "cloudflare", "name": "x", "token": cfToken, "profile": "corp"}, {"kind": "other", "name": "x", "token": cfToken},
		{"kind": "route53", "name": "x", "profile": "corp", "token": cfToken},
	} {
		if a := r.call("POST", "/v1/dns/providers", bad); a.status < 400 {
			t.Errorf("%v: %d %s", bad, a.status, a.body)
		}
	}
	for _, how := range []func(){func() { r.cf.broken = "no" }, func() { r.cf.broken = ""; r.cf.zones = nil }} {
		z := r.cf.zones
		how()
		if a := r.call("POST", "/v1/dns/providers", body); a.status < 400 {
			t.Errorf("%d %s", a.status, a.body)
		}
		r.cf.zones = z
	}
	if n := secretsNow(); n != 0 {
		t.Errorf("%d secrets kept of failures", n)
	}
	if ps, _ := r.s.providers(context.Background()); len(ps) != 0 {
		t.Errorf("kept: %+v", ps)
	}
	zone := r.connect(KindCloudflare)
	if n := secretsNow(); n != 1 {
		t.Errorf("%d secrets", n)
	}
	if a := r.call("POST", "/v1/dns/providers", map[string]any{"kind": "cloudflare", "name": "MY cloudflare", "token": cfToken}); a.str("code") != "taken" {
		t.Errorf("same name: %s", a.body)
	}
	// The provider says the token in its errors: to a read and to a write.
	r.cf.how = "refuse"
	a, _ := r.yes("/v1/dns/zones/"+zone+"/changes", change(nil, rec("x.example.test", "A", 300, "192.0.2.7")))
	if a.str("code") != "not_done" || !strings.Contains(a.body, "(hidden)") {
		t.Errorf("%s", a.body)
	}
	r.cf.how = ""
	r.cf.broken = "broken for " + cfToken
	if a := r.call("GET", "/v1/dns/zones/"+zone+"/records", nil); a.str("code") != "provider" || !strings.Contains(a.body, "(hidden)") {
		t.Errorf("%s", a.body)
	}
	r.cf.broken = ""
	r.call("GET", "/v1/dns/changes", nil)
	// In no table either.
	if _, err := r.s.db().Exec("VACUUM"); err != nil {
		t.Fatal(err)
	}
	var file string
	r.s.db().QueryRow(`SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&file)
	for _, f := range []string{file, file + "-wal"} {
		if b, _ := os.ReadFile(f); strings.Contains(string(b), cfToken) {
			t.Errorf("the token is in %s", f)
		}
	}
	if s := fmt.Sprintf("%v %+v %#v", newCloudflare("", []byte(cfToken)), *newCloudflare("", []byte(cfToken)), newCloudflare("", []byte(cfToken))); strings.Contains(s, cfToken) {
		t.Errorf("printed: %s", s)
	}
	// Removing it asks first; the token goes, the records stay.
	before := r.everything("")
	a = r.call("DELETE", "/v1/dns/providers/1", nil)
	if a.status != 409 || a.str("code") != "confirm_needed" || secretsNow() != 1 {
		t.Fatalf("%d %s", a.status, a.body)
	}
	if a = r.call("DELETE", "/v1/dns/providers/1?confirm="+a.str("confirm"), nil); a.status != 204 {
		t.Fatalf("%d %s", a.status, a.body)
	}
	if secretsNow() != 0 || r.everything("") != before {
		t.Error("the token is still there, or a record is gone")
	}
	var left int
	r.s.db().QueryRow(`SELECT (SELECT COUNT(*) FROM dns_changes) + (SELECT COUNT(*) FROM dns_records)`).Scan(&left)
	if left != 0 {
		t.Errorf("%d rows left", left)
	}
	// Its number is not used again: an old zone key finds nothing.
	r.connect(KindCloudflare)
	if a := r.call("GET", "/v1/dns/zones/"+zone+"/records", nil); a.status != 404 {
		t.Errorf("%d %s", a.status, a.body)
	}
}

// Nothing in a request says where the provider's API is, and an answer that
// sends elsewhere is not followed: the token would go there.
func TestAddressIsFixed(t *testing.T) {
	if cloudflareAPI != "https://api.cloudflare.com/client/v4" {
		t.Error(cloudflareAPI)
	}
	s := &Service{}
	s.setup()
	if s.cloudflare != cloudflareAPI {
		t.Error(s.cloudflare)
	}
	r := newRig(t)
	other := newFakeCF(t)
	for _, field := range []string{"base_url", "url", "endpoint", "api", "host", "base", "cloudflare"} {
		a := r.call("POST", "/v1/dns/providers", map[string]any{"kind": "cloudflare", "name": "x", "token": cfToken, field: other.URL})
		if a.status != 400 {
			t.Errorf("%s: %d %s", field, a.status, a.body)
		}
	}
	zone := r.connect(KindCloudflare)
	for _, field := range []string{"base_url", "url", "endpoint"} {
		b := change(nil, rec("x.example.test", "A", 300, "192.0.2.7"))
		b[field] = other.URL
		if a := r.call("POST", "/v1/dns/zones/"+zone+"/changes", b); a.status != 400 {
			t.Errorf("%s: %d %s", field, a.status, a.body)
		}
	}
	// A zone is one the provider lists: no path of one's own.
	for _, z := range []string{"1-" + cfOther, "1-..%2F..%2Fuser", "1-x%3Fa=b", "01-" + cfZone, "9-" + cfZone, cfZone, "1-" + r53Zone} {
		if a := r.call("GET", "/v1/dns/zones/"+z+"/records", nil); a.status != 404 {
			t.Errorf("%s: %d %s", z, a.status, a.body)
		}
	}
	if len(other.paths) != 0 {
		t.Errorf("the other address was asked: %v", other.paths)
	}
	if _, err := newCloudflare(redirects(t, other.URL), []byte(cfToken)).Zones(context.Background()); err == nil || len(other.paths) != 0 {
		t.Errorf("a redirect was followed: %v %v", err, other.paths)
	}
}

// An AWS profile is one of the user's own; aws does not run for another.
func TestProfile(t *testing.T) {
	r := newRig(t)
	for _, p := range []string{"", "other", "--endpoint-url=http://127.0.0.1:1", "file:///etc/hosts", "corp --debug", "../corp"} {
		if a := r.call("POST", "/v1/dns/providers", map[string]any{"kind": "route53", "name": "x", "profile": p}); a.status < 400 {
			t.Errorf("%q: %d %s", p, a.status, a.body)
		}
	}
	if log := r.awsLog(); log != "" {
		t.Errorf("aws ran: %s", log)
	}
}

// One broken provider does not hide the other.
func TestZones(t *testing.T) {
	r := newRig(t)
	r.connect(KindCloudflare)
	r.connect(KindRoute53)
	r.cf.zones = append(r.cf.zones, map[string]any{"id": cfOther, "name": "soon.test", "status": "pending", "type": "full"})
	r.editAWS(func(s *awsState) {
		s.Zones = append(s.Zones, map[string]any{"Id": "/hostedzone/Z2", "Name": "inside.test.", "Config": map[string]any{"PrivateZone": true}})
	})
	a := r.call("GET", "/v1/dns/zones", nil)
	if len(a.m["zones"].([]any)) != 4 || !strings.Contains(a.body, "Not active") || !strings.Contains(a.body, "Private") {
		t.Errorf("%s", a.body)
	}
	r.cf.broken = "down"
	a = r.call("GET", "/v1/dns/zones", nil)
	if a.status != 200 || len(a.m["zones"].([]any)) != 2 || len(a.m["errors"].([]any)) != 1 {
		t.Errorf("%d %s", a.status, a.body)
	}
}

// Without a person ferrybox changes only what it made and nobody touched.
func TestOwn(t *testing.T) {
	both(t, func(t *testing.T, r *rig, zone, dom string) {
		ctx := context.Background()
		own, err := r.s.Own(ctx, 1)
		if err != nil {
			t.Fatal(err)
		}
		zs, err := own.Zones(ctx)
		if err != nil {
			t.Fatal(err)
		}
		z := zs[0]
		want := func(name, typ string, v ...string) apps.Record {
			return apps.Record{Name: name + "." + dom, Type: typ, TTL: 300, Values: v}
		}
		if err := own.Set(ctx, z, nil, want("mine", "A", "192.0.2.7")); err != nil {
			t.Fatal(err)
		}
		mine := r.at(zone, "mine."+dom, "A")
		if err := own.Set(ctx, z, mine, want("mine", "A", "192.0.2.8")); err != nil {
			t.Fatal(err)
		}
		before := r.writes()
		shop := r.at(zone, "shop."+dom, "A")
		mail := r.at(zone, "mail."+dom, "MX")
		for _, err := range []error{own.Set(ctx, z, shop, want("shop", "A", "192.0.2.8")), own.Delete(ctx, z, *shop), own.Delete(ctx, z, *mail),
			own.Set(ctx, z, nil, want("t", "TXT", "x")), own.Set(ctx, z, nil, want("t", "NS", "ns.example.net"))} {
			if !errors.Is(err, ErrNotOurs) {
				t.Errorf("%v", err)
			}
		}
		if err := own.Set(ctx, z, nil, want("mine", "A", "192.0.2.9")); !errors.Is(err, apps.ErrExists) {
			t.Errorf("%v", err)
		}
		// Someone changed it: it is theirs now.
		for _, e := range r.cf.records[cfZone] {
			if e["name"] == "mine."+dom {
				e["comment"] = "mine now"
			}
		}
		r.editAWS(func(s *awsState) {
			for _, e := range s.Records {
				if e["Name"] == "mine."+dom+"." {
					e["TTL"] = 77
				}
			}
		})
		if err := own.Delete(ctx, z, *r.at(zone, "mine."+dom, "A")); !errors.Is(err, ErrNotOurs) {
			t.Errorf("%v", err)
		}
		if r.writes() != before {
			t.Error("something was written")
		}
	})
}

// A change after a yes does not make a record ours; one of ours stays ours.
func TestOurs(t *testing.T) {
	both(t, func(t *testing.T, r *rig, zone, dom string) {
		r.do(zone, change(nil, rec("mine."+dom, "A", 300, "192.0.2.7")))
		r.do(zone, change(r.at(zone, "mine."+dom, "A"), rec("mine."+dom, "A", 300, "192.0.2.8")))
		d := r.do(zone, change(r.at(zone, "mine."+dom, "A"), nil))
		a, _ := r.yes(fmt.Sprintf("/v1/dns/changes/%d/undo", d.ID), nil)
		r.done(a)
		if !r.at(zone, "mine."+dom, "A").Ours {
			t.Error("ours came back as someone else's")
		}
		r.do(zone, change(r.at(zone, "shop."+dom, "A"), rec("shop."+dom, "A", 300, "192.0.2.8")))
		if r.at(zone, "shop."+dom, "A").Ours {
			t.Error("a change made it ours")
		}
	})
}

// "Add the record for me": what is proposed, and that following it works.
func TestHelp(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	id := addDomain(t, r, "app.example.test")
	host := []string{"192.0.2.7"}
	have := func(state string, v ...string) {
		c := apps.DomainCheck{State: state, Want: apps.Record{Name: "app.example.test", Type: "A", TTL: 300, Values: host}, Have: v}
		b, _ := json.Marshal(c)
		if _, err := r.s.db().ExecContext(ctx, `UPDATE apps_domains SET dns_check = ? WHERE id = ?`, string(b), id); err != nil {
			t.Fatal(err)
		}
	}
	help := func(state string) (h Help) {
		t.Helper()
		a := r.call("GET", "/v1/dns/domains/app.example.test", nil)
		json.Unmarshal([]byte(a.body), &h)
		if h.State != state || h.Why == "" {
			t.Errorf("want %s: %d %s", state, a.status, a.body)
		}
		return h
	}
	have(proxy.CheckMissing)
	help(HelpCannot) // no provider yet
	r.connect(KindCloudflare)
	r.cf.records[cfZone] = nil
	h := help(HelpAdd)
	follow := func(h Help) {
		t.Helper()
		var want map[string]any
		if h.Want != nil {
			want = rec(h.Want.Name, h.Want.Type, h.Want.TTL, h.Want.Values...)
		}
		r.do(h.Zone.ID, change(h.Was, want))
	}
	follow(h)
	help(HelpNothing) // DNS has not seen it yet
	have(proxy.CheckOK, host...)
	help(HelpNothing)

	r.cf.records[cfZone] = nil
	r.cf.add("app.example.test", "A", "192.0.2.99", "ttl", 120)
	have(proxy.CheckWrong, "192.0.2.99")
	if h = help(HelpChange); h.Want.TTL != 120 || h.Was.Values[0] != "192.0.2.99" {
		t.Errorf("%+v", h)
	}
	follow(h)

	r.cf.records[cfZone] = nil
	r.cf.add("app.example.test", "A", host[0], "proxied", true, "ttl", 1)
	have(proxy.CheckWrong, "203.0.113.1")
	if h = help(HelpChange); h.Want.Proxied || !strings.Contains(h.Why, "proxy") {
		t.Errorf("%+v", h)
	}
	follow(h)

	r.cf.records[cfZone] = nil
	r.cf.add("app.example.test", "CNAME", "old.example.net")
	have(proxy.CheckWrong, "192.0.2.99")
	if h = help(HelpChange); h.Was.Type != "CNAME" || h.Want.Type != "A" {
		t.Errorf("%+v", h)
	}
	follow(h)

	r.cf.records[cfZone] = nil
	r.cf.add("app.example.test", "A", host[0])
	r.cf.add("app.example.test", "AAAA", "2001:db8::1")
	have(proxy.CheckWrong, host[0], "2001:db8::1")
	if h = help(HelpRemove); h.Was.Type != "AAAA" || h.Want != nil {
		t.Errorf("%+v", h)
	}
	have(proxy.CheckWrong, "192.0.2.99", "2001:db8::1") // old answers around
	help(HelpNothing)

	r.cf.records[cfZone] = nil
	r.cf.add("app.example.test", "NS", "ns.example.net")
	help(HelpCannot)
	r.cf.records[cfZone] = nil
	r.cf.zones[0]["status"] = "pending"
	help(HelpCannot)
	r.cf.zones[0]["status"] = "active"
	// Two providers with the zone: which one is asked is not known.
	r.editAWS(func(s *awsState) { s.Zones[0]["Name"] = "example.test." })
	r.connect(KindRoute53)
	help(HelpCannot)
	if a := r.call("GET", "/v1/dns/domains/none.example.test", nil); a.status != 404 {
		t.Errorf("%d %s", a.status, a.body)
	}
}

func TestText(t *testing.T) {
	for _, s := range []string{"a", `a "b" \c`, strings.Repeat("x", 255), strings.Repeat(`"y\`, 300)} {
		q := quoteText(s)
		for _, part := range strings.Split(strings.Trim(q, `"`), `" "`) {
			if n := len(strings.NewReplacer(`\\`, `x`, `\"`, `x`).Replace(part)); n > 255 && !strings.Contains(s, `"`) {
				t.Errorf("a string of %d", n)
			}
		}
		if got, ok := unquoteText(q, true); !ok || got != s {
			t.Errorf("%q: %q %v", s, got, ok)
		}
	}
	for in, want := range map[string]string{`"a" "b"`: "ab", `"a\052b"`: "a*b", `"a\"b"`: `a"b`} {
		if got, ok := unquoteText(in, true); !ok || got != want {
			t.Errorf("%s: %q %v", in, got, ok)
		}
	}
	for _, in := range []string{`a`, `"a`, `"a\`, `"a\9"`, `"a\400"`, `"a" b`} {
		if got, ok := unquoteText(in, true); ok {
			t.Errorf("%s read as %q", in, got)
		}
	}
}
