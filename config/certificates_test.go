package config

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestListenerCertificateLifecycle(t *testing.T) {
	old, path := GlobalConfig, ConfigFile
	t.Cleanup(func() { GlobalConfig, ConfigFile = old, path })
	ConfigFile = filepath.Join(t.TempDir(), "case.yml")
	GlobalConfig = &FileConfig{}
	if err := GenerateCertificate("Main", "localhost, 127.0.0.1, ::1", 30); err != nil {
		t.Fatal(err)
	}
	info := CertificateList()
	if len(info) != 1 || !info[0].Usable {
		t.Fatal("generated certificate unavailable")
	}
	id := info[0].ID
	pub, ok := PublicCertificate(id)
	if !ok {
		t.Fatal("public export failed")
	}
	key, err := os.ReadFile(keyFile(id))
	if err != nil {
		t.Fatal(err)
	}
	if err := GenerateCertificate("Spare", "spare.example", 7); err != nil {
		t.Fatal(err)
	}
	second := CertificateList()[1]
	wrongKey, err := os.ReadFile(keyFile(second.ID))
	if err != nil {
		t.Fatal(err)
	}
	if err := ImportCertificate("mismatch", pub, wrongKey); err == nil {
		t.Fatal("accepted unrelated private key")
	}
	spare, _ := PublicCertificate(second.ID)
	if err := ImportCertificate("broken chain", append(append([]byte(nil), pub...), spare...), key); err == nil || !strings.Contains(err.Error(), "证书链") {
		t.Fatal("unrelated intermediate not rejected at import")
	}
	if err := DeleteCertificate(second.ID); err != nil {
		t.Fatal(err)
	}
	listener := ListenerTLS{Enable: true, CertificateID: id}
	pair, err := listener.LoadCertificate()
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{"localhost", "127.0.0.1", "::1"} {
		if err := leaf.VerifyHostname(host); err != nil {
			t.Fatal(err)
		}
	}
	if validLeaf(leaf, leaf.NotBefore.Add(-time.Second)) == nil || validLeaf(leaf, leaf.NotAfter) == nil {
		t.Fatal("validity dates ignored")
	}
	p := Pool{Name: "test"}
	p.Connection.Tls = listener
	if err := AddPool(p); err != nil {
		t.Fatal(err)
	}
	if err := DeleteCertificate(id); err == nil {
		t.Fatal("deleted a referenced certificate")
	}
	if err := RenameCertificate(id, "New name"); err != nil {
		t.Fatal(err)
	}
	if _, err = LoadConfig(ConfigFile); err != nil {
		t.Fatal(err)
	}
	info = CertificateList()
	if len(info) != 1 || info[0].Name != "New name" || len(info[0].Pools) != 1 || info[0].Pools[0] != "test" {
		t.Fatal("lost certificate binding on reload")
	}
	if err := RemovePool("test"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteCertificate(id); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(keyFile(id)); !os.IsNotExist(err) {
		t.Fatal("key remained after deletion")
	}
	// Even when a PEM bundle includes an extra private block, only public certs may leave the store.
	if err := ImportCertificate("Imported", append(append([]byte(nil), pub...), key...), key); err != nil {
		t.Fatal(err)
	}
	out, ok := PublicCertificate(id)
	b, rest := pem.Decode(out)
	if !ok || b == nil || b.Type != "CERTIFICATE" || len(rest) > 0 || !bytes.Equal(out, pub) {
		t.Fatal("export contains non-certificate data")
	}
	yml, err := os.ReadFile(ConfigFile)
	if err != nil || bytes.Contains(yml, []byte("PRIVATE KEY")) {
		t.Fatal("private key in deployment configuration")
	}
	if _, err = listener.LoadCertificate(); err != nil {
		t.Fatal(err)
	}
}
