// Package apps puts apps on servers without a terminal: an image, a compose
// file, a template or a GitHub repo becomes containers on a host, with a
// domain, HTTPS, versions and a way back.
//
// This file holds the words every part uses: types, labels, folders and the
// interfaces that the parts of rounds 2 and 3 implement. It has no
// behaviour.
//
// What runs on a server never needs ferrybox. A small helper on the host
// does each deployment by itself and writes how it went to state.json, so a
// lost connection, or a Mac that sleeps, breaks nothing: ferrybox reads the
// result later.
//
// Nesting: App > Environment > Service > containers. An app never belongs
// to a host; an environment names the hosts it runs on.
package apps

import (
	"context"
	"errors"
	"io"
	"time"
)

// Labels ferrybox puts on what it makes on a server: containers, networks
// and volumes. Rule 3 of the plan: ferrybox changes only what carries
// LabelApp (or LabelProxy) and is in its own record as well.
const (
	// LabelApp is the app's Name.
	LabelApp = "com.phuzle.ferrybox.app"
	// LabelEnvironment is the environment's Name. It is needed because two
	// environments of one app (staging and production) may run on the same
	// host: without it their containers, networks and volumes look the same,
	// and the Docker page could not link a container to the right one.
	LabelEnvironment = "com.phuzle.ferrybox.environment"
	// LabelVersion is the Version's Number, as a decimal string ("7").
	// Containers only: networks and volumes outlive versions.
	LabelVersion = "com.phuzle.ferrybox.version"
	// LabelService is the service's name in the compose file. Containers
	// only.
	LabelService = "com.phuzle.ferrybox.service"
	// LabelProxy marks the server's Caddy container and its volumes, which
	// belong to no app ("caddy").
	LabelProxy = "com.phuzle.ferrybox.proxy"
)

// Folders and files on a server. Everything is owned by root.
//
//	/opt/ferrybox/apps/<app>/.lock                                   one deployment at a time per app
//	/opt/ferrybox/apps/<app>/<environment>/versions/<n>/compose.yaml
//	/opt/ferrybox/apps/<app>/<environment>/versions/<n>/env          0600, the variables with secrets
//	/opt/ferrybox/apps/<app>/<environment>/current                   link to versions/<n>
//	/opt/ferrybox/apps/<app>/<environment>/state.json                see HostState
//	/opt/ferrybox/apps/<app>/<environment>/log/<deployment>.log
//	/opt/ferrybox/caddy/                                             Caddy's config, sites and data; .lock
const (
	ServerRoot = "/opt/ferrybox"
	AppsDir    = ServerRoot + "/apps"
	CaddyDir   = ServerRoot + "/caddy"
	StateFile  = "state.json"
	EnvFile    = "env"
	Current    = "current"
)

// NamePattern is what an app's or an environment's Name must match. Names
// are used in folders, labels, container and network names, so they are
// short, lower case and never change once made (Title is free text).
const NamePattern = `^[a-z][a-z0-9-]{0,29}$`

// DefaultEnvironment is the one environment a new app gets. The dashboard
// hides the level until an app has a second one.
const DefaultEnvironment = "production"

// App is what one deploys.
type App struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"` // NamePattern; never changes
	Title string `json:"title"`
	// Source is where new versions come from by default.
	Source SourceRef `json:"source"`
	// BuildOn is where images of this app are built, when its source needs
	// a build: "" is this Mac, else a host name (part 13).
	BuildOn string `json:"build_on,omitempty"`
	// Services are the app's services with the kind each was given. The
	// compose file of a Version says what they run.
	Services     []Service     `json:"services"`
	Environments []Environment `json:"environments"`
	Created      time.Time     `json:"created"`
}

// HostRef names a host the way the SSH settings do (internal/sshm), e.g.
// "app-1". The host must be switched on for apps (Server).
type HostRef struct {
	Host string `json:"host"`
}

