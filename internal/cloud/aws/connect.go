package aws

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// Connection URLs for a database reached through a tunnel (T-79): the
// tunnel listens on this machine, so the URL names a local port, and TLS
// is asked for without checking the certificate's name, which is the
// endpoint's, not localhost's (Postgres sslmode=require). The password is
// a placeholder: ferrybox never keeps or asks for it, and an IAM token
// (fbx aws db token) goes in the client's password field. The dashboard
// builds the same URLs (web/src/lib/db-connect.ts).

// Engine families with a connection URL.
const (
	FamilyPostgres = "postgres" // postgres, aurora-postgresql
	FamilyMySQL    = "mysql"    // mysql, mariadb, aurora-mysql (and aurora, MySQL 5.6)
	FamilyMongo    = "mongodb"  // docdb (DocumentDB)
)

// DockerHost is this machine as a container sees it (Docker Desktop,
// Colima, OrbStack; on Linux with --add-host=host.docker.internal:host-gateway).
const DockerHost = "host.docker.internal"

// PasswordPlaceholder stands for the password in a URL.
const PasswordPlaceholder = "<password>"

// UserPlaceholder stands for the user when AWS names no master user.
const UserPlaceholder = "<user>"

// ErrNoConnectURL: ferrybox has no URL form for the database's engine.
var ErrNoConnectURL = errors.New("no connection URL for this engine")

// EngineFamily is the family of an RDS engine name, or "" (Neptune,
// SQL Server, Oracle, Db2).
func EngineFamily(engine string) string {
	e := strings.ToLower(engine)
	switch {
	case strings.Contains(e, "postgres"):
		return FamilyPostgres
	case strings.HasPrefix(e, "mysql"), strings.HasPrefix(e, "mariadb"), e == "aurora", strings.HasPrefix(e, "aurora-mysql"):
		return FamilyMySQL
	case strings.HasPrefix(e, "docdb"):
		return FamilyMongo
	}
	return ""
}

// A ConnectInfo is how to reach a database through a tunnel on a local
// port.
type ConnectInfo struct {
	Family string `json:"family"`
	// URL has the password placeholder; Command is the engine's own client
	// (psql, mysql, mongosh), which asks for the password.
	URL     string `json:"url"`
	Command string `json:"command"`
	// User and Database are what the URL names ("" for no database).
	User     string `json:"user"`
	Database string `json:"database,omitempty"`
}

// Connect is how to reach d through a tunnel on local port port; with
// docker, from a container on this machine (DockerHost).
func Connect(d Database, port int, docker bool) (ConnectInfo, error) {
	fam := EngineFamily(d.Engine)
	if fam == "" {
		return ConnectInfo{}, fmt.Errorf("%w (%s): point its client at localhost:%d", ErrNoConnectURL, d.Engine, port)
	}
	if port < 1 || port > 65535 {
		return ConnectInfo{}, fmt.Errorf("port %d is not a port", port)
	}
	user := d.MasterUser
	if user == "" {
		user = UserPlaceholder
	}
	c := ConnectInfo{Family: fam, User: user, Database: d.DBName}
	host := "localhost"
	if fam == FamilyMySQL {
		// mysql takes "localhost" for its Unix socket, not TCP.
		host = "127.0.0.1"
	}
	if docker {
		host = DockerHost
	}
	addr := host + ":" + strconv.Itoa(port)
	who := userPart(user)
	switch fam {
	case FamilyPostgres:
		if c.Database == "" {
			// Every RDS and Aurora Postgres has it; without one, libpq
			// would try a database named after the user.
			c.Database = "postgres"
		}
		path := "/" + url.PathEscape(c.Database) + "?sslmode=require"
		c.URL = "postgresql://" + who + ":" + PasswordPlaceholder + "@" + addr + path
		c.Command = `psql "postgresql://` + who + "@" + addr + path + `"`
	case FamilyMySQL:
		path := ""
		if c.Database != "" {
			path = "/" + url.PathEscape(c.Database)
		}
		c.URL = "mysql://" + who + ":" + PasswordPlaceholder + "@" + addr + path + "?ssl-mode=REQUIRED"
		cmd := []string{"mysql", "-h", host, "-P", strconv.Itoa(port), "-u", cmdWord(user), "-p", "--ssl-mode=REQUIRED"}
		if d.IAMAuth {
			// mysql sends an IAM token only with the cleartext plugin.
			cmd = append(cmd, "--enable-cleartext-plugin")
		}
		if c.Database != "" {
			cmd = append(cmd, cmdWord(c.Database))
		}
		c.Command = strings.Join(cmd, " ")
	case FamilyMongo:
		q := "/?tls=true&tlsAllowInvalidCertificates=true&directConnection=true&retryWrites=false"
		c.URL = "mongodb://" + who + ":" + PasswordPlaceholder + "@" + addr + q
		c.Command = `mongosh "mongodb://` + who + "@" + addr + q + `"`
	}
	return c, nil
}

// userPart is user for a URL's userinfo; the placeholder is left as it is.
func userPart(user string) string {
	if user == UserPlaceholder {
		return user
	}
	return url.User(user).String()
}

// cmdWord quotes s for a shell command line when it needs it.
func cmdWord(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_-.@", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
