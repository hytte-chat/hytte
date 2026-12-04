// Package certs provides the server certificate for --tls: a user-supplied
// pair, an automatically generated self-signed one, or one from Let's Encrypt.
package certs

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"log"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	selfSignedValidity = 365 * 24 * time.Hour
	// renewBefore is how long before expiry a certificate gets replaced.
	renewBefore = 30 * 24 * time.Hour
)

// SelfSigned returns a self-signed certificate stored in dir, generating a
// new one when none exists, it is about to expire, or it doesn't cover
// bindIP. Keeping it across restarts means browsers only ask once to trust it.
func SelfSigned(dir, bindIP string) (tls.Certificate, error) {
	certFile := filepath.Join(dir, "selfsigned.crt")
	keyFile := filepath.Join(dir, "selfsigned.key")

	if c, err := tls.LoadX509KeyPair(certFile, keyFile); err == nil && selfSignedUsable(c.Leaf, bindIP) {
		logFingerprint("self-signed", c.Leaf)
		return c, nil
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return tls.Certificate{}, err
	}
	certPEM, keyPEM, err := generateSelfSigned(bindIP)
	if err != nil {
		return tls.Certificate{}, err
	}
	if err := writeSecretFile(keyFile, keyPEM); err != nil {
		return tls.Certificate{}, err
	}
	if err := os.WriteFile(certFile, certPEM, 0o644); err != nil {
		return tls.Certificate{}, err
	}
	c, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, err
	}
	log.Printf("Generated self-signed certificate %s", certFile)
	logFingerprint("self-signed", c.Leaf)
	return c, nil
}

// writeSecretFile writes a TLS private key atomically with mode 0600,
// tightening any pre-existing file (I-9).
func writeSecretFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".key-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return os.Chmod(path, 0o600)
}

// LoadPair loads a user-supplied certificate and key.
func LoadPair(certFile, keyFile string) (tls.Certificate, error) {
	c, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return tls.Certificate{}, err
	}
	if time.Now().After(c.Leaf.NotAfter) {
		log.Printf("Warning: certificate %s expired on %s", certFile, c.Leaf.NotAfter.Format(time.DateOnly))
	}
	logFingerprint("certificate", c.Leaf)
	return c, nil
}

func selfSignedUsable(leaf *x509.Certificate, bindIP string) bool {
	if leaf == nil || time.Until(leaf.NotAfter) < renewBefore {
		return false
	}
	ip := net.ParseIP(bindIP)
	if ip == nil || ip.IsUnspecified() {
		return true
	}
	return slices.ContainsFunc(leaf.IPAddresses, ip.Equal)
}

func generateSelfSigned(bindIP string) (certPEM, keyPEM []byte, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, nil, err
	}

	dnsNames := []string{"localhost"}
	if h, err := os.Hostname(); err == nil && h != "" && h != "localhost" {
		dnsNames = append(dnsNames, h)
	}
	ips := []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
				ips = append(ips, n.IP)
			}
		}
	}
	if ip := net.ParseIP(bindIP); ip != nil && !ip.IsUnspecified() && !slices.ContainsFunc(ips, ip.Equal) {
		ips = append(ips, ip)
	}

	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "hytte (self-signed)", Organization: []string{"hytte"}},
		DNSNames:              dnsNames,
		IPAddresses:           ips,
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(selfSignedValidity),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), nil
}

// logFingerprint prints the SHA-256 fingerprint so users can check the one
// their browser shows when it warns about a self-signed certificate.
func logFingerprint(kind string, leaf *x509.Certificate) {
	if leaf == nil {
		return
	}
	sum := sha256.Sum256(leaf.Raw)
	hex := make([]string, len(sum))
	for i, b := range sum {
		hex[i] = fmt.Sprintf("%02X", b)
	}
	log.Printf("TLS %s SHA-256 fingerprint: %s (valid until %s)",
		kind, strings.Join(hex, ":"), leaf.NotAfter.Format(time.DateOnly))
}