// Environment is one running copy of an app (staging, production) with its
// own hosts, domains, variables, data and current version. Two environments
// share nothing but their app's services and the place backups go.
type Environment struct {
	ID   int64  `json:"id"`
	App  string `json:"app"`
	Name string `json:"name"` // NamePattern; never changes
	// Hosts is a list so that one environment can later spread over several
	// hosts. Rounds 2 to 4 allow exactly one entry: the engine (part 4)
	// refuses any other number on every write (ErrOneHost), and the table
	// apps_environment_hosts has a unique index on the environment until a
	// later migration drops it.
	Hosts   []HostRef `json:"hosts"`
	Domains []Domain  `json:"domains"`
	// Current is the Number of the version that is live; 0 before the first
	// deployment.
	Current int `json:"current"`
	// Variables is the revision of the variables now saved. The live version
	// may have an older one: then the next deployment brings the change.
	Variables int `json:"variables_revision"`
	// Updates says what a new version at the source does (part 12).
	Updates UpdateMode `json:"updates"`
	// Rehearsal is the optional step before the switch (part 10).
	Rehearsal Rehearsal `json:"rehearsal"`
	// Deployment is the running or last deployment, if any.
	Deployment *Deployment `json:"deployment,omitempty"`
	Created    time.Time   `json:"created"`
}

// UpdateMode: what happens when the source has something new.
type UpdateMode string

const (
	UpdateTell   UpdateMode = "tell"   // a notification; the user deploys (default)
	UpdateDeploy UpdateMode = "deploy" // plan and deploy by itself, if the plan needs no yes
)

// Rehearsal is the step that tries a version before anything live is
// touched (part 10). Off by default.
type Rehearsal struct {
	// Mode: "" (off), "network" (the new version on its own network with a
	// copy of the dump) or "command" (the app's own check command).
	Mode string `json:"mode,omitempty"`
	// Command is run in Service's container for Mode "command"; exit 0
	// passes. As argv, never through a shell.
	Service string   `json:"service,omitempty"`
	Command []string `json:"command,omitempty"`
}

// Kind is how a deployment treats a service. ferrybox suggests one from the
// compose file and the user can change it.
type Kind string

const (
	KindWeb    Kind = "web"    // the new copy starts beside the old; Caddy switches when it is healthy
	KindWorker Kind = "worker" // the old one stops, then the new one starts (both at once if Parallel)
	KindJob    Kind = "job"    // runs once before the switch (migrations); fails: nothing is switched
	KindData   Kind = "data"   // databases, queues: never touched by a deployment
)

// Service is a service of an app's compose file, with what ferrybox needs
// to know about it beyond the file.
type Service struct {
	Name string `json:"name"` // as in the compose file
	Kind Kind   `json:"kind"`
	// Port is the container port Caddy sends visitors to (web only).
	Port int `json:"port,omitempty"`
	// Parallel: a worker whose old and new copies may run at once.
	Parallel bool `json:"parallel,omitempty"`
	// Containers are the ones running now, per environment. Read from the
	// host when asked for, never stored.
	Containers []Container `json:"containers,omitempty"`
}

// Container is a container of a service as Docker shows it, found by its
// labels.
type Container struct {
	Host        string    `json:"host"`
	Environment string    `json:"environment"`
	Name        string    `json:"name"`
	Version     int       `json:"version"`
	State       string    `json:"state"`            // Docker's: running, exited...
	Health      string    `json:"health,omitempty"` // Docker's: healthy, unhealthy, starting
	Started     time.Time `json:"started"`
}

// Platform is what an image is built for.
type Platform string

const (
	AMD64 Platform = "linux/amd64"
	ARM64 Platform = "linux/arm64"
)

