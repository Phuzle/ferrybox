package aws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Database is an RDS (or Aurora) database: a DB instance or a DB cluster.
type Database struct {
	ID            string `json:"id"`
	Kind          string `json:"kind"` // DBInstance or DBCluster
	Engine        string `json:"engine"`
	EngineVersion string `json:"engine_version,omitempty"`
	Status        string `json:"status"`
	// Host and Port are where clients connect (a cluster's writer
	// endpoint); Reader is a cluster's reader endpoint.
	Host   string `json:"host,omitempty"`
	Port   int    `json:"port,omitempty"`
	Reader string `json:"reader,omitempty"`
	// DBName is the database created with it; MasterUser its first user.
	DBName     string `json:"db_name,omitempty"`
	MasterUser string `json:"master_user,omitempty"`
	IAMAuth    bool   `json:"iam_auth"`
	// IAMToken: the engine signs in with an IAM token (generate-db-auth-
	// token). DocumentDB and Neptune have none: they are listed, and can be
	// tunnelled to, but get no token.
	IAMToken bool   `json:"iam_token"`
	Public   bool   `json:"public,omitempty"`
	VPC      string `json:"vpc,omitempty"`
	// Cluster is the cluster an instance belongs to (Aurora).
	Cluster string `json:"cluster,omitempty"`
}

// ErrNoIAMToken: the database's engine does not sign in with IAM tokens.
var ErrNoIAMToken = errors.New("no IAM database tokens")

// noTokenEngines name the engines describe-db-* lists that have no IAM
// database tokens (by prefix: docdb, neptune).
var noTokenEngines = map[string]string{"docdb": "DocumentDB", "neptune": "Neptune"}

// TokenEngine reports whether engine signs in with an IAM token; name is
// the service otherwise ("DocumentDB", "Neptune").
func TokenEngine(engine string) (ok bool, name string) {
	e := strings.ToLower(engine)
	for prefix, n := range noTokenEngines {
		if strings.HasPrefix(e, prefix) {
			return false, n
		}
	}
	return true, ""
}

// The kinds of Database.
const (
	DBInstance = "instance"
	DBCluster  = "cluster"
)

// Region is the AWS region in an RDS, DocumentDB or Neptune endpoint
// (<id>.<hash>.<region>.rds.amazonaws.com[.cn]), or "".
func (d Database) Region() string {
	return endpointRegion(d.Host)
}

var endpointRE = regexp.MustCompile(`^[a-z0-9-]+\.[a-z0-9-]+\.([a-z]{2}(?:-[a-z]+)+-[0-9]+)\.(?:rds|docdb|neptune)\.amazonaws\.com(?:\.cn)?$`)

func endpointRegion(host string) string {
	if m := endpointRE.FindStringSubmatch(strings.ToLower(host)); m != nil {
		return m[1]
	}
	return ""
}

var (
	// dbIDRE is RDS's identifier rule: a letter, then letters, digits
	// and single hyphens, at most 63.
	dbIDRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{0,62}$`)
	// dbUserRE is the database user names ferrybox passes on.
	dbUserRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@+-]{0,62}$`)
	ec2IDRE  = regexp.MustCompile(`^i-[0-9a-f]{8}([0-9a-f]{9})?$`)
)

// ValidRegion checks a region name ("" means the profile's region).
func ValidRegion(r string) error {
	if r != "" && !regionRE.MatchString(r) {
		return fmt.Errorf("region %q: want e.g. eu-west-1", r)
	}
	return nil
}

// ValidDBID checks a DB instance or cluster identifier.
func ValidDBID(id string) error {
	if !dbIDRE.MatchString(id) || strings.Contains(id, "--") || strings.HasSuffix(id, "-") {
		return fmt.Errorf("database %q: want a letter, then letters, digits and single hyphens", id)
	}
	return nil
}

// ValidDBUser checks a database user name.
func ValidDBUser(u string) error {
	if !dbUserRE.MatchString(u) {
		return fmt.Errorf("database user %q: letters, digits and _ . @ + -", u)
	}
	return nil
}

