// Command hook stands in for what the probe talks to in real_test.go: a
// webhook, or Docker's socket.
package main

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
)

func main() {
	switch os.Args[1] {
	case "webhook": // prints each call as one line; at :8080, or the address given
		addr := ":8080"
		if len(os.Args) > 2 {
			addr = os.Args[2]
		}
		http.ListenAndServe(addr, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			fmt.Printf("%s %s\n", r.Method, b)
		}))
	case "docker": // one unhealthy container; anything but the one question is a mistake
		l, err := net.Listen("unix", "/run/docker.sock")
		if err != nil {
			panic(err)
		}
		os.Chmod("/run/docker.sock", 0o660)
		http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.String() != "/containers/json" {
				os.WriteFile("/run/wrong-question", []byte(r.Method+" "+r.URL.String()), 0o644)
				w.WriteHeader(http.StatusForbidden)
				return
			}
			fmt.Fprintf(w, `[{"Id":%q,"Names":["/web"],"Status":"Up 2 minutes (unhealthy)"}]`, os.Args[2])
		}))
	}
}
