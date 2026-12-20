package aws

import (
	"errors"
	"testing"
)

func TestEngineFamily(t *testing.T) {
	for engine, want := range map[string]string{
		"postgres": FamilyPostgres, "aurora-postgresql": FamilyPostgres,
		"mysql": FamilyMySQL, "mariadb": FamilyMySQL, "aurora-mysql": FamilyMySQL, "aurora": FamilyMySQL,
		"docdb": FamilyMongo, "neptune": "", "sqlserver-ex": "", "oracle-ee": "", "": "",
	} {
		if got := EngineFamily(engine); got != want {
			t.Errorf("EngineFamily(%q) = %q, want %q", engine, got, want)
		}
	}
}

func TestConnect(t *testing.T) {
	pg := Database{ID: "orders", Engine: "postgres", MasterUser: "postgres", DBName: "orders"}
	auroraIAM := Database{ID: "billing", Engine: "aurora-mysql", MasterUser: "admin", DBName: "billing", IAMAuth: true}
	for _, tc := range []struct {
		name    string
		d       Database
		port    int
		docker  bool
		url     string
		command string
	}{
		{"postgres, password only", pg, 15432, false,
			"postgresql://postgres:<password>@localhost:15432/orders?sslmode=require",
			`psql "postgresql://postgres@localhost:15432/orders?sslmode=require"`},
		{"postgres from docker", pg, 15432, true,
			"postgresql://postgres:<password>@host.docker.internal:15432/orders?sslmode=require",
			`psql "postgresql://postgres@host.docker.internal:15432/orders?sslmode=require"`},
		{"postgres without a database name or user", Database{Engine: "aurora-postgresql"}, 5432, false,
			"postgresql://<user>:<password>@localhost:5432/postgres?sslmode=require",
			`psql "postgresql://<user>@localhost:5432/postgres?sslmode=require"`},
		{"aurora mysql with IAM", auroraIAM, 13306, false,
			"mysql://admin:<password>@127.0.0.1:13306/billing?ssl-mode=REQUIRED",
			"mysql -h 127.0.0.1 -P 13306 -u admin -p --ssl-mode=REQUIRED --enable-cleartext-plugin billing"},
		{"aurora mysql from docker", auroraIAM, 13306, true,
			"mysql://admin:<password>@host.docker.internal:13306/billing?ssl-mode=REQUIRED",
			"mysql -h host.docker.internal -P 13306 -u admin -p --ssl-mode=REQUIRED --enable-cleartext-plugin billing"},
		{"mariadb, no database", Database{Engine: "mariadb", MasterUser: "admin"}, 3306, false,
			"mysql://admin:<password>@127.0.0.1:3306?ssl-mode=REQUIRED",
			"mysql -h 127.0.0.1 -P 3306 -u admin -p --ssl-mode=REQUIRED"},
		{"documentdb", Database{Engine: "docdb", MasterUser: "docadmin"}, 27017, false,
			"mongodb://docadmin:<password>@localhost:27017/?tls=true&tlsAllowInvalidCertificates=true&directConnection=true&retryWrites=false",
			`mongosh "mongodb://docadmin@localhost:27017/?tls=true&tlsAllowInvalidCertificates=true&directConnection=true&retryWrites=false"`},
		{"odd names are escaped", Database{Engine: "postgres", MasterUser: "a b", DBName: "x/y"}, 5432, false,
			"postgresql://a%20b:<password>@localhost:5432/x%2Fy?sslmode=require",
			`psql "postgresql://a%20b@localhost:5432/x%2Fy?sslmode=require"`},
	} {
		c, err := Connect(tc.d, tc.port, tc.docker)
		if err != nil || c.URL != tc.url || c.Command != tc.command {
			t.Errorf("%s:\n got %q\n     %q %v\nwant %q\n     %q", tc.name, c.URL, c.Command, err, tc.url, tc.command)
		}
	}
	if _, err := Connect(Database{Engine: "neptune"}, 8182, false); !errors.Is(err, ErrNoConnectURL) {
		t.Errorf("neptune: %v", err)
	}
	if _, err := Connect(pg, 0, false); err == nil {
		t.Error("port 0: no error")
	}
	if got := shellWord("it's"); got != `'it'\''s'` {
		t.Errorf("shellWord: %s", got)
	}
}
