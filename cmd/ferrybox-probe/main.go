// Command ferrybox-probe runs on a monitored Linux server: it measures the
// server, keeps the figures in files of a fixed size, and sends the alerts
// that ferrybox gave it rules for. ferrybox installs it (internal/probe/unit)
// and fetches the figures over ssh. It opens no port and starts no program.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/probe/agent"
	"github.com/Phuzle/ferrybox/internal/probe/system"
	"github.com/Phuzle/ferrybox/internal/probe/unit"
	"github.com/Phuzle/ferrybox/internal/send"
)

// version is set by scripts/build-probe.sh.
var version = "dev"

const usage = `ferrybox-probe measures this server for ferrybox.

  run      measure, as the service does
  read     print what was measured: -since T, -fine T (unix seconds), -gzip.
           FERRYBOX_SEAT says for whose alerts
  key      make a private key and print it
  health   ask Docker for health checks once, as the optional service does
  version  print the version
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	args := os.Args[2:]
	var err error
	switch os.Args[1] {
	case "run":
		err = run()
	case "read":
		err = read(args)
	case "key":
		var k string
		if k, err = probe.NewKey(); err == nil {
			fmt.Println(k)
		}
	case "health":
		// A failure is no failed unit every minute: the probe sees that the
		// file is old.
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		if err := agent.AskDocker(ctx, unit.DockerSocket, unit.HealthDir, time.Now()); err != nil {
			fmt.Fprintln(os.Stderr, "ferrybox-probe:", err)
		}
		cancel()
	case "version", "-version", "--version":
		fmt.Println(version)
	case "help", "-h", "-help", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "ferrybox-probe:", err)
		os.Exit(1)
	}
}

func run() error {
	if runtime.GOOS != "linux" {
		return errors.New("it only runs on Linux")
	}
	// It has one thing to do at a time, and memory matters more than speed.
	runtime.GOMAXPROCS(1)
	debug.SetGCPercent(40)
	debug.SetMemoryLimit(20 << 20)

	// systemd decrypts the key for us. Where it cannot, there is a file.
	var key []byte
	err := errors.New("no credentials")
	if dir := os.Getenv("CREDENTIALS_DIRECTORY"); dir != "" {
		key, err = os.ReadFile(filepath.Join(dir, unit.Credential))
	}
	sealed := err == nil
	if err != nil {
		key, err = os.ReadFile(filepath.Join(probe.KeyDir, unit.Credential))
	}
	if err != nil {
		return errors.New("there is no key: the service has to start it")
	}
	began := time.Now()
	source := system.New()
	log := func(format string, v ...any) { fmt.Fprintf(os.Stderr, format+"\n", v...) }
	if err := source.Watch(); err != nil {
		log("containers that end at once are not seen: %s", err)
	}
	a, err := agent.New(agent.Options{
		Data: unit.Data, Run: unit.RunDir, Inbox: probe.InboxFile, Seats: probe.SeatsDir, Health: filepath.Join(unit.HealthDir, agent.HealthFile),
		Key: strings.TrimSpace(string(key)), Sealed: sealed, Version: version, Source: source,
		Send: send.Send, Alive: send.Alive, Forget: send.Forget, RetryAfter: send.RetryAfter, Dial: agent.Dial, Log: log, Ready: notify, Now: time.Now,
		Elapsed: func() time.Duration { return time.Since(began) },
	})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return a.Run(ctx)
}

// notify tells systemd that the probe runs, and goes on running.
func notify(state string) {
	to := os.Getenv("NOTIFY_SOCKET")
	if to == "" {
		return
	}
	c, err := net.DialUnix("unixgram", nil, &net.UnixAddr{Name: to, Net: "unixgram"})
	if err != nil {
		return
	}
	defer c.Close()
	c.Write([]byte(state))
}

func read(args []string) error {
	f := flag.NewFlagSet("read", flag.ExitOnError)
	since := f.Int64("since", 0, "minutes, events and alerts after this time")
	fine := f.Int64("fine", -1, "also samples of 15 seconds after this time")
	zip := f.Bool("gzip", false, "gzip the answer")
	f.Parse(args)
	lower()
	return agent.Answer(os.Stdout, agent.Ask{
		Data: unit.Data, Run: unit.RunDir, Seats: probe.SeatsDir, Seat: os.Getenv(probe.SeatEnv), Version: version, Since: *since, Fine: *fine, Gzip: *zip, Now: time.Now(),
	})
}