// Version is what a deployment puts on an environment: ferrybox's copy of
// the compose file, the exact image of every service, and the revision of
// the environment's variables. A version is never changed after it is made:
// there is no route or method that updates one, and its row is only ever
// inserted. Something different is a new version.
//
// Versions are numbered per environment, as the folders on the server are.
// "Put this version on production" makes production's next version from
// another environment's: same Compose and Images (so the same CodeSum),
// production's own variables.
type Version struct {
	ID          int64  `json:"id"`
	App         string `json:"app"`
	Environment string `json:"environment"`
	Number      int    `json:"number"` // 1, 2, 3...: versions/<n> on the server
	// Sum is "sha256:" over CodeSum and Variables: making the same version
	// twice gives the one that exists.
	Sum string `json:"sum"`
	// CodeSum is "sha256:" over Compose and Images only. It is the same in
	// every environment that runs this code, so the screens can say "same
	// as staging v12".
	CodeSum string `json:"code_sum"`
	// Compose is ferrybox's copy of the compose file: container_name and
	// host ports are left out, images are pinned to their digest. No
	// secrets: those are in the env file only. Left out of lists.
	Compose string `json:"compose,omitempty"`
	// Changed lists what ferrybox changed in the user's file, to show.
	Changed   []string   `json:"changed,omitempty"`
	Images    []ImagePin `json:"images"`
	Variables int        `json:"variables_revision"`
	// From is where it came from.
	From VersionFrom `json:"from"`
	Made time.Time   `json:"made"`
}

// ImagePin is the exact image of one service.
type ImagePin struct {
	Service  string   `json:"service"`
	Ref      string   `json:"ref"`    // as written: ghcr.io/example/shop:1.4
	Digest   string   `json:"digest"` // sha256:...
	Platform Platform `json:"platform"`
	// Built: ferrybox built it (part 13); Build is that build's id.
	Build int64 `json:"build,omitempty"`
}

// VersionFrom says what made a version.
type VersionFrom struct {
	Source SourceRef `json:"source"`
	// Revision is the source's own word for what it gave: a commit, a
	// template's version, a tag's digest.
	Revision string `json:"revision,omitempty"`
	// Copy: the version was put here from another environment's.
	CopyOf *VersionRef `json:"copy_of,omitempty"`
	// Back: made by "go back to this one" from an older version.
	Back *VersionRef `json:"back,omitempty"`
}

// VersionRef points at a version of an environment of the same app.
type VersionRef struct {
	Environment string `json:"environment"`
	Number      int    `json:"number"`
}

// Variable is a variable of an environment as the API shows it. A secret's
// value is never in it: Value is "" for a secret, and the secret store,
// not the database, holds it. Only VariableReveal carries one, and only
// when the user asked.
type Variable struct {
	Name   string `json:"name"`
	Secret bool   `json:"secret"`
	// Value is the value of a variable that is not secret.
	Value string `json:"value,omitempty"`
	// Set: a secret has a value (it can be empty).
	Set bool `json:"set,omitempty"`
	// Revision is the revision that last changed it.
	Revision int       `json:"revision"`
	Changed  time.Time `json:"changed"`
}

// VariableChange is one change in a request. Values come in this way and
// never go out the same way.
type VariableChange struct {
	Name   string `json:"name"`
	Value  string `json:"value,omitempty"`
	Secret bool   `json:"secret,omitempty"`
	Remove bool   `json:"remove,omitempty"`
}

// VariableRevision is one saved change of an environment's variables, for
// the history and undo. Old and new values are shown for plain variables
// only; for a secret it says only that it changed.
type VariableRevision struct {
	Revision int            `json:"revision"`
	Made     time.Time      `json:"made"`
	Changes  []VariableDiff `json:"changes"`
}

// VariableDiff is a change of one variable in a revision.
type VariableDiff struct {
	Name   string `json:"name"`
	Change string `json:"change"` // added, changed, removed
	Secret bool   `json:"secret"`
	Old    string `json:"old,omitempty"` // plain variables only
	New    string `json:"new,omitempty"` // plain variables only
}

// VariableReveal is the only answer that holds secret values: the reveal
// route, on a page the dashboard password unlocked.
type VariableReveal struct {
	Revision int               `json:"revision"`
	Values   map[string]string `json:"values"`
}

// EnvEntry is a variable with its value, on its way into the env file on
// the server. It never goes into an API answer: Value is left out of JSON.
type EnvEntry struct {
	Name  string `json:"name"`
	Value string `json:"-"`
}

// State is where a deployment is. The order of a deployment is: waiting,
// checking, fetching, backing_up, rehearsing (optional), migrating (if there
// is a job), switching, verifying, then live. live, went_back and stopped
// are ends. unknown is not an end: ferrybox lost the host and has not yet
// read its state.json.
type State string

