package config

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
)

type ListenerTLS struct {
	Enable        bool   `yaml:"enable" json:"enable"`
	CertificateID string `yaml:"certificateId,omitempty" json:"certificateId,omitempty"`
	Cert          string `yaml:"cert,omitempty" json:"cert,omitempty"`
	Key           string `yaml:"key,omitempty" json:"key,omitempty"`
}

// Only canonical public certificate blocks are persisted in deployment YAML.
type ManagedCertificate struct {
	ID    string `yaml:"id"`
	Name  string `yaml:"name"`
	Chain string `yaml:"chain"`
}

type CertificateInfo struct {
	ID, Name, Hosts, Expires, Status string
	Usable                           bool
	Pools                            []string
}

func certID(der []byte) string { h := sha256.Sum256(der); return hex.EncodeToString(h[:]) }

func certificateIndex(id string) int { // configMu held
	b, err := hex.DecodeString(id)
	if err != nil || len(b) != sha256.Size || GlobalConfig == nil {
		return -1
	}
	for i, c := range GlobalConfig.Certificates {
		if c.ID == id {
			return i
		}
	}
	return -1
}

func keyDir() string           { return filepath.Clean(ConfigFile) + ".keys" }
func keyFile(id string) string { return filepath.Join(keyDir(), id+".pem") }
func nameOK(name string) bool {
	return name != "" && len([]rune(name)) <= 64 && strings.IndexFunc(name, unicode.IsControl) < 0
}

func validLeaf(leaf *x509.Certificate, now time.Time) error {
	if now.Before(leaf.NotBefore) {
		return errors.New("证书尚未生效")
	}
	if !now.Before(leaf.NotAfter) {
		return errors.New("证书已过期")
	}
	if leaf.IsCA || len(leaf.DNSNames)+len(leaf.IPAddresses) == 0 {
		return errors.New("需要含域名或 IP 的服务器叶证书")
	}
	if len(leaf.ExtKeyUsage)+len(leaf.UnknownExtKeyUsage) > 0 {
		for _, u := range leaf.ExtKeyUsage {
			if u == x509.ExtKeyUsageAny || u == x509.ExtKeyUsageServerAuth {
				return nil
			}
		}
		return errors.New("证书用途不含服务器认证")
	}
	return nil
}

func (t ListenerTLS) LoadCertificate() (tls.Certificate, error) {
	if t.CertificateID == "" {
		return tls.LoadX509KeyPair(t.Cert, t.Key)
	}
	if t.Cert != "" || t.Key != "" {
		return tls.Certificate{}, errors.New("监听证书不能同时指定证书库和文件路径")
	}
	configMu.RLock()
	defer configMu.RUnlock()
	i := certificateIndex(t.CertificateID)
	if i < 0 {
		return tls.Certificate{}, errors.New("所选监听证书不存在")
	}
	key, err := os.ReadFile(keyFile(t.CertificateID))
	if err != nil {
		return tls.Certificate{}, errors.New("无法读取监听证书私钥")
	}
	pair, err := tls.X509KeyPair([]byte(GlobalConfig.Certificates[i].Chain), key)
	if err != nil {
		return tls.Certificate{}, errors.New("监听证书与私钥不匹配")
	}
	if certID(pair.Certificate[0]) != t.CertificateID {
		return tls.Certificate{}, errors.New("监听证书指纹不符")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return tls.Certificate{}, err
	}
	return pair, validLeaf(leaf, time.Now())
}

// Generate a server leaf (never a CA). SANs, rather than the display name, identify the listener.
func GenerateCertificate(name, hosts string, days int) error {
	if !nameOK(strings.TrimSpace(name)) || days < 1 || days > 825 {
		return errors.New("请填写证书名称，有效期为 1–825 天")
	}
	names := strings.FieldsFunc(hosts, func(r rune) bool { return r == ',' || r == '，' || unicode.IsSpace(r) })
	if len(names) == 0 || len(names) > 32 {
		return errors.New("请输入 1–32 个域名或 IP")
	}
	now := time.Now()
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 126))
	if err != nil {
		return err
	}
	serial.Add(serial, big.NewInt(1))
	leaf := x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: names[0]}, NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(0, 0, days), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	for _, n := range names {
		if ip := net.ParseIP(n); ip != nil {
			leaf.IPAddresses = append(leaf.IPAddresses, ip)
			continue
		}
		if len(n) > 253 {
			return errors.New("域名过长")
		}
		for _, part := range strings.Split(n, ".") {
			if len(part) == 0 || len(part) > 63 || part[0] == '-' || part[len(part)-1] == '-' || strings.Trim(part, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-") != "" {
				return errors.New("请使用有效 DNS 名称或 IP 地址")
			}
		}
		leaf.DNSNames = append(leaf.DNSNames, n)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	der, err := x509.CreateCertificate(rand.Reader, &leaf, &leaf, &key.PublicKey, key)
	if err != nil {
		return err
	}
	pk, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	return ImportCertificate(name, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pk}))
}

