// Package apps puts apps on hosts without a terminal: an image, a compose
// file, a template or code (a repo or a folder) becomes containers on a
// host, with domains, HTTPS, versions and a way back.
//
// This file holds the words every part uses: types, labels, folders, names
// and the interfaces that the parts of rounds 2 and 3 implement. It has no
// behaviour.
//
// What runs on a host never needs ferrybox. A small helper on the host does
// each deployment by itself and writes how it went to state.json, so a lost
// connection, or a Mac that sleeps, breaks nothing: ferrybox reads the
// result later.
//
// Nesting: App > Environment > Service > containers. An app never belongs
// to a host; an environment names the hosts it runs on.
package apps

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"
)

// Labels ferrybox puts on what it makes on a host: containers, networks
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
	// LabelProxy marks the host's Caddy container and its volumes, which
	// belong to no app ("caddy").
	LabelProxy = "com.phuzle.ferrybox.proxy"
)

// Folders and files on a host. Everything is owned by root.
//
//	/opt/ferrybox/owner                                    Owner: which ferrybox manages this host
//	/opt/ferrybox/apps/.lock                               one deployment at a time per host
//	/opt/ferrybox/apps/<app>/<env>/versions/<n>/compose.yaml  web, worker and job services
//	/opt/ferrybox/apps/<app>/<env>/versions/<n>/.env       0600, the version's variables
//	/opt/ferrybox/apps/<app>/<env>/data/compose.yaml       data services, a project of their own
//	/opt/ferrybox/apps/<app>/<env>/data/.env               0600
//	/opt/ferrybox/apps/<app>/<env>/current                 link to versions/<n>
//	/opt/ferrybox/apps/<app>/<env>/state.json              see HostState
//	/opt/ferrybox/apps/<app>/<env>/deployments/<id>/       plan.json, site.caddy, log; last 20 kept
//	/opt/ferrybox/caddy/                                   Caddyfile, sites/ (0700), data/, config/, run/, .lock
//
// A version's folder holds only what never changes: plan.json and the site
// file belong to a deployment, because domains belong to the environment and
// change without a new version. Going back to version 5 keeps today's
// domains.
const (
	ServerRoot     = "/opt/ferrybox"
	OwnerFile      = ServerRoot + "/owner"
	AppsDir        = ServerRoot + "/apps"
	HostLock       = AppsDir + "/.lock"
	CaddyDir       = ServerRoot + "/caddy"
	CaddySites     = CaddyDir + "/sites" // 0700; each site file 0600 (it holds a password hash)
	CaddyRun       = CaddyDir + "/run"   // mounted as a folder: Caddy makes admin.sock new at each start
	CaddySocket    = CaddyRun + "/admin.sock"
	VersionsDir    = "versions"
	DataDir        = "data"
	DeploymentsDir = "deployments"
	StateFile      = "state.json"
	// EnvFile is the variables file next to each compose file. Compose
	// reads .env from the compose file's folder (also through the current
	// link) for ${NAME} in the file. Values are written in single quotes,
	// with ' escaped, so that $ stays a $. It is never given to services as
	// env_file: see Service.Env.
	EnvFile = ".env"
	Current = "current"
	// KeepVersions is how many versions stay on a host (folders and images);
	// KeepDeployments how many deployment folders.
	KeepVersions    = 5
	KeepDeployments = 20
)

// Owner is the content of OwnerFile: the ferrybox installation that manages
// the host. Another installation (a colleague's, or the dev build) is
// refused with ErrOtherOwner, naming the owner. Taking a host over comes
// later.
type Owner struct {
	ID   string `json:"id"`   // random, made once per installation
	Name string `json:"name"` // for the message: "managed by …"
}

// NamePattern is what an app's or an environment's Name must match. Names
// are used in folders, labels, container and network names, so they are
// short, lower case and never change once made (Title is free text). They
// never hold "_", which joins them in Docker names below.
const NamePattern = `^[a-z][a-z0-9-]{0,29}$`

