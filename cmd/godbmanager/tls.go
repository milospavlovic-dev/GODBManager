package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// ensureSelfSigned returns cert and key paths in dir/tls, creating a
// self-signed certificate for this host on first use and again when the one
// it made is about to expire. Any other certificate there is left alone. When
// a new one cannot be made in place of the old, it returns the old one and
// the error.
func ensureSelfSigned(dir string, now time.Time) (certFile, keyFile string, created bool, err error) {
	tdir := filepath.Join(dir, "tls")
	certFile, keyFile = filepath.Join(tdir, "cert.pem"), filepath.Join(tdir, "key.pem")
	if _, err := os.Stat(certFile); err == nil {
		if _, err := os.Stat(keyFile); err == nil {
			if !needsRenewal(certFile, now) {
				return certFile, keyFile, false, nil
			}
			// With the same key only one file changes, so the two always match.
			key, err := readKey(keyFile)
			if err == nil {
				err = writeSelfSigned(certFile, key, now)
			}
			return certFile, keyFile, err == nil, err
		}
	}
	if err := os.MkdirAll(tdir, 0o700); err != nil {
		return "", "", false, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", false, err
	}
	kb, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return "", "", false, err
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kb}), 0o600); err != nil {
		return "", "", false, err
	}
	if err := writeSelfSigned(certFile, key, now); err != nil {
		return "", "", false, err
	}
	return certFile, keyFile, true, nil
}

func readKey(file string) (*ecdsa.PrivateKey, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(b)
	if block == nil {
		return nil, fmt.Errorf("%s is not a PEM file", file)
	}
	return x509.ParseECPrivateKey(block.Bytes)
}

// writeSelfSigned makes a certificate for this host and puts it in the file.
func writeSelfSigned(certFile string, key *ecdsa.PrivateKey, now time.Time) error {
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 120))
	host, _ := os.Hostname()
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "GODBManager " + host, Organization: []string{selfSignedOrg}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(2, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{"localhost"},
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1), net.IPv6loopback},
	}
	if host != "" {
		tmpl.DNSNames = append(tmpl.DNSNames, host)
	}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && !n.IP.IsLinkLocalUnicast() {
				tmpl.IPAddresses = append(tmpl.IPAddresses, n.IP)
			}
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	tmp := certFile + ".new"
	defer os.Remove(tmp)
	if err := os.WriteFile(tmp, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, certFile)
}

const (
	selfSignedOrg = "GODBManager (self-signed)"
	renewBefore   = 60 * 24 * time.Hour
)

// needsRenewal says whether the file has a certificate made by
// ensureSelfSigned that expires soon.
func needsRenewal(certFile string, now time.Time) bool {
	b, err := os.ReadFile(certFile)
	if err != nil {
		return false
	}
	block, _ := pem.Decode(b)
	if block == nil {
		return false
	}
	c, err := x509.ParseCertificate(block.Bytes)
	return err == nil && slices.Contains(c.Subject.Organization, selfSignedOrg) && now.Add(renewBefore).After(c.NotAfter)
}

func checkPair(cert, key string) error {
	if (cert == "") != (key == "") {
		return errors.New("give both -tls-cert and -tls-key")
	}
	for _, f := range []string{cert, key} {
		if f == "" {
			continue
		}
		if _, err := os.Stat(f); err != nil {
			return fmt.Errorf("TLS file: %w", err)
		}
	}
	return nil
}
