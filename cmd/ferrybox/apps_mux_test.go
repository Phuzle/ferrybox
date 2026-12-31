package main

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/apps/backup"
	"github.com/Phuzle/ferrybox/internal/apps/code"
	"github.com/Phuzle/ferrybox/internal/apps/ops"
	"github.com/Phuzle/ferrybox/internal/apps/proxy"
	"github.com/Phuzle/ferrybox/internal/apps/templates"
	"github.com/Phuzle/ferrybox/internal/dns"
)

// Every part's routes go in one ServeMux, as the daemon does it.
func TestAppsRoutesInOneMux(t *testing.T) {
	d := &apps.Daemon{}
	var all []string
	for _, s := range []interface{ Routes() []api.Route }{d, &proxy.Service{Apps: d}, &templates.Service{Apps: d}, &ops.Service{Apps: d}, &backup.Service{Apps: d.Store}, &dns.Service{Apps: d}} {
	for _, s := range []interface{ Routes() []api.Route }{d, &proxy.Service{Apps: d}, &templates.Service{Apps: d}, &ops.Service{Apps: d}, &backup.Service{Apps: d.Store}, code.New(d)} {
	for _, s := range []interface{ Routes() []api.Route }{d, &proxy.Service{Apps: d}, &templates.Service{Apps: d}, &ops.Service{Apps: d}, &backup.Service{Apps: d.Store}, code.New(d, nil)} {
		for _, r := range s.Routes() {
			all = append(all, r.Pattern)
			if r.SocketOnly {
				t.Errorf("socket only: %s", r.Pattern)
			}
		}
	}
	if err := apps.CheckRoutes(all); err != nil {
		t.Error(err)
	}
	try := func(a, b string) (err any) {
		defer func() { err = recover() }()
		m := http.NewServeMux()
		m.HandleFunc(a, func(http.ResponseWriter, *http.Request) {})
		m.HandleFunc(b, func(http.ResponseWriter, *http.Request) {})
		return nil
	}
	for i := range all {
		fmt.Println("ROUTE", all[i])
		for j := i + 1; j < len(all); j++ {
			if e := try(all[i], all[j]); e != nil {
				t.Errorf("%q and %q: clash", all[i], all[j])
			}
		}
	}
}