// run runs aws with the profile (and region, if given) and decodes its JSON
// output into v. An error that says the sign-in is gone wraps ErrSignedOut.
func (a *CLI) run(ctx context.Context, profile, region string, v any, args ...string) error {
	if err := ValidProfileName(profile); err != nil {
		return err
	}
	if err := ValidRegion(region); err != nil {
		return err
	}
	args = append(args, "--profile", profile, "--output", "json", "--no-cli-pager")
	if region != "" {
		args = append(args, "--region", region)
	}
	name := "aws " + args[0] + " " + args[1]
	stdout, stderr, err := a.runAWS(ctx, call{profile: profile, timeout: time.Minute, args: args})
	if err != nil {
		if ctx.Err() != nil || errNoAnswer(err) {
			return fmt.Errorf("%s: %w", name, err)
		}
		msg := lastLine(stderr)
		if signedOutRE.MatchString(stderr) {
			return fmt.Errorf("%s: %w: %s", name, ErrSignedOut, msg)
		}
		return fmt.Errorf("%s: %v: %s", name, err, msg)
	}
	if err := json.Unmarshal(stdout, v); err != nil {
		return fmt.Errorf("%s: unexpected output: %v", name, err)
	}
	return nil
}

// Databases lists the profile's DB instances and clusters
// (rds describe-db-instances, describe-db-clusters; aws pages through
// them). Clusters come first, then instances (an Aurora cluster's members
// have Cluster set).
func (a *CLI) Databases(ctx context.Context, profile, region string) ([]Database, error) {
	var inst struct {
		DBInstances []struct {
			ID       string `json:"DBInstanceIdentifier"`
			Engine   string `json:"Engine"`
			Version  string `json:"EngineVersion"`
			Status   string `json:"DBInstanceStatus"`
			Endpoint *struct {
				Address string `json:"Address"`
				Port    int    `json:"Port"`
			} `json:"Endpoint"`
			DBName  string `json:"DBName"`
			Master  string `json:"MasterUsername"`
			IAM     bool   `json:"IAMDatabaseAuthenticationEnabled"`
			Public  bool   `json:"PubliclyAccessible"`
			Cluster string `json:"DBClusterIdentifier"`
			Subnets *struct {
				VPC string `json:"VpcId"`
			} `json:"DBSubnetGroup"`
		} `json:"DBInstances"`
	}
	if err := a.run(ctx, profile, region, &inst, "rds", "describe-db-instances"); err != nil {
		return nil, err
	}
	var clus struct {
		DBClusters []struct {
			ID       string `json:"DBClusterIdentifier"`
			Engine   string `json:"Engine"`
			Version  string `json:"EngineVersion"`
			Status   string `json:"Status"`
			Endpoint string `json:"Endpoint"`
			Reader   string `json:"ReaderEndpoint"`
			Port     int    `json:"Port"`
			DBName   string `json:"DatabaseName"`
			Master   string `json:"MasterUsername"`
			IAM      bool   `json:"IAMDatabaseAuthenticationEnabled"`
			Public   bool   `json:"PubliclyAccessible"`
			Members  []struct {
				ID string `json:"DBInstanceIdentifier"`
			} `json:"DBClusterMembers"`
		} `json:"DBClusters"`
	}
	if err := a.run(ctx, profile, region, &clus, "rds", "describe-db-clusters"); err != nil {
		return nil, err
	}
	vpcOf := map[string]string{}
	var out []Database
	for _, i := range inst.DBInstances {
		d := Database{ID: i.ID, Kind: DBInstance, Engine: i.Engine, EngineVersion: i.Version, Status: i.Status,
			DBName: i.DBName, MasterUser: i.Master, IAMAuth: i.IAM, Public: i.Public, Cluster: i.Cluster}
		d.IAMToken, _ = TokenEngine(d.Engine)
		if i.Endpoint != nil {
			d.Host, d.Port = i.Endpoint.Address, i.Endpoint.Port
		}
		if i.Subnets != nil {
			d.VPC = i.Subnets.VPC
			vpcOf[i.ID] = d.VPC
		}
		out = append(out, d)
	}
	for _, c := range clus.DBClusters {
		d := Database{ID: c.ID, Kind: DBCluster, Engine: c.Engine, EngineVersion: c.Version, Status: c.Status,
			Host: c.Endpoint, Port: c.Port, Reader: c.Reader, DBName: c.DBName, MasterUser: c.Master, IAMAuth: c.IAM,
			Public: c.Public}
		d.IAMToken, _ = TokenEngine(d.Engine)
		// A cluster's VPC is its members' (describe-db-clusters names
		// only the subnet group).
		for _, m := range c.Members {
			if v := vpcOf[m.ID]; v != "" {
				d.VPC = v
				break
			}
		}
		out = append(out, d)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind == DBCluster
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// FindDatabase picks id from dbs: a cluster before an instance of the same
// name (they cannot share one in RDS, but be sure).
func FindDatabase(dbs []Database, id string) (Database, bool) {
	for _, kind := range []string{DBCluster, DBInstance} {
		for _, d := range dbs {
			if d.Kind == kind && strings.EqualFold(d.ID, id) {
				return d, true
			}
		}
	}
	return Database{}, false
}

// Instance is an EC2 instance Session Manager can reach: one to tunnel
// through.
type Instance struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	VPC       string `json:"vpc,omitempty"`
	Subnet    string `json:"subnet,omitempty"`
	PrivateIP string `json:"private_ip,omitempty"`
	Platform  string `json:"platform,omitempty"`
	// SameVPC: in the database's VPC (asked with a VPC).
	SameVPC bool `json:"same_vpc,omitempty"`
}

// ec2Batch bounds the instance ids in one describe-instances filter
// (AWS allows 200 values).
const ec2Batch = 150

// SSMInstances lists the running EC2 instances whose SSM agent is online
// (ssm describe-instance-information, then ec2 describe-instances for
// their names and VPCs). With vpc, those in it come first, marked SameVPC.
func (a *CLI) SSMInstances(ctx context.Context, profile, region, vpc string) ([]Instance, error) {
	var info struct {
		List []struct {
			ID       string `json:"InstanceId"`
			Ping     string `json:"PingStatus"`
			Type     string `json:"ResourceType"`
			Platform string `json:"PlatformName"`
		} `json:"InstanceInformationList"`
	}
	if err := a.run(ctx, profile, region, &info, "ssm", "describe-instance-information"); err != nil {
		return nil, err
	}
	platform := map[string]string{}
	var ids []string
	for _, i := range info.List {
		// Hybrid nodes (mi-…) are not EC2 instances: ec2 cannot say which
		// VPC they are in, so they are left out.
		if i.Ping != "Online" || i.Type != "EC2Instance" || !ec2IDRE.MatchString(i.ID) {
			continue
		}
		platform[i.ID] = i.Platform
		ids = append(ids, i.ID)
	}
	sort.Strings(ids)
	var out []Instance
	for start := 0; start < len(ids); start += ec2Batch {
		batch := ids[start:min(start+ec2Batch, len(ids))]
		var desc struct {
			Reservations []struct {
				Instances []struct {
					ID     string `json:"InstanceId"`
					VPC    string `json:"VpcId"`
					Subnet string `json:"SubnetId"`
					IP     string `json:"PrivateIpAddress"`
					Tags   []struct {
						Key   string `json:"Key"`
						Value string `json:"Value"`
					} `json:"Tags"`
				} `json:"Instances"`
			} `json:"Reservations"`
		}
		// Filters, not --instance-ids: an id SSM still lists after the
		// instance is gone would fail the whole call.
		err := a.run(ctx, profile, region, &desc, "ec2", "describe-instances",
			"--filters", "Name=instance-id,Values="+strings.Join(batch, ","), "Name=instance-state-name,Values=running")
		if err != nil {
			return nil, err
		}
		for _, r := range desc.Reservations {
			for _, i := range r.Instances {
				in := Instance{ID: i.ID, VPC: i.VPC, Subnet: i.Subnet, PrivateIP: i.IP, Platform: platform[i.ID]}
				for _, t := range i.Tags {
					if t.Key == "Name" {
						in.Name = t.Value
					}
				}
				in.SameVPC = vpc != "" && in.VPC == vpc
				out = append(out, in)
			}
		}
	}
	sortInstances(out)
	return out, nil
}

// sortInstances puts those in the database's VPC first, then sorts by name
// and id.
func sortInstances(out []Instance) {
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].SameVPC != out[j].SameVPC {
			return out[i].SameVPC
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
}

// PickTunnel chooses the instance to tunnel to d through: the one given
// (which must be in the list), else the only one in d's VPC. Otherwise it
// says why, and the caller lists them.
func PickTunnel(d Database, instances []Instance, via string) (Instance, error) {
	if via != "" {
		for _, i := range instances {
			if i.ID == via {
				return i, nil
			}
		}
		return Instance{}, fmt.Errorf("%s is not a running instance Session Manager can reach", via)
	}
	var same []Instance
	for _, i := range instances {
		if d.VPC != "" && i.VPC == d.VPC {
			same = append(same, i)
		}
	}
	switch {
	case len(same) == 1:
		return same[0], nil
	case len(same) > 1:
		return Instance{}, fmt.Errorf("%d instances in %s's VPC can reach it; pick one with -via", len(same), d.ID)
	case len(instances) == 0:
		return Instance{}, errors.New("no running instance with an online SSM agent in this account and region")
	}
	return Instance{}, fmt.Errorf("no SSM-reachable instance in %s's VPC (%s); pick one that can reach it with -via", d.ID, orDash(d.VPC))
}

func orDash(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

// TunnelSpec is the -L spec of a forward from localhost:local to d.
func TunnelSpec(d Database, local int) (string, error) {
	if d.Host == "" || d.Port <= 0 {
		return "", fmt.Errorf("%s has no endpoint yet (status %s)", d.ID, d.Status)
	}
	if local <= 0 {
		local = d.Port
	}
	if local > 65535 {
		return "", fmt.Errorf("port %d", local)
	}
	return strconv.Itoa(local) + ":" + d.Host + ":" + strconv.Itoa(d.Port), nil
}

// DBToken is an RDS IAM authentication token: a presigned URL, valid for
// 15 minutes, that carries the profile's access key id and session token.
// It prints and marshals as Hidden; Reveal gives it to the one caller that
// asked for it.
type DBToken struct{ v secret }

// Reveal is the token itself.
func (t DBToken) Reveal() string { return string(t.v) }

func (t DBToken) String() string   { return Hidden }
func (t DBToken) GoString() string { return Hidden }

// MarshalJSON hides the token: a route that returns it says so with Reveal.
func (t DBToken) MarshalJSON() ([]byte, error) { return json.Marshal(Hidden) }

// DBTokenLife is how long an IAM token is accepted.
const DBTokenLife = 15 * time.Minute

// DBAuthToken runs `aws rds generate-db-auth-token` for user on d. The
// region is the endpoint's, so the token is signed for the right one. aws
// computes it locally (no network); it is never stored or logged here.
func (a *CLI) DBAuthToken(ctx context.Context, profile string, d Database, user string) (DBToken, error) {
	if err := ValidProfileName(profile); err != nil {
		return DBToken{}, err
	}
	if err := ValidDBUser(user); err != nil {
		return DBToken{}, err
	}
	if d.Host == "" || d.Port <= 0 {
		return DBToken{}, fmt.Errorf("%s has no endpoint yet (status %s)", d.ID, d.Status)
	}
	if strings.HasPrefix(d.Host, "-") || strings.ContainsAny(d.Host, " \t\n/") {
		return DBToken{}, fmt.Errorf("endpoint %q", d.Host)
	}
	args := []string{"rds", "generate-db-auth-token", "--hostname", d.Host, "--port", strconv.Itoa(d.Port),
		"--username", user, "--profile", profile, "--output", "text", "--no-cli-pager"}
	if r := d.Region(); r != "" {
		args = append(args, "--region", r)
	}
	// aws signs the token with the profile's credentials, which it may
	// first fetch (and renew the SSO token for).
	stdout, stderr, runErr := a.runAWS(ctx, call{profile: profile, timeout: time.Minute, args: args})
	tok := strings.TrimSpace(string(stdout))
	clear(stdout)
	if runErr != nil {
		if ctx.Err() != nil || errNoAnswer(runErr) {
			return DBToken{}, fmt.Errorf("aws rds generate-db-auth-token: %w", runErr)
		}
		msg := lastLine(stderr)
		if signedOutRE.MatchString(stderr) {
			return DBToken{}, fmt.Errorf("aws rds generate-db-auth-token: %w: %s", ErrSignedOut, msg)
		}
		return DBToken{}, fmt.Errorf("aws rds generate-db-auth-token: %v: %s", runErr, msg)
	}
	// A token is host:port/?Action=connect&…X-Amz-Signature=…, on one line.
	if !strings.HasPrefix(tok, d.Host+":") || strings.ContainsAny(tok, " \n") || !strings.Contains(tok, "X-Amz-Signature=") {
		return DBToken{}, errors.New("aws rds generate-db-auth-token: unexpected output")
	}
	return DBToken{v: secret(tok)}, nil
}