const (
	StateWaiting    State = "waiting"    // for the app's lock, or for the helper to start
	StateChecking   State = "checking"   // lock, disk and memory for one extra copy, ports, Caddy
	StateFetching   State = "fetching"   // images by digest, for the host's processor
	StateBackingUp  State = "backing_up" // a dump of each database
	StateRehearsing State = "rehearsing" // optional: the new version apart, or the app's check command
	StateMigrating  State = "migrating"  // job services, once
	StateSwitching  State = "switching"  // per service: start new, health, Caddy, old finishes and stops
	StateVerifying  State = "verifying"  // a request through the real domain
	StateLive       State = "live"       // end: the new version serves
	StateWentBack   State = "went_back"  // end: something failed after the switch began; the old version serves again
	StateStopped    State = "stopped"    // end: stopped before the switch (failed or by the user); the old version never stopped
	StateUnknown    State = "unknown"    // the connection was lost; the host finishes alone and ferrybox reads state.json later
)

// Deployment is the move of an environment to a version.
type Deployment struct {
	ID          int64  `json:"id"`
	App         string `json:"app"`
	Environment string `json:"environment"`
	Host        string `json:"host"`
	// From is the version that was live before; 0 for the first.
	From  int   `json:"from"`
	To    int   `json:"to"`
	State State `json:"state"`
	// Known is the last state read from the host while State is unknown.
	Known State `json:"known,omitempty"`
	// Steps are the states passed so far, with their times.
	Steps []Step `json:"steps"`
	// Why: "user", "source" (UpdateDeploy), "back" (go back to this one),
	// "copy" (put this version on another environment).
	Why string `json:"why"`
	// Code says why it ended other than live, or why it is unknown (Code*
	// constants); Error is the words for a person.
	Code    string     `json:"code,omitempty"`
	Error   string     `json:"error,omitempty"`
	Started time.Time  `json:"started"`
	Ended   *time.Time `json:"ended,omitempty"`
	// Heard is when ferrybox last read the host's state.json for it.
	Heard *time.Time `json:"heard,omitempty"`
}

// Step is one state a deployment passed, or the switch of one service.
type Step struct {
	State   State      `json:"state"`
	Service string     `json:"service,omitempty"`
	Started time.Time  `json:"started"`
	Ended   *time.Time `json:"ended,omitempty"`
	Note    string     `json:"note,omitempty"`
}

// Codes of a deployment that did not end live, or is unknown.
const (
	CodeReplaced    = "replaced"     // stopped while waiting: a newer one took its place
	CodeByUser      = "by_user"      // the user stopped it
	CodeNoHost      = "no_host"      // the helper never started: the host did not answer
	CodeNoRoom      = "no_room"      // not enough disk or memory for one extra copy
	CodePull        = "pull"         // an image could not be fetched
	CodeBackup      = "backup"       // a dump failed
	CodeRehearsal   = "rehearsal"    // the rehearsal failed
	CodeJob         = "job"          // a job service failed; the database is not turned back
	CodeHealth      = "health"       // a new copy never became healthy
	CodeVerify      = "verify"       // the request through the domain failed
	CodeBackFailed  = "back_failed"  // going back failed too: a person must look
	CodeHelperGone  = "helper_gone"  // state.json is not at an end, and the helper no longer runs
	CodeNoAnswer    = "no_answer"    // unknown: the host does not answer yet
	CodeOtherWriter = "other_writer" // state.json names another deployment
)

// HostState is the content of state.json in an environment's folder on the
// server. Only the helper writes it, to a temporary file that is then
// renamed over the old one, after every step. ferrybox only reads it.
type HostState struct {
	Format      int    `json:"format"` // HostStateFormat
	App         string `json:"app"`
	Environment string `json:"environment"`
	Deployment  int64  `json:"deployment"`
	From        int    `json:"from"`
	To          int    `json:"to"`
	State       State  `json:"state"`
	// Current is the version the current link points at now.
	Current int        `json:"current"`
	Steps   []Step     `json:"steps"`
	Code    string     `json:"code,omitempty"`
	Error   string     `json:"error,omitempty"`
	Started time.Time  `json:"started"`
	Updated time.Time  `json:"updated"`
	Ended   *time.Time `json:"ended,omitempty"`
	// Unit is the helper's systemd unit; Helper is the sha256 of the
	// helper's script, so ferrybox knows which one wrote this.
	Unit   string `json:"unit"`
	Helper string `json:"helper"`
}

