package airpipe

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

type NodeID [16]byte

func (id NodeID) Hex() string {
	return hex.EncodeToString(id[:])
}

func (id NodeID) IsZero() bool {
	return id == NodeID{}
}

func NodeIDFromPublicKey(pub ed25519.PublicKey) NodeID {
	sum := sha256.Sum256(pub)
	var id NodeID
	copy(id[:], sum[:16])
	return id
}

type Identity struct {
	ID          NodeID
	PublicKey   ed25519.PublicKey
	PrivateKey  ed25519.PrivateKey
	Certificate tls.Certificate
}

const seedFileName = "node.ed25519"

func LoadIdentity(dir string) (*Identity, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("airpipe: mkdir identity: %w", err)
	}
	seedPath := filepath.Join(dir, seedFileName)
	var priv ed25519.PrivateKey
	if raw, err := os.ReadFile(seedPath); err == nil && len(raw) == ed25519.SeedSize {
		priv = ed25519.NewKeyFromSeed(raw)
	} else {
		seed := make([]byte, ed25519.SeedSize)
		if _, err := rand.Read(seed); err != nil {
			return nil, err
		}
		if err := os.WriteFile(seedPath, seed, 0o600); err != nil {
			return nil, err
		}
		priv = ed25519.NewKeyFromSeed(seed)
	}
	return identityFromKey(priv)
}

func NewEphemeralIdentity() (*Identity, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return identityFromKey(priv)
}

func identityFromKey(priv ed25519.PrivateKey) (*Identity, error) {
	pub := priv.Public().(ed25519.PublicKey)
	nodeID := NodeIDFromPublicKey(pub)
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	tpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: nodeID.Hex()},
		NotBefore:    time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:     time.Date(2126, 1, 1, 0, 0, 0, 0, time.UTC),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, pub, priv)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &Identity{
		ID:         nodeID,
		PublicKey:  pub,
		PrivateKey: priv,
		Certificate: tls.Certificate{
			Certificate: [][]byte{der},
			PrivateKey:  priv,
			Leaf:        leaf,
		},
	}, nil
}

func (id *Identity) ServerTLSConfig() *tls.Config {
	return &tls.Config{
		Certificates: []tls.Certificate{id.Certificate},
		ClientAuth:   tls.RequireAnyClientCert,
		MinVersion:   tls.VersionTLS13,
		MaxVersion:   tls.VersionTLS13,
		NextProtos:   []string{"airpipe/1"},
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			_, err := verifyEd25519Cert(raw)
			return err
		},
	}
}

func (id *Identity) ClientTLSConfig() *tls.Config {
	return &tls.Config{
		Certificates:       []tls.Certificate{id.Certificate},
		InsecureSkipVerify: true,
		MinVersion:         tls.VersionTLS13,
		MaxVersion:         tls.VersionTLS13,
		NextProtos:         []string{"airpipe/1"},
		GetClientCertificate: func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
			return &id.Certificate, nil
		},
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			_, err := verifyEd25519Cert(raw)
			return err
		},
	}
}

func PeerNodeIDFromTLS(state tls.ConnectionState) (NodeID, error) {
	if len(state.PeerCertificates) == 0 {
		return NodeID{}, errors.New("airpipe: missing peer certificate")
	}
	pub, ok := state.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	if !ok || len(pub) != ed25519.PublicKeySize {
		return NodeID{}, errors.New("airpipe: peer certificate is not Ed25519")
	}
	return NodeIDFromPublicKey(pub), nil
}

func verifyEd25519Cert(raw [][]byte) (NodeID, error) {
	if len(raw) == 0 {
		return NodeID{}, errors.New("airpipe: peer presented no certificate")
	}
	cert, err := x509.ParseCertificate(raw[0])
	if err != nil {
		return NodeID{}, err
	}
	pub, ok := cert.PublicKey.(ed25519.PublicKey)
	if !ok || len(pub) != ed25519.PublicKeySize {
		return NodeID{}, errors.New("airpipe: invalid Ed25519 public key")
	}
	now := time.Now()
	if now.Before(cert.NotBefore) || now.After(cert.NotAfter) {
		return NodeID{}, errors.New("airpipe: peer certificate out of validity window")
	}
	if err := cert.CheckSignature(cert.SignatureAlgorithm, cert.RawTBSCertificate, cert.Signature); err != nil {
		return NodeID{}, fmt.Errorf("airpipe: invalid self-signature: %w", err)
	}
	return NodeIDFromPublicKey(pub), nil
}