// Docker names, joined with "_" so that app "shop" with environment
// "eu-production" and app "shop-eu" with "production" never meet. Use with
// fmt.Sprintf.
const (
	ContainerName = "%s_%s_%s_v%d"       // app, environment, service, version: shop_production_web_v7
	DataContainer = "%s_%s_%s"           // app, environment, data service: shop_production_db
	ProjectName   = "%s_%s_v%d"          // compose project of a version
	DataProject   = "%s_%s_data"         // compose project of the data services
	NetworkName   = "fbx_%s_%s"          // one per environment: fbx_shop_production
	VolumeName    = "%s_%s_%s"           // app, environment, volume
	UnitName      = "ferrybox-app-%d-%s" // deployment id, Run
	CaddyName     = "fbx-caddy"          // the host's Caddy container
)

// ReservedNames can't be app names: each is a literal path segment under
// /v1/apps/ or the dashboard's /apps/, which would hide an app of that name.
// Part 4 tests the list against its routes. Sorted.
var ReservedNames = []string{
	"builds",
	"check",
	"code",
	"deployments",
	"domains",
	"github",
	"hosts",
	"new",
	"registry-logins",
	"templates",
}

// DefaultEnvironment is the one environment a new app gets. The dashboard
// hides the level until an app has a second one.
const DefaultEnvironment = "production"

// App is what one deploys.
type App struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"` // NamePattern, not in ReservedNames; never changes
	Title string `json:"title"`
	// Source is where new versions come from by default.
	Source SourceRef `json:"source"`
	// BuildOn is where images of this app are built, when its source needs
	// a build: "" is this Mac, else a host name (part 13).
	BuildOn string `json:"build_on,omitempty"`
	// Services are the app's services as they are set now. The next version
	// copies them; each Version keeps its own (Version.Services).
	Services     []Service     `json:"services"`
	Environments []Environment `json:"environments"`
	Created      time.Time     `json:"created"`
}

// HostRef names a host the way the SSH settings do (internal/sshm), e.g.
// "app-1". The host must be switched on for apps (Host).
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
	Hosts []HostRef `json:"hosts"`
	// Domains belong to the environment, not to a version. While one of its
	// deployments runs, a change of its domains or passwords waits or is
	// refused (ErrDeploying).
	Domains []Domain `json:"domains"`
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
	// ProxyError is the last failed load of its sites into Caddy, in words;
	// "" when Caddy has what the record says.
	ProxyError string `json:"proxy_error,omitempty"`
	// Stopped: Stop stopped it; Start, or a version that runs, ends that.
	Stopped bool      `json:"stopped,omitempty"`
	Created time.Time `json:"created"`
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
	KindWeb    Kind = "web"    // Parallel: the new copy starts beside the old; Caddy switches when it is healthy
	KindWorker Kind = "worker" // the old one stops, then the new one starts (both at once if Parallel)
	KindJob    Kind = "job"    // runs once before the switch (migrations); fails: nothing is switched
	KindData   Kind = "data"   // databases, queues: never touched by a deployment
)

// Runtime is how a service's code runs. All but RuntimeDocker, RuntimeCompose
// and RuntimeImage get a Dockerfile written by ferrybox, which becomes part
// of the version (Version.Written): the host still runs plain Docker.
type Runtime string

const (
	RuntimeDocker  Runtime = "docker"  // the service's own Dockerfile
	RuntimeCompose Runtime = "compose" // a service as the user's compose file has it
	RuntimeNode    Runtime = "node"    // npm ci, npm run build, npm start
	RuntimeBun     Runtime = "bun"     // bun install, bun run start
	RuntimePM2     Runtime = "pm2"     // pm2-runtime with ecosystem.config.js
	RuntimeGo      Runtime = "go"      // go build, a small image with the binary
	RuntimePython  Runtime = "python"  // pip install, then the start command
	RuntimeStatic  Runtime = "static"  // a build folder served by Caddy
	RuntimeImage   Runtime = "image"   // a ready image from a registry
)

