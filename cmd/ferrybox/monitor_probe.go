package main

import (
	"github.com/Phuzle/ferrybox/internal/alerts"
	"github.com/Phuzle/ferrybox/internal/monitor"
	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/probe/dist"
	"github.com/Phuzle/ferrybox/internal/probe/unit"
)

// addProbe gives the monitoring the program that it puts on servers. A build
// without it (scripts/build-probe.sh) says so when one is wanted.
func addProbe(m *monitor.Service) {
	m.Scripts, m.Binary, m.Seal = probeScripts{}, dist.Binary, probe.Seal
	if v := dist.Version(); v != "" {
		m.Version = v
	}
}

// probeScripts are the probe's own, as the monitoring wants them.
type probeScripts struct{}

func (probeScripts) Check() string { return unit.CheckScript() }

func (probeScripts) ParseCheck(out string) (monitor.Found, error) {
	f, err := unit.ParseCheck(out)
	return monitor.Found{OS: f.OS, Kernel: f.Kernel, Arch: f.Arch, Systemd: f.Systemd, Root: f.Root, Docker: f.Docker, Reason: f.Reason}, err
}

func (probeScripts) Install(dir, sha256, sshUser string, health bool) string {
	return unit.InstallScript(unit.Install{Dir: dir, SHA256: sha256, SSHUser: sshUser, Health: health})
}

func (probeScripts) Remove() string                  { return unit.RemoveScript() }
func (probeScripts) PutConfig() string               { return unit.PutConfig() }
func (probeScripts) Step(line string) (string, bool) { return unit.StepOf(line) }

func (probeScripts) Files(health bool) []monitor.File {
	out := []monitor.File{}
	for _, f := range unit.Files(health) {
		out = append(out, monitor.File{Path: f.Path, What: f.What})
	}
	return out
}

// joinMonitoring has the alerts hear of the monitored servers, and the
// servers get the rules and channels from the alerts.
func joinMonitoring(m *monitor.Service, a *alerts.Service) {
	m.OnReport(func(host string, r monitor.Report) { a.Heard(host, r.At, r.Head, r.Alerts, r.Names) })
	m.OnRename(a.Renamed)
	m.SetConfig(a.Config)
	a.Visit = m.Visit
	a.Servers = func() ([]alerts.Server, bool) {
		if !m.Known() {
			return nil, false
		}
		out := []alerts.Server{}
		for _, h := range m.Hosts() {
			out = append(out, alertServer(h))
		}
		return out, true
	}
}

func alertServer(h monitor.Host) alerts.Server {
	return alerts.Server{
		Host:      h.Host,
		On:        h.State != monitor.StateOff,
		Answers:   h.State == monitor.StateOK || h.State == monitor.StateStopped || h.State == monitor.StateOutdated,
		Unreached: h.State == monitor.StateQuiet && h.Code == monitor.CodeSSH,
		Stopped:   h.State == monitor.StateStopped,
		Old:       h.State == monitor.StateOutdated,
	}
}