func ImportCertificate(name string, chain, key []byte) error {
	name = strings.TrimSpace(name)
	if !nameOK(name) {
		return errors.New("证书名称须为 1–64 个可见字符")
	}
	pair, err := tls.X509KeyPair(chain, key)
	if err != nil {
		return errors.New("无法读取 PEM 证书和私钥，或二者不匹配")
	}
	var canonical strings.Builder
	var child *x509.Certificate
	for i, der := range pair.Certificate {
		c, err := x509.ParseCertificate(der)
		if err != nil {
			return errors.New("无效的证书链")
		}
		if i == 0 {
			if err := validLeaf(c, time.Now()); err != nil {
				return err
			}
		} else if child.CheckSignatureFrom(c) != nil || !bytes.Equal(child.RawIssuer, c.RawSubject) {
			return errors.New("证书链不连续，请按服务器证书、中间证书顺序导入")
		}
		child = c
		if err := pem.Encode(&canonical, &pem.Block{Type: "CERTIFICATE", Bytes: der}); err != nil {
			return err
		}
	}
	pk, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	if err != nil {
		return errors.New("不支持的私钥格式")
	}
	id := certID(pair.Certificate[0])
	configMu.Lock()
	defer configMu.Unlock()
	if certificateIndex(id) >= 0 {
		return errors.New("这个证书已在证书库中")
	}
	if len(GlobalConfig.Certificates) >= 256 {
		return errors.New("证书库最多保存 256 个证书")
	}
	f, err := createPrivateKeyFile(keyFile(id))
	if err != nil {
		return errors.New("无法创建私钥文件，请检查配置目录或已有同指纹的密钥文件")
	}
	err = pem.Encode(f, &pem.Block{Type: "PRIVATE KEY", Bytes: pk})
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		list := append([]ManagedCertificate(nil), GlobalConfig.Certificates...)
		err = saveCertificates(append(list, ManagedCertificate{id, name, canonical.String()}))
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

func saveCertificates(list []ManagedCertificate) error { // configMu held
	next := *GlobalConfig
	next.Certificates = list
	if err := writeYAML(ConfigFile, &next); err != nil {
		return err
	}
	GlobalConfig.Certificates = list
	return nil
}

func RenameCertificate(id, name string) error {
	name = strings.TrimSpace(name)
	if !nameOK(name) {
		return errors.New("证书名称须为 1–64 个可见字符")
	}
	configMu.Lock()
	defer configMu.Unlock()
	i := certificateIndex(id)
	if i < 0 {
		return errors.New("证书不存在")
	}
	list := append([]ManagedCertificate(nil), GlobalConfig.Certificates...)
	list[i].Name = name
	return saveCertificates(list)
}

func DeleteCertificate(id string) error {
	configMu.Lock()
	defer configMu.Unlock()
	i := certificateIndex(id)
	if i < 0 {
		return errors.New("证书不存在")
	}
	for _, p := range GlobalConfig.Pools {
		if p.Connection.Tls.CertificateID == id {
			return errors.New("矿池仍在引用此证书，请先更换监听证书")
		}
	}
	list := append([]ManagedCertificate(nil), GlobalConfig.Certificates[:i]...)
	if err := saveCertificates(append(list, GlobalConfig.Certificates[i+1:]...)); err != nil {
		return err
	}
	if err := os.Remove(keyFile(id)); err != nil && !os.IsNotExist(err) {
		return errors.New("已移除证书记录，但未能删除对应的私钥文件")
	}
	return nil
}

func PublicCertificate(id string) ([]byte, bool) {
	configMu.RLock()
	defer configMu.RUnlock()
	i := certificateIndex(id)
	if i < 0 {
		return nil, false
	}
	var out []byte
	rest := []byte(GlobalConfig.Certificates[i].Chain)
	for len(rest) > 0 {
		var b *pem.Block
		b, rest = pem.Decode(rest)
		if b == nil {
			break
		}
		if b.Type == "CERTIFICATE" {
			if _, e := x509.ParseCertificate(b.Bytes); e == nil {
				out = append(out, pem.EncodeToMemory(&pem.Block{Type: b.Type, Bytes: b.Bytes})...)
			}
		}
	}
	return out, len(out) > 0
}

func CertificateList() []CertificateInfo {
	configMu.RLock()
	defer configMu.RUnlock()
	var list []CertificateInfo
	if GlobalConfig == nil {
		return list
	}
	now := time.Now()
	refs := make(map[string][]string)
	for _, p := range GlobalConfig.Pools {
		refs[p.Connection.Tls.CertificateID] = append(refs[p.Connection.Tls.CertificateID], p.Name)
	}
	for _, c := range GlobalConfig.Certificates {
		m := CertificateInfo{ID: c.ID, Name: c.Name, Status: "无效证书", Pools: refs[c.ID]}
		b, _ := pem.Decode([]byte(c.Chain))
		if b != nil && certID(b.Bytes) == c.ID {
			if leaf, e := x509.ParseCertificate(b.Bytes); e == nil {
				hosts := append([]string{}, leaf.DNSNames...)
				for _, ip := range leaf.IPAddresses {
					hosts = append(hosts, ip.String())
				}
				m.Hosts = strings.Join(hosts, ", ")
				m.Expires = leaf.NotAfter.UTC().Format("2006-01-02 15:04 UTC")
				if e := validLeaf(leaf, now); e != nil {
					m.Status = e.Error()
				} else if _, e = os.Stat(keyFile(c.ID)); e != nil {
					m.Status = "缺少私钥"
				} else {
					m.Usable = true
					m.Status = "有效"
				}
			}
		}
		list = append(list, m)
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list
}
