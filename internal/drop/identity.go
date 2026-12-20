package drop

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Identity struct {
	Certificate     tls.Certificate
	CertPEM         []byte
	KeyPEM          []byte
	Fingerprint     string
	HTTPFingerprint string
}

const (
	certFile  = "identity.crt"
	keyFile   = "identity.key"
	tokenFile = "identity.http"
)

func LoadIdentity(dir string) (*Identity, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("drop: creating identity dir: %w", err)
	}
	id := &Identity{}
	certPEM, certErr := os.ReadFile(filepath.Join(dir, certFile))
	keyPEM, keyErr := os.ReadFile(filepath.Join(dir, keyFile))
	if certErr == nil && keyErr == nil {
		pair, err := tls.X509KeyPair(certPEM, keyPEM)
		if err == nil && len(pair.Certificate) > 0 {
			id.Certificate, id.CertPEM, id.KeyPEM = pair, certPEM, keyPEM
			id.Fingerprint = FingerprintOf(pair.Certificate[0])
		}
	}
	if id.Fingerprint == "" {
		next, err := NewIdentity()
		if err != nil {
			return nil, err
		}
		*id = *next
		if err := os.WriteFile(filepath.Join(dir, certFile), id.CertPEM, 0o600); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(dir, keyFile), id.KeyPEM, 0o600); err != nil {
			return nil, err
		}
	}
	token, err := os.ReadFile(filepath.Join(dir, tokenFile))
	if saved := strings.TrimSpace(string(token)); err == nil && saved != "" {
		id.HTTPFingerprint = saved
	} else {
		if id.HTTPFingerprint == "" {
			id.HTTPFingerprint = NewID(32)
		}
		if err := os.WriteFile(filepath.Join(dir, tokenFile), []byte(id.HTTPFingerprint), 0o600); err != nil {
			return nil, err
		}
	}
	return id, nil
}

func NewIdentity() (*Identity, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	tpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "LocalSend User"},
		NotBefore:    time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:     time.Date(2126, 1, 1, 0, 0, 0, 0, time.UTC),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	return &Identity{
		Certificate:     pair,
		CertPEM:         certPEM,
		KeyPEM:          keyPEM,
		Fingerprint:     FingerprintOf(der),
		HTTPFingerprint: NewID(32),
	}, nil
}

func FingerprintOf(der []byte) string {
	sum := sha256.Sum256(der)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

func (id *Identity) ClaimedFingerprint(proto Protocol) string {
	if proto == ProtocolHTTPS {
		return id.Fingerprint
	}
	return id.HTTPFingerprint
}

func (id *Identity) ServerTLSConfig() *tls.Config {
	return &tls.Config{
		Certificates: []tls.Certificate{id.Certificate},
		ClientAuth:   tls.RequireAnyClientCert,
		MinVersion:   tls.VersionTLS12,
		NextProtos:   []string{"http/1.1"},
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 {
				return errors.New("drop: peer sent no client certificate")
			}
			return verifyPeerCertificate(raw[0], "")
		},
	}
}

func (id *Identity) ClientTLSConfig(pinnedFingerprint string) *tls.Config {
	return &tls.Config{
		Certificates:       []tls.Certificate{id.Certificate},
		InsecureSkipVerify: true,
		MinVersion:         tls.VersionTLS12,
		NextProtos:         []string{"http/1.1"},
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			return &id.Certificate, nil
		},
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if len(raw) == 0 {
				return errors.New("drop: peer presented no server certificate")
			}
			return verifyPeerCertificate(raw[0], pinnedFingerprint)
		},
	}
}

func verifyPeerCertificate(der []byte, pinned string) error {
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return fmt.Errorf("drop: invalid peer certificate: %w", err)
	}
	now := time.Now()
	if now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
		return errors.New("drop: peer certificate expired or not yet valid")
	}
	if pinned != "" {
		if !strings.EqualFold(FingerprintOf(der), strings.TrimSpace(pinned)) {
			return errors.New("drop: peer certificate fingerprint mismatch")
		}
		return nil
	}
	return cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature)
}