// HostStateFormat is the format of state.json this ferrybox writes and
// reads. A newer one is shown as unknown, never guessed at.
const HostStateFormat = 1

// Plan is what a deployment will do, shown before anything is done. It
// changes nothing; its Confirm token allows exactly this plan.
type Plan struct {
	App         string       `json:"app"`
	Environment string       `json:"environment"`
	Host        string       `json:"host"`
	From        int          `json:"from"`
	To          *Version     `json:"to"` // made when the deployment starts; Number is the next free one
	Services    []PlanChange `json:"services"`
	// Variables lists the variables that change since the live version.
	Variables []VariableDiff `json:"variables,omitempty"`
	Room      Room           `json:"room"`
	// Backups are the data services dumped first.
	Backups   []string `json:"backups,omitempty"`
	Rehearsal bool     `json:"rehearsal"`
	// Gap: the update stops services for a moment (round 2's compose up, a
	// worker that is not Parallel).
	Gap      bool     `json:"gap"`
	Warnings []string `json:"warnings,omitempty"`
	// Refused says why it cannot be done; Confirm is then empty.
	Refused string     `json:"refused,omitempty"`
	Confirm string     `json:"confirm,omitempty"`
	Expires *time.Time `json:"expires,omitempty"`
}

// PlanChange is what happens to one service.
type PlanChange struct {
	Service string `json:"service"`
	Kind    Kind   `json:"kind"`
	// Change: new, image, config, same, removed.
	Change string `json:"change"`
	Old    string `json:"old,omitempty"`
	New    string `json:"new,omitempty"`
}

// Room is what the host has and what one extra copy needs, in bytes.
type Room struct {
	DiskFree   int64 `json:"disk_free"`
	DiskNeeded int64 `json:"disk_needed"`
	MemFree    int64 `json:"memory_free"`
	MemNeeded  int64 `json:"memory_needed"`
}

// Domain is a name that leads to a web service of an environment.
type Domain struct {
	Name    string `json:"name"` // shop.example.com
	Service string `json:"service,omitempty"`
	// RedirectTo sends visitors on to another domain of the environment
	// (www.example.com to example.com); Service is then "".
	RedirectTo string `json:"redirect_to,omitempty"`
	// Password: a password is asked for in front of the site. The hash is
	// in the secret store, never here.
	Password bool         `json:"password,omitempty"`
	DNS      DomainCheck  `json:"dns"`
	Cert     *Certificate `json:"certificate,omitempty"`
}

// DomainCheck is whether a domain leads to its host, checked before a
// certificate is asked for (Let's Encrypt allows few failures).
type DomainCheck struct {
	// State: ok, missing, wrong, unchecked.
	State string `json:"state"`
	// Want is the record that should be there; Have what DNS answers.
	Want    Record    `json:"want"`
	Have    []string  `json:"have,omitempty"`
	Ports   bool      `json:"ports"` // 80 and 443 reach Caddy
	Checked time.Time `json:"checked"`
}

// Certificate is a certificate Caddy holds for a domain.
type Certificate struct {
	Domain    string    `json:"domain"`
	Issuer    string    `json:"issuer"`
	NotBefore time.Time `json:"not_before"`
	NotAfter  time.Time `json:"not_after"`
	// RenewError is the last failed renewal, until one works.
	RenewError string `json:"renew_error,omitempty"`
}

// Server is a host and whether it may take apps. A host is off limits until
// "Use this server for apps" is switched on; that is refused while
// something not ours holds port 80 or 443.
type Server struct {
	Host     string     `json:"host"`
	On       bool       `json:"on"`
	Since    *time.Time `json:"since,omitempty"`
	Platform Platform   `json:"platform,omitempty"`
	// Proxy is Caddy's version there; "" when it is not set up.
	Proxy string `json:"proxy,omitempty"`
	// Blocked says why it cannot be switched on, e.g. what holds port 443.
	Blocked string `json:"blocked,omitempty"`
	Apps    int    `json:"apps"`
}

