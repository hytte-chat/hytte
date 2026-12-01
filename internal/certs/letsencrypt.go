package certs

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/go-acme/lego/v4/certcrypto"
	"github.com/go-acme/lego/v4/certificate"
	"github.com/go-acme/lego/v4/challenge/http01"
	"github.com/go-acme/lego/v4/challenge/tlsalpn01"
	"github.com/go-acme/lego/v4/lego"
	"github.com/go-acme/lego/v4/registration"
)

// LetsEncryptConfig configures certificates from Let's Encrypt.
type LetsEncryptConfig struct {
	Dir      string   // where the account key and certificate are kept
	Email    string   // optional ACME account contact
	Domains  []string // names on the certificate; they must resolve to this host
	HTTPPort int      // public port 80 must reach this for the HTTP-01 challenge
	TLSPort  int      // public port 443 must reach this for the TLS-ALPN-01 challenge
	Staging  bool     // use the staging CA (untrusted certs, generous rate limits)
	// ServerPort is hytte's own port. Once hytte is listening, renewals skip
	// the challenge whose port it occupies.
	ServerPort int
}

// LetsEncrypt holds a Let's Encrypt certificate and renews it in the
// background while the server runs.
type LetsEncrypt struct {
	cfg LetsEncryptConfig

	mu   sync.RWMutex
	cert *tls.Certificate
}

// NewLetsEncrypt returns a manager holding a valid certificate for
// cfg.Domains: the cached one when it still has more than 30 days left,
// otherwise a freshly issued one.
func NewLetsEncrypt(cfg LetsEncryptConfig) (*LetsEncrypt, error) {
	if len(cfg.Domains) == 0 {
		return nil, errors.New("--lets-encrypt needs --le-domains")
	}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return nil, err
	}
	m := &LetsEncrypt{cfg: cfg}
	if c, err := tls.LoadX509KeyPair(m.certFile(), m.keyFile()); err == nil && m.covers(c.Leaf) {
		if time.Until(c.Leaf.NotAfter) > renewBefore {
			log.Printf("Using cached Let's Encrypt certificate for %v", cfg.Domains)
			logFingerprint("Let's Encrypt", c.Leaf)
			m.cert = &c
			return m, nil
		}
	}
	if err := m.obtain(false); err != nil {
		return nil, err
	}
	return m, nil
}

// GetCertificate is a tls.Config.GetCertificate callback serving the
// current certificate, so renewals take effect without a restart.
func (m *LetsEncrypt) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cert, nil
}

// RenewLoop checks twice a day and renews the certificate once it is within
// 30 days of expiry (or a third of its lifetime, for short-lived certs).
func (m *LetsEncrypt) RenewLoop() {
	for range time.Tick(12 * time.Hour) {
		m.mu.RLock()
		leaf := m.cert.Leaf
		m.mu.RUnlock()
		if time.Until(leaf.NotAfter) > min(renewBefore, leaf.NotAfter.Sub(leaf.NotBefore)/3) {
			continue
		}
		if err := m.obtain(true); err != nil {
			log.Printf("Let's Encrypt renewal failed (will retry; current certificate expires %s): %v",
				leaf.NotAfter.Format(time.DateOnly), err)
		}
	}
}

func (m *LetsEncrypt) certFile() string { return filepath.Join(m.cfg.Dir, "cert.pem") }
func (m *LetsEncrypt) keyFile() string  { return filepath.Join(m.cfg.Dir, "key.pem") }

func (m *LetsEncrypt) covers(leaf *x509.Certificate) bool {
	if leaf == nil {
		return false
	}
	for _, d := range m.cfg.Domains {
		if leaf.VerifyHostname(d) != nil {
			return false
		}
	}
	return true
}

// obtain requests a new certificate. running means hytte is already
// listening, so a challenge sharing its port cannot be served.
func (m *LetsEncrypt) obtain(running bool) error {
	key, err := m.accountKey()
	if err != nil {
		return fmt.Errorf("account key: %w", err)
	}
	user := &acmeUser{email: m.cfg.Email, key: key}
	conf := lego.NewConfig(user)
	conf.Certificate.KeyType = certcrypto.EC256
	if m.cfg.Staging {
		conf.CADirURL = lego.LEDirectoryStaging
	}
	client, err := lego.NewClient(conf)
	if err != nil {
		return fmt.Errorf("ACME client: %w", err)
	}

	challenges := 0
	if !running || m.cfg.HTTPPort != m.cfg.ServerPort {
		if err := client.Challenge.SetHTTP01Provider(http01.NewProviderServer("", strconv.Itoa(m.cfg.HTTPPort))); err != nil {
			return err
		}
		challenges++
	}
	if !running || m.cfg.TLSPort != m.cfg.ServerPort {
		if err := client.Challenge.SetTLSALPN01Provider(tlsalpn01.NewProviderServer("", strconv.Itoa(m.cfg.TLSPort))); err != nil {
			return err
		}
		challenges++
	}
	if challenges == 0 {
		return errors.New("no challenge port is free while hytte is running")
	}

	// Reuse the account tied to the stored key; register only the first time.
	if user.reg, err = client.Registration.ResolveAccountByKey(); err != nil {
		if user.reg, err = client.Registration.Register(registration.RegisterOptions{TermsOfServiceAgreed: true}); err != nil {
			return fmt.Errorf("registering ACME account: %w", err)
		}
	}

	log.Printf("Requesting Let's Encrypt certificate for %v (challenges on ports %d/%d)...",
		m.cfg.Domains, m.cfg.HTTPPort, m.cfg.TLSPort)
	res, err := client.Certificate.Obtain(certificate.ObtainRequest{Domains: m.cfg.Domains, Bundle: true})
	if err != nil {
		return fmt.Errorf("obtaining certificate: %w", err)
	}
	c, err := tls.X509KeyPair(res.Certificate, res.PrivateKey)
	if err != nil {
		return err
	}
	if err := os.WriteFile(m.keyFile(), res.PrivateKey, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(m.certFile(), res.Certificate, 0o644); err != nil {
		return err
	}
	m.mu.Lock()
	m.cert = &c
	m.mu.Unlock()
	log.Printf("Obtained Let's Encrypt certificate (%s)", m.certFile())
	logFingerprint("Let's Encrypt", c.Leaf)
	return nil
}

// accountKey loads the ACME account key, creating it on first use. Keeping
// it avoids registering a new account (and its rate limit) on every start.
func (m *LetsEncrypt) accountKey() (crypto.PrivateKey, error) {
	path := filepath.Join(m.cfg.Dir, "account.key")
	if data, err := os.ReadFile(path); err == nil {
		block, _ := pem.Decode(data)
		if block == nil {
			return nil, fmt.Errorf("%s: no PEM data", path)
		}
		return x509.ParseECPrivateKey(block.Bytes)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		return nil, err
	}
	return key, nil
}

type acmeUser struct {
	email string
	key   crypto.PrivateKey
	reg   *registration.Resource
}

func (u *acmeUser) GetEmail() string                        { return u.email }
func (u *acmeUser) GetRegistration() *registration.Resource { return u.reg }
func (u *acmeUser) GetPrivateKey() crypto.PrivateKey        { return u.key }