// Service is a service of an app, with what ferrybox needs to know about it
// beyond the compose file.
type Service struct {
	Name string `json:"name"` // as in the compose file
	Kind Kind   `json:"kind"`
	// Port is the container port Caddy sends visitors to (web only).
	Port int `json:"port,omitempty"`
	// Parallel: old and new copies may run at once during a deployment.
	// ferrybox sets it when the service is made: true for web, false for
	// workers, and false for a web service that writes to a named volume
	// (Volumes): two copies on one SQLite file or upload folder can damage
	// it. The user may switch it. A web service that is not Parallel stops,
	// then starts: a short gap in which Caddy answers "Updating" (503 with
	// Retry-After) instead of holding requests, and the plan says so (Gap).
	Parallel bool `json:"parallel"`
	// Volumes are the named volumes it writes to, read from the compose file.
	Volumes []string `json:"volumes,omitempty"`
	// Runtime is how its code runs; Path its folder in the repo or folder of
	// a code source ("" is the top).
	Runtime Runtime `json:"runtime,omitempty"`
	Path    string  `json:"path,omitempty"`
	// Env names the environment's variables this service gets, for image and
	// code services. A service of the user's compose file gets what its
	// file asks for with ${NAME}, nothing more. No service gets them all.
	Env []string `json:"env,omitempty"`
	// Containers are the ones running now, per environment. Read from the
	// host when asked for, never stored, never in a Version.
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
// the compose file, the exact image of every service, the services as they
// were set, the files ferrybox wrote, and the revision of the environment's
// variables. A version is never changed after it is made: there is no route
// or method that updates one, and its row is only ever inserted. Something
// different is a new version.
//
// Versions are numbered per environment, as the folders on the host are.
// "Put this version on production" makes production's next version from
// another environment's: same code (so the same CodeSum), production's own
// variables.
type Version struct {
	ID          int64  `json:"id"`
	App         string `json:"app"`
	Environment string `json:"environment"`
	Number      int    `json:"number"` // 1, 2, 3...: versions/<n> on the host
	// Sum is "sha256:" over CodeSum and Variables: making the same version
	// twice gives the one that exists.
	Sum string `json:"sum"`
	// CodeSum is "sha256:" over Compose, Images, Services and Written. It is
	// the same in every environment that runs this code, so the screens can
	// say "same as staging v12".
	CodeSum string `json:"code_sum"`
	// Compose is ferrybox's copy of the compose file: container_name and
	// host ports are left out, images are pinned to their digest, data
	// services are moved to their own file. No secrets: those are in .env
	// only. Left out of lists.
	Compose string `json:"compose,omitempty"`
	// Changed lists what ferrybox changed in the user's file, to show.
	Changed []string   `json:"changed,omitempty"`
	Images  []ImagePin `json:"images"`
	// Services are the services as they were set for this version: kind,
	// port, Parallel, runtime. Going back to it uses these, not today's.
	Services []Service `json:"services"`
	// Written are the files ferrybox wrote for it (a Dockerfile where the
	// code had none). Shown, never changed later.
	Written   []WrittenFile `json:"written,omitempty"`
	Variables int           `json:"variables_revision"`
	// From is where it came from.
	From VersionFrom `json:"from"`
	Made time.Time   `json:"made"`
}

// WrittenFile is a file ferrybox wrote into a service's build.
type WrittenFile struct {
	Service string `json:"service"`
	Path    string `json:"path"` // relative to the service's Path: "Dockerfile"
	Content string `json:"content"`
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
	// CopyOf: the version was put here from another environment's.
	CopyOf *VersionRef `json:"copy_of,omitempty"`
	// Back: made by going back with "Keep today's variables": the older
	// version's code with today's variables. Plain going back deploys the
	// older version itself, with its own variables, and makes no new one.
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

// EnvEntry is a variable with its value, on its way into .env on the host.
// It never goes into an API answer: Value is left out of JSON.
type EnvEntry struct {
	Name  string `json:"name"`
	Value string `json:"-"`
}

// State is where a deployment is. The order of a deployment is: waiting,
// checking, fetching, backing_up, rehearsing (optional), migrating (if there
// is a job), switching, verifying, then live. live, went_back, stopped and
// broken are ends. unknown is not an end: ferrybox lost the host and has not
// yet read its state.json.
type State string

const (
	StateWaiting    State = "waiting"    // in ferrybox's queue or for the host's lock, or for the helper to start
	StateChecking   State = "checking"   // owner, disk and memory for one extra copy, ports, Caddy
	StateFetching   State = "fetching"   // images by digest, for the host's processor
	StateBackingUp  State = "backing_up" // a dump of each database
	StateRehearsing State = "rehearsing" // optional: the new version apart, or the app's check command
	StateMigrating  State = "migrating"  // job services, once
	StateSwitching  State = "switching"  // per service: start new, health, Caddy, old finishes and stops
	StateVerifying  State = "verifying"  // a request through the real domain
	StateLive       State = "live"       // end: the new version serves
	StateWentBack   State = "went_back"  // end: failed after the switch began; the old version really serves again
	StateStopped    State = "stopped"    // end: stopped before the switch (failed or by the user); the old version never stopped
	StateBroken     State = "broken"     // end: going back failed too; a person must look (code back_failed)
	StateUnknown    State = "unknown"    // the connection was lost; the host finishes alone and ferrybox reads state.json later
)

// Deployment is the move of an environment to a version.
//
// POST …/deployments/{id}/stop also gets out of the dead ends: on a
// deployment that is broken, or unknown with code helper_gone (the host
// restarted in the middle), it starts a new helper that brings From back.
type Deployment struct {
	ID int64 `json:"id"`
	// Run is random, made with the deployment. A restored database can give
	// an id again; Run tells two deployments with one id apart, in
	// state.json and in the helper's unit name.
	Run         string `json:"run"`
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
	CodeOtherOwner  = "other_owner"  // another ferrybox manages the host (OwnerFile)
	CodeNoRoom      = "no_room"      // not enough disk or memory for one extra copy
	CodePull        = "pull"         // an image could not be fetched
	CodeBackup      = "backup"       // a dump failed
	CodeRehearsal   = "rehearsal"    // the rehearsal failed
	CodeJob         = "job"          // a job service failed; the database is not turned back
	CodeHealth      = "health"       // a new copy never became healthy
	CodeVerify      = "verify"       // the request through the domain failed
	CodeBackFailed  = "back_failed"  // with StateBroken: going back failed too
	CodeHelperGone  = "helper_gone"  // the unit is not active, then state.json is not at an end
	CodeNoAnswer    = "no_answer"    // unknown: the host does not answer yet
	CodeOtherWriter = "other_writer" // state.json names another deployment (id or run)
)

// HostState is the content of state.json in an environment's folder on the
// host. Only the helper writes it, to a temporary file that is then renamed
// over the old one, after every step. ferrybox only reads it.
//
// To tell a dead helper from a finished one, ferrybox asks systemctl
// is-active for Unit first and reads state.json after: the other way round,
// a helper that ends in between would look killed.
type HostState struct {
	Format      int    `json:"format"` // HostStateFormat
	App         string `json:"app"`
	Environment string `json:"environment"`
	Deployment  int64  `json:"deployment"`
	Run         string `json:"run"` // Deployment.Run; both must match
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
	// Unit is the helper's systemd unit (UnitName); Helper is the sha256 of
	// the helper's script, so ferrybox knows which one wrote this.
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
	To          *Version     `json:"to"` // a new one is made when the deployment starts; Number is the next free one
	Services    []PlanChange `json:"services"`
	// Variables lists the variables that change since the live version.
	// Going back: the older version's own variables, unless KeepVariables.
	Variables []VariableDiff `json:"variables,omitempty"`
	// KeepVariables: going back with today's variables ("Keep today's
	// variables"): a new version with From.Back.
	KeepVariables bool `json:"keep_variables,omitempty"`
	Room          Room `json:"room"`
	// Backups are the data services dumped first.
	Backups   []string `json:"backups,omitempty"`
	Rehearsal bool     `json:"rehearsal"`
	// Gap: the update stops a service for a moment (a worker or web service
	// that is not Parallel). The services are marked in Services.
	Gap      bool     `json:"gap"`
	Warnings []string `json:"warnings,omitempty"`
	// Reads are the variables the version's file reads (\${NAME}): New app
	// lists them (T-116 should 13).
	Reads []string `json:"reads,omitempty"`
	// Missing: the variables the file needs that have no value; the plan
	// is refused until they have one.
	Missing []string `json:"missing,omitempty"`
	// Domains are a new app's domains with their DNS check (section 10).
	Domains []Domain `json:"domains,omitempty"`
	// Refused says why it cannot be done; Confirm is then empty.
	Refused string     `json:"refused,omitempty"`
	Confirm string     `json:"confirm,omitempty"`
	Expires *time.Time `json:"expires,omitempty"`
}

// PlanChange is what happens to one service.
type PlanChange struct {
	Service string `json:"service"`
	Kind    Kind   `json:"kind"`
	// Change: new, image, config, same, removed, or kept: a data service
	// that differs in the new file and stays as it is, because a
	// deployment never changes one.
	Change string `json:"change"`
	Old    string `json:"old,omitempty"`
	New    string `json:"new,omitempty"`
	// Gap: this service stops before its new copy starts.
	Gap bool `json:"gap,omitempty"`
}

// Room is what the host has and what one extra copy needs, in bytes.
type Room struct {
	DiskFree   int64 `json:"disk_free"`
	DiskNeeded int64 `json:"disk_needed"`
	MemFree    int64 `json:"memory_free"`
	MemNeeded  int64 `json:"memory_needed"`
}

// Domain is a name that leads to a web service of an environment. A web
// service may have any number of them.
type Domain struct {
	Name    string `json:"name"` // shop.example.com
	Service string `json:"service,omitempty"`
	// RedirectTo sends visitors on to another domain of the environment
	// (www.example.com to example.com); Service is then "".
	RedirectTo string `json:"redirect_to,omitempty"`
	// HTTP: plain HTTP on port 80, no certificate, for a private network or
	// behind a proxy that does HTTPS. Default HTTPS.
	HTTP bool `json:"http,omitempty"`
	// Password: a password is asked for in front of the site. The hash is
	// in the secret store and in the 0600 site file, never here.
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
	Want  Record   `json:"want"`
	Have  []string `json:"have,omitempty"`
	Ports bool     `json:"ports"` // 80 and 443 (80 only for HTTP) reach Caddy
	// Closed are the addresses whose port 80 or 443 did not reach Caddy.
	Closed  []string  `json:"closed,omitempty"`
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

// Host is a host and whether it may take apps. A host is off limits until
// "Use this host for apps" is switched on; that is refused while something
// not ours holds port 80 or 443, or another ferrybox owns it (OwnerFile).
type Host struct {
	Host     string     `json:"host"`
	On       bool       `json:"on"`
	Since    *time.Time `json:"since,omitempty"`
	Platform Platform   `json:"platform,omitempty"`
	// Proxy is Caddy's version there; "" when it is not set up.
	Proxy string `json:"proxy,omitempty"`
	// Blocked says why it cannot be switched on, e.g. what holds port 443,
	// or "managed by …".
	Blocked string `json:"blocked,omitempty"`
	Apps    int    `json:"apps"`
}

// SourceKind is where a version's inputs come from.
type SourceKind string

const (
	SourceTemplate SourceKind = "template" // part 6
	SourceImage    SourceKind = "image"    // part 4
	SourceCompose  SourceKind = "compose"  // part 4
	SourceCode     SourceKind = "code"     // part 12: a repo or a folder, built (part 13)
)

// CodeVia is how ferrybox reaches a code source.
type CodeVia string

const (
	ViaGH     CodeVia = "gh"     // the GitHub CLI's sign-in on this Mac
	ViaFolder CodeVia = "folder" // a folder with git on this Mac; builds what is committed, never unsaved changes
	ViaApp    CodeVia = "app"    // ferrybox's own GitHub App: picked repos, commit statuses
	ViaGit    CodeVia = "git"    // any git URL over https or ssh, with the user's keys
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
	// Code: Via, then Repo ("owner/repo", gh and app), Folder (a path on
	// this Mac) or URL (git), and the branch. URL is https:// or ssh only
	// (ssh:// or user@host:path); never one that starts with "-" or uses
	// ext::, and never one with credentials in it: those are refused before
	// they are stored or logged.
	Via    CodeVia `json:"via,omitempty"`
	Repo   string  `json:"repo,omitempty"`
	Folder string  `json:"folder,omitempty"`
	URL    string  `json:"url,omitempty"`
	Branch string  `json:"branch,omitempty"`
}

// Inputs are what a Source gives for a new version.
type Inputs struct {
	// Compose is the compose file as the source has it, before ferrybox's
	// changes ("" for code without one: ferrybox writes it).
	Compose string `json:"compose"`
	// Images are those to pin. An image that must be built first has no
	// Digest yet; its BuildRequest is in Builds.
	Images []ImagePin `json:"images"`
	// Builds are what a Builder must make first.
	Builds []BuildRequest `json:"builds,omitempty"`
	// Services are those the source found, with kinds, runtimes and folders
	// it suggests (a template knows them; code is read folder by folder).
	Services []Service `json:"services,omitempty"`
	// Written are the files ferrybox wrote (Dockerfiles), to show.
	Written []WrittenFile `json:"written,omitempty"`
	// Revision is the source's word for this (a commit, a template version).
	Revision string `json:"revision"`
}

// Source is where a version's inputs come from: a template, an image, a
// compose file or code. Image and compose: part 4; template: part 6; code:
// part 12.
type Source interface {
	// Kind is the SourceKind it serves.
	Kind() SourceKind
	// Fetch gives the inputs of a new version for ref, at the source's
	// newest revision.
	Fetch(ctx context.Context, ref SourceRef) (Inputs, error)
	// Latest gives the source's newest revision for ref without fetching
	// it, cheaply (git ls-remote, GitHub with an ETag, a registry's digest
	// for a tag), so ferrybox can say "a new version" or deploy it.
	Latest(ctx context.Context, ref SourceRef) (string, error)
}

// BuildRequest is one image to build (part 13). Services built from one
// folder with one runtime share one image and one request.
type BuildRequest struct {
	App      string   `json:"app"`
	Services []string `json:"services"`
	Runtime  Runtime  `json:"runtime"`
	// Dir is the source on the builder; Dockerfile is relative to it. A
	// Dockerfile ferrybox wrote (Version.Written) is put there first.
	Dir        string   `json:"dir"`
	Dockerfile string   `json:"dockerfile"`
	Platform   Platform `json:"platform"`
	// Tag is what the image is called on the host.
	Tag string `json:"tag"`
	// Args are build arguments; never secrets.
	Args   map[string]string `json:"args,omitempty"`
	Limits BuildLimits       `json:"limits"`
	// NoCache builds without the builder's cache.
	NoCache bool `json:"no_cache,omitempty"`
}

// BuildLimits keep a build from starving what runs on the builder.
type BuildLimits struct {
	Memory         int64   `json:"memory"` // bytes
	CPUs           float64 `json:"cpus"`
	TimeoutSeconds int     `json:"timeout_seconds"`
}

// BuildResult is a finished image.
type BuildResult struct {
	ID          int64    `json:"id"`
	Tag         string   `json:"tag"`
	Digest      string   `json:"digest"`
	Platform    Platform `json:"platform"`
	Size        int64    `json:"size"`
	TookSeconds float64  `json:"took_seconds"`
}

// Delivery is how a built image gets to the host.
type Delivery string

const (
	ByRegistry Delivery = "registry" // push, and the host pulls with its login
	BySSH      Delivery = "ssh"      // only the layers the host lacks, over ssh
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
	// Note says why the internet does not ask this zone (private, not active
	// yet); "" when it does.
	Note string `json:"note,omitempty"`
}

// Record is one DNS record set: one name and type with all its values.
type Record struct {
	Name   string   `json:"name"` // full name: shop.example.com
	Type   string   `json:"type"` // A, AAAA, CNAME, TXT, MX...
	Values []string `json:"values"`
	TTL    int      `json:"ttl"` // seconds; 1 is Cloudflare's "automatic"
	// Ours: ferrybox made it and has it in its own record.
	Ours bool `json:"ours,omitempty"`
	// Proxied: Cloudflare answers with its own addresses and sends visitors
	// on.
	Proxied bool `json:"proxied,omitempty"`
	// ReadOnly says why ferrybox does not change it: it could not be
	// written back exactly.
	ReadOnly string `json:"read_only,omitempty"`
	// Sum is of everything the provider said about it: the same sum is the
	// same record.
	Sum string `json:"sum,omitempty"`
	// Raw is what the provider said, for an exact way back.
	Raw json.RawMessage `json:"-"`
}

// Errors of the interfaces and the engine. Implementations wrap them; test
// with errors.Is.
var (
	// ErrExists: a record was to be made where none was expected, and one
	// is there.
	ErrExists = errors.New("there is a record of that name and type already")
	// ErrChanged: what is there is not what the change was planned on.
	ErrChanged = errors.New("it changed since ferrybox looked; look again")
	// ErrOneHost: an environment must have exactly one host for now.
	ErrOneHost = errors.New("an environment has exactly one host for now")
	// ErrOtherOwner: another ferrybox manages the host. The message that
	// wraps it names the owner.
	ErrOtherOwner = errors.New("another ferrybox manages this host")
	// ErrDeploying: the environment's domains or passwords can't change
	// while one of its deployments runs.
	ErrDeploying = errors.New("a deployment of this environment is running")
	// ErrReserved: the name is one of ReservedNames.
	ErrReserved = errors.New("that name is taken by a page of ferrybox")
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

// Site is what Caddy serves for one environment on a host.
type Site struct {
	App         string   `json:"app"`
	Environment string   `json:"environment"`
	Domains     []Domain `json:"domains"`
	// Upstreams are where a web service's visitors go, per service:
	// "<container>:<port>" on the environment's network.
	Upstreams map[string][]string `json:"upstreams"`
	// Updating are web services in their gap (not Parallel): Caddy answers
	// them with an "Updating" page, 503 and Retry-After, never by holding
	// the request.
	Updating []string `json:"updating,omitempty"`
}

// Proxy is the host's Caddy: one container per host, a Caddyfile that
// imports sites/*.caddy, admin API on the socket in CaddyRun. Part 5. Each
// web service's reverse_proxy has try_duration 5s, try_interval 250ms and
// stream_close_delay equal to the drain time; no flush_interval (Caddy
// already sends event streams at once, and -1 would stop it cancelling
// requests of visitors who left).
//
// During a deployment ferrybox does not call Load: it puts the site file
// into the deployment's folder and the helper loads it at the switch, so
// the switch needs no connection. T-110's rule: the old copy stops only
// after Caddy has the new config. Load is for changes outside a deployment
// (a domain added, a password set).
type Proxy interface {
	// SiteFile is the file for one environment in Caddy's sites folder:
	// its name and its content. It only makes text; nothing is sent.
	SiteFile(ctx context.Context, s Site) (name string, content []byte, err error)
	// Load writes the site files given into Caddy's folder on host (0600)
	// and has Caddy load the whole config through its admin socket, under
	// Caddy's lock. A config Caddy refuses leaves the old one running.
	Load(ctx context.Context, host HostRef, files map[string][]byte) error
	// Check looks whether domain leads to host and ports 80 and 443 reach
	// Caddy, before a certificate is asked for.
	Check(ctx context.Context, host HostRef, domain string) (DomainCheck, error)
	// Certificates are those Caddy holds on host, with their dates.
	Certificates(ctx context.Context, host HostRef) ([]Certificate, error)
}