// SourceKind is where a version's inputs come from.
type SourceKind string

const (
	SourceTemplate SourceKind = "template" // part 6
	SourceImage    SourceKind = "image"    // part 4
	SourceCompose  SourceKind = "compose"  // part 4
	SourceGitHub   SourceKind = "github"   // part 12
)

// SourceRef says where to take a version's inputs from. Only the fields of
// its Kind are set.
type SourceRef struct {
	Kind SourceKind `json:"kind"`
	// Template: its name, and the answers to its questions (no secrets:
	// made-up passwords go straight to the variables).
	Template string            `json:"template,omitempty"`
	Answers  map[string]string `json:"answers,omitempty"`
	// Image: e.g. ghcr.io/example/shop:latest.
	Image string `json:"image,omitempty"`
	// Compose: the file as the user gave it (stored with the app).
	Compose string `json:"compose,omitempty"`
	// GitHub: "owner/repo", the branch, and the compose file or Dockerfile
	// in it.
	Repo   string `json:"repo,omitempty"`
	Branch string `json:"branch,omitempty"`
	Path   string `json:"path,omitempty"`
}

// Inputs are what a Source gives for a new version.
type Inputs struct {
	// Compose is the compose file as the source has it, before ferrybox's
	// changes.
	Compose string `json:"compose"`
	// Images are those to pin. An image that must be built first has no
	// Digest yet; its BuildRequest is in Builds.
	Images []ImagePin `json:"images"`
	// Builds are what a Builder must make first (a repo with a Dockerfile).
	Builds []BuildRequest `json:"builds,omitempty"`
	// Services are the kinds the source suggests (a template knows them).
	Services []Service `json:"services,omitempty"`
	// Revision is the source's word for this (a commit, a template version).
	Revision string `json:"revision"`
}

// Source is where a version's inputs come from: a template, an image, a
// compose file or a GitHub repo. Image and compose: part 4; template: part
// 6; GitHub: part 12.
type Source interface {
	// Kind is the SourceKind it serves.
	Kind() SourceKind
	// Fetch gives the inputs of a new version for ref, at the source's
	// newest revision.
	Fetch(ctx context.Context, ref SourceRef) (Inputs, error)
	// Latest gives the source's newest revision for ref without fetching
	// it, cheaply (GitHub with an ETag, a registry's digest for a tag), so
	// ferrybox can say "a new version" or deploy it (UpdateMode).
	Latest(ctx context.Context, ref SourceRef) (string, error)
}

// BuildRequest is one image to build (part 13). Dockerfile only.
type BuildRequest struct {
	App     string `json:"app"`
	Service string `json:"service"`
	// Dir is the source on the builder; Dockerfile is relative to it.
	Dir        string   `json:"dir"`
	Dockerfile string   `json:"dockerfile"`
	Platform   Platform `json:"platform"`
	// Tag is what the image is called on the server.
	Tag string `json:"tag"`
	// Args are build arguments; never secrets.
	Args   map[string]string `json:"args,omitempty"`
	Limits BuildLimits       `json:"limits"`
	// NoCache builds without the builder's cache.
	NoCache bool `json:"no_cache,omitempty"`
}

// BuildLimits keep a build from starving what runs on the builder.
type BuildLimits struct {
	Memory  int64         `json:"memory"` // bytes
	CPUs    float64       `json:"cpus"`
	Timeout time.Duration `json:"timeout"`
}

// BuildResult is a finished image.
type BuildResult struct {
	ID       int64         `json:"id"`
	Tag      string        `json:"tag"`
	Digest   string        `json:"digest"`
	Platform Platform      `json:"platform"`
	Size     int64         `json:"size"`
	Took     time.Duration `json:"took"`
}

// Delivery is how a built image gets to the server.
type Delivery string

const (
	ByRegistry Delivery = "registry" // push, and the server pulls with its login
	BySSH      Delivery = "ssh"      // only the layers the server lacks, over ssh
)

