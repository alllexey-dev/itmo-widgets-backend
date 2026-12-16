package stand

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
)

// FirebaseKeyFile is a made-up Firebase service-account key both backends get as FIREBASE_KEY_PATH, the variable
// production sets. Its token_uri is Google's own; oauth2.googleapis.com and fcm.googleapis.com resolve to the fake,
// so both backends really send their pushes, to the fake (internal/replay/fake/fcm.go), and the run compares them.
const FirebaseKeyFile = "firebase-key.json"

// FirebaseProject is the project id of the made-up key: the FCM send path is /v1/projects/<it>/messages:send.
const FirebaseProject = "replay-stand"

// MakeFirebaseKey writes FirebaseKeyFile into dir unless it exists.
func MakeFirebaseKey(dir string) error {
	p := filepath.Join(dir, FirebaseKeyFile)
	if exists(p) {
		return nil
	}
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		return err
	}
	email := "replay@" + FirebaseProject + ".iam.gserviceaccount.com"
	b, err := json.MarshalIndent(map[string]string{
		"type":                        "service_account",
		"project_id":                  FirebaseProject,
		"private_key_id":              "replay-stand-key",
		"private_key":                 string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		"client_email":                email,
		"client_id":                   "100000000000000000001",
		"auth_uri":                    "https://accounts.google.com/o/oauth2/auth",
		"token_uri":                   "https://oauth2.googleapis.com/token",
		"auth_provider_x509_cert_url": "https://www.googleapis.com/oauth2/v1/certs",
		"client_x509_cert_url":        "https://www.googleapis.com/robot/v1/metadata/x509/" + email,
		"universe_domain":             "googleapis.com",
	}, "", "  ")
	if err != nil {
		return err
	}
	// Read by the backends, which run as other users inside their containers.
	return os.WriteFile(p, b, 0o644)
}
