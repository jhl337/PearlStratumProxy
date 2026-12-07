package connection

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	utls "github.com/refraction-networking/utls"
	"golang.org/x/net/proxy"
	"stratumproxy/config"
)

// 可用的 ClientHello 指纹；名字与配置中的 tlsProfile 对应。
var tlsProfiles = map[string]utls.ClientHelloID{
	"chrome":     utls.HelloChrome_Auto,
	"firefox":    utls.HelloFirefox_Auto,
	"safari":     utls.HelloSafari_Auto,
	"ios":        utls.HelloIOS_Auto,
	"android":    utls.HelloAndroid_11_OkHttp,
	"edge":       utls.HelloEdge_Auto,
	"qq":         utls.HelloQQ_Auto,
	"360":        utls.Hello360_Auto,
	"randomized": utls.HelloRandomizedALPN,
}

// Direct and SOCKS connections use the same verification and timeout policy.
func dialPool(parent context.Context, u config.Upstream) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	d := &net.Dialer{}
	var dial proxy.ContextDialer = d
	if u.Proxy != "" {
		p, err := proxy.SOCKS5("tcp", u.Proxy, nil, d)
		if err != nil {
			return nil, err
		}
		dial = p.(proxy.ContextDialer)
	}
	c, err := dial.DialContext(ctx, "tcp", u.Address)
	if err != nil {
		return nil, err
	}
	if !u.Tls {
		return c, nil
	}
	host, _, err := net.SplitHostPort(u.Address)
	if err != nil {
		c.Close()
		return nil, err
	}
	if u.TlsProfile != "" {
		return disguisePoolTLS(ctx, c, host, u)
	}
	return verifyPoolTLS(ctx, c, host, nil, u.Fingerprint)
}

// disguisePoolTLS 用常见客户端的 ClientHello 完成握手，避免暴露 Go TLS 的默认特征。
// 证书校验策略与默认路径一致：无指纹时用系统根和主机名，有指纹时固定叶证书。
func disguisePoolTLS(ctx context.Context, c net.Conn, host string, u config.Upstream) (net.Conn, error) {
	profile, ok := tlsProfiles[strings.ToLower(u.TlsProfile)]
	if !ok {
		c.Close()
		return nil, fmt.Errorf("unknown TLS profile %q", u.TlsProfile)
	}
	cfg := &utls.Config{ServerName: host, MinVersion: utls.VersionTLS12, VerifyConnection: func(cs utls.ConnectionState) error {
		// A ClientHello preset can replace MinVersion. Enforce the floor on the negotiated version as well.
		if cs.Version < utls.VersionTLS12 {
			return errors.New("upstream must support TLS 1.2 or newer")
		}
		return nil
	}}
	if u.Fingerprint != "" {
		want, err := hex.DecodeString(u.Fingerprint)
		if err != nil || len(want) != sha256.Size {
			c.Close()
			return nil, errors.New("invalid pool certificate pin")
		}
		cfg.InsecureSkipVerify = true
		cfg.VerifyPeerCertificate = func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("pool sent no certificate")
			}
			got := sha256.Sum256(rawCerts[0])
			if subtle.ConstantTimeCompare(want, got[:]) != 1 {
				return errors.New("pool certificate pin mismatch")
			}
			if leaf, err := x509.ParseCertificate(rawCerts[0]); err != nil {
				return err
			} else if now := time.Now(); now.Before(leaf.NotBefore) || now.After(leaf.NotAfter) {
				return errors.New("pool certificate not valid now")
			}
			return nil
		}
	}
	t := utls.UClient(c, cfg, profile)
	if err := t.HandshakeContext(ctx); err != nil {
		c.Close()
		return nil, err
	}
	return t, nil
}

func verifyPoolTLS(ctx context.Context, c net.Conn, host string, roots *x509.CertPool, pin string) (net.Conn, error) {
	cfg := &tls.Config{ServerName: host, RootCAs: roots, MinVersion: tls.VersionTLS12}
	if pin != "" {
		want, err := hex.DecodeString(pin)
		if err != nil || len(want) != sha256.Size {
			c.Close()
			return nil, errors.New("invalid pool certificate pin")
		}
		// The configured endpoint's exact leaf is the identity for self-signed pools.
		cfg.InsecureSkipVerify = true
		cfg.VerifyConnection = func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("pool sent no certificate")
			}
			leaf := cs.PeerCertificates[0]
			got := sha256.Sum256(leaf.Raw)
			now := time.Now()
			if subtle.ConstantTimeCompare(want, got[:]) != 1 || now.Before(leaf.NotBefore) || now.After(leaf.NotAfter) {
				return errors.New("pool certificate pin or validity mismatch")
			}
			return nil
		}
	}
	t := tls.Client(c, cfg)
	if err := t.HandshakeContext(ctx); err != nil {
		c.Close()
		return nil, err
	}
	return t, nil
}