// Builder builds images: on this Mac (Colima, Rosetta for amd64) or on a
// host over ssh. Part 13.
type Builder interface {
	// Host is where it builds: "" for this Mac, else a host name.
	Host() string
	// Platforms are those it can build for.
	Platforms(ctx context.Context) ([]Platform, error)
	// Build builds req and writes the build's output to log as it comes.
	// The cache is the builder's own and is kept between builds.
	Build(ctx context.Context, req BuildRequest, log io.Writer) (BuildResult, error)
	// Send gets a built image to host, by the delivery given.
	Send(ctx context.Context, img BuildResult, host HostRef, by Delivery, log io.Writer) error
}

// Zone is a DNS zone a provider serves.
type Zone struct {
	ID       string `json:"id"` // the provider's id
	Name     string `json:"name"`
	Provider string `json:"provider"`
}

// Record is one DNS record set: one name and type with all its values.
type Record struct {
	Name   string   `json:"name"` // full name: shop.example.com
	Type   string   `json:"type"` // A, AAAA, CNAME, TXT, MX...
	Values []string `json:"values"`
	TTL    int      `json:"ttl"`
	// Ours: ferrybox made it and has it in its own record.
	Ours bool `json:"ours,omitempty"`
}

// Errors of the interfaces. Implementations wrap them; test with errors.Is.
var (
	// ErrExists: a record was to be made where none was expected, and one
	// is there.
	ErrExists = errors.New("there is a record of that name and type already")
	// ErrChanged: what is there is not what the change was planned on.
	ErrChanged = errors.New("it changed since ferrybox looked; look again")
	// ErrOneHost: an environment must have exactly one host for now.
	ErrOneHost = errors.New("an environment has exactly one host for now")
)

// DNS is a DNS provider: Cloudflare (stdlib HTTP, a token for picked zones)
// or Route 53 (the AWS CLI). Part 11. Every change is shown first and can
// be undone; MX, TXT and NS need a second yes, which the caller asks.
type DNS interface {
	// Provider names it: "cloudflare", "route53".
	Provider() string
	Zones(ctx context.Context) ([]Zone, error)
	Records(ctx context.Context, zone Zone) ([]Record, error)
	// Set makes the record want. With was nil nothing is expected there:
	// the record is created, never upserted, and ErrExists comes back if
	// one is there. Otherwise was must be what is there now, or ErrChanged.
	Set(ctx context.Context, zone Zone, was *Record, want Record) error
	// Delete removes exactly r, or gives ErrChanged if what is there
	// differs.
	Delete(ctx context.Context, zone Zone, r Record) error
}

// Site is what Caddy serves for one environment on a server.
type Site struct {
	App         string   `json:"app"`
	Environment string   `json:"environment"`
	Domains     []Domain `json:"domains"`
	// Upstreams are where a web service's visitors go, per service:
	// "<container>:<port>" on the app's network.
	Upstreams map[string][]string `json:"upstreams"`
}

// Proxy is the server's Caddy: one container per server, its own config
// folder, admin API on a unix socket. Part 5.
//
// During a deployment ferrybox does not call Load: it puts the new
// version's site file into versions/<n>/ and the helper on the host loads
// it at the switch, so the switch needs no connection. Load is for changes
// outside a deployment (a domain added, a password set).
type Proxy interface {
	// SiteFile is the file for one environment in Caddy's sites folder:
	// its name and its content. It only makes text; nothing is sent.
	SiteFile(ctx context.Context, s Site) (name string, content []byte, err error)
	// Load writes the site files given into Caddy's folder on host and has
	// Caddy load the whole config through its admin socket, under Caddy's
	// lock. A config Caddy refuses leaves the old one running.
	Load(ctx context.Context, host HostRef, files map[string][]byte) error
	// Check looks whether domain leads to host and ports 80 and 443 reach
	// Caddy, before a certificate is asked for.
	Check(ctx context.Context, host HostRef, domain string) (DomainCheck, error)
	// Certificates are those Caddy holds on host, with their dates.
	Certificates(ctx context.Context, host HostRef) ([]Certificate, error)
}
