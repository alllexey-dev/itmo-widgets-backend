// Package stand is what the replay stand's processes share: the state directory of one stand (its parameters, the
// stand CA and the ITMO.ID realm key), and the tokens of the fake realm. The stand itself is deploy/replay.
package stand

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The hosts the backends call in the outside world. Inside the stand each of them resolves to the fake (network
// aliases in deploy/replay/compose.yaml) and is served with a certificate of the stand CA.
var Hosts = []string{
	"id.itmo.ru",
	"my.itmo.ru",
	"isu.ifmo.ru",
	"reviews.work.gd",
	"fcm.googleapis.com",
	"oauth2.googleapis.com",
	"www.googleapis.com",
	"generativelanguage.googleapis.com",
}

// Files of the state directory.
const (
	EnvFile      = "stand.env"     // the parameters, read by Compose and by the driver
	CACertFile   = "ca.pem"        // the stand CA, the only root the backends trust
	CAKeyFile    = "ca-key.pem"    // its key
	LeafCertFile = "leaf.pem"      // the fake's certificate for every host of Hosts
	LeafKeyFile  = "leaf-key.pem"  // its key
	RealmKeyFile = "realm-key.pem" // the RSA key the fake realm signs with (JWKS) and the driver mints with
	TrustStore   = "cacerts"       // the JVM trust store holding the stand CA (made with keytool by stand.sh)
	ReportsDir   = "reports"       // one directory per run
)

// Stand is one stand: the parameters of its stand.env.
type Stand struct {
	Dir  string            // the state directory
	Vars map[string]string // every variable of stand.env
}

// Load reads dir/stand.env.
func Load(dir string) (*Stand, error) {
	f, err := os.Open(filepath.Join(dir, EnvFile))
	if err != nil {
		return nil, fmt.Errorf("no stand in %s (run deploy/replay/stand.sh up first): %w", dir, err)
	}
	defer f.Close()
	s := &Stand{Dir: dir, Vars: map[string]string{}}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		s.Vars[k] = v
	}
	return s, sc.Err()
}

// Get is a variable of stand.env, or def.
func (s *Stand) Get(name, def string) string {
	if v, ok := s.Vars[name]; ok && v != "" {
		return v
	}
	return def
}

// Port is a published port of stand.env.
func (s *Stand) Port(name string) int {
	p, _ := strconv.Atoi(s.Vars[name])
	return p
}

// Project is the Compose project name.
func (s *Stand) Project() string { return s.Get("REPLAY_PROJECT", "") }

// KotlinURL, GoURL and FakeURL are the published addresses of the two backends and of the fake's control API.
func (s *Stand) KotlinURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d", s.Port("REPLAY_PORT_KOTLIN"))
}
func (s *Stand) GoURL() string { return fmt.Sprintf("http://127.0.0.1:%d", s.Port("REPLAY_PORT_GO")) }
func (s *Stand) FakeURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d", s.Port("REPLAY_PORT_FAKE"))
}

// DSN is the superuser connection to one database of the stand's PostgreSQL.
func (s *Stand) DSN(database string) string {
	return fmt.Sprintf("postgres://postgres:%s@127.0.0.1:%d/%s?sslmode=disable",
		s.Get("REPLAY_DB_ADMIN_PASSWORD", "replay"), s.Port("REPLAY_PORT_DB"), database)
}

// Path is a file of the state directory.
func (s *Stand) Path(name string) string { return filepath.Join(s.Dir, name) }
