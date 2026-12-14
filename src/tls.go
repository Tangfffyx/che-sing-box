package main

// 自签证书、Reality 密钥对、伪装域名挑选

import (
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"math/big"
	mrand "math/rand/v2"
	"net"
	"os"
	"time"
)

var tlsDomains = []string{
	"assets.adobedtm.com", "lpcdn.lpsnmedia.net", "s.go-mpulse.net", "d0.m.awsstatic.com",
	"a0.awsstatic.com", "devblogs.microsoft.com", "ds-aksb-a.akamaihd.net", "tag.demandbase.com",
	"electronics.sony.com", "tag-logger.demandbase.com", "d3agakyjgjv5i8.cloudfront.net",
	"ms-python.gallerycdn.vsassets.io", "img-prod-cms-rt-microsoft-com.akamaized.net", "cdn.bizible.com",
	"store-images.s-microsoft.com", "catalog.gamepass.com", "www.nvidia.com", "mscom.demdex.net",
	"drivers.amd.com", "azure.microsoft.com", "downloadmirror.intel.com",
	"prod.us-east-1.ui.gcr-chat.marketing.aws.dev", "r.bing.com", "www.intel.com",
	"ms-vscode.gallerycdn.vsassets.io", "rum.hlx.page", "www.tesla.com", "ts2.tc.mm.bing.net",
	"res-1.cdn.office.net", "cdn-dynmedia-1.microsoft.com",
}

// randomDomain 自签证书协议无需真实握手，随机挑一个主流大厂域名
func randomDomain() string { return tlsDomains[mrand.IntN(len(tlsDomains))] }

// pickRealityDomain Reality 专用：随机抽 8 个候选域名并行做真实 TLS 握手，挑最快的
func pickRealityDomain() (string, int, error) {
	idx := mrand.Perm(len(tlsDomains))[:8]
	type res struct {
		d  string
		ms int
	}
	ch := make(chan res, len(idx))
	for _, i := range idx {
		go func(d string) {
			start := time.Now()
			dialer := &net.Dialer{Timeout: time.Second}
			conn, err := tls.DialWithDialer(dialer, "tcp", d+":443", &tls.Config{ServerName: d, MinVersion: tls.VersionTLS13})
			if err != nil {
				ch <- res{}
				return
			}
			conn.Close()
			ch <- res{d, int(time.Since(start).Milliseconds())}
		}(tlsDomains[i])
	}
	best := res{ms: 1 << 30}
	for range idx {
		if r := <-ch; r.d != "" && r.ms < best.ms {
			best = r
		}
	}
	if best.d == "" {
		return "", 0, errors.New("测速全部失败")
	}
	return best.d, best.ms, nil
}

// writeSelfSigned 生成自签证书（ECDSA P-256，有效期 100 年）
func writeSelfSigned(cn, crtPath, keyPath string) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	tpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: cn},
		DNSNames:              []string{cn},
		NotBefore:             time.Now().Add(-24 * time.Hour),
		NotAfter:              time.Now().AddDate(100, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(pathCerts(), 0o700); err != nil {
		return err
	}
	if err := writeFileAtomic(crtPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		return err
	}
	return writeFileAtomic(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600)
}

// ensureCerts 给需要自签证书的节点补齐证书文件（缺了才生成）
func ensureCerts(s *State) error {
	for _, n := range s.Nodes {
		if p := protoByName(n.Proto); p == nil || !p.TLS {
			continue
		}
		crt, key := certPath(n.ID)
		if fileExists(crt) && fileExists(key) {
			continue
		}
		if err := writeSelfSigned(n.SNI, crt, key); err != nil {
			return err
		}
	}
	return nil
}

// ---------- Reality 密钥 ----------

func realityKeypair() (string, string) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	enc := base64.RawURLEncoding
	return enc.EncodeToString(k.Bytes()), enc.EncodeToString(k.PublicKey().Bytes())
}

// realityPublicFrom 由私钥算出公钥（用户手填私钥时不用再填公钥）
func realityPublicFrom(priv string) (string, error) {
	b, err := base64.RawURLEncoding.DecodeString(priv)
	if err != nil || len(b) != 32 {
		return "", errors.New("私钥格式不对")
	}
	k, err := ecdh.X25519().NewPrivateKey(b)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(k.PublicKey().Bytes()), nil
}
