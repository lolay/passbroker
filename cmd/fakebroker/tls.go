// Copyright 2026 The passbroker Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	caFile = "fake-ca.pem"
	// certLife is how long one start's certificate is good: longer than a fake
	// is likely to run.
	certLife = 30 * 24 * time.Hour
)

// certificateNames are what a certificate must name for a broker listening on
// host: localhost, every address it listens on, and extra.
func certificateNames(host, resolved string, extra []string, interfaces func() ([]net.Addr, error)) ([]string, error) {
	names := []string{"localhost"}
	ip := net.ParseIP(host)
	if host == "" || (ip != nil && ip.IsUnspecified()) {
		addresses, err := interfaces()
		if err != nil {
			return nil, fmt.Errorf("list this machine's addresses: %w", err)
		}
		for _, a := range addresses {
			// A link-local address needs a zone, which no URL a client takes has.
			if n, ok := a.(*net.IPNet); ok && !n.IP.IsLinkLocalUnicast() {
				names = append(names, n.IP.String())
			}
		}
	} else {
		names = append(names, host, resolved)
	}
	names = append(names, extra...)
	var unique []string
	for _, n := range names {
		if n = strings.ToLower(n); n != "" && !slices.Contains(unique, n) {
			unique = append(unique, n)
		}
	}
	return unique, nil
}

// certificate makes a server certificate naming names, under a CA made for it.
// It returns the CA's PEM. The CA's key is dropped here, so trusting the CA
// trusts this one server certificate and nothing that could be signed later.
func certificate(names []string, now time.Time) (server tls.Certificate, caPEM []byte, err error) {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return server, nil, fmt.Errorf("make the CA's key: %w", err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return server, nil, fmt.Errorf("make the server's key: %w", err)
	}
	template := func(name string) (*x509.Certificate, error) {
		serial, failed := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
		if failed != nil {
			return nil, fmt.Errorf("make a serial number: %w", failed)
		}
		return &x509.Certificate{
			SerialNumber: serial, Subject: pkix.Name{CommonName: name},
			NotBefore: now.Add(-time.Hour), NotAfter: now.Add(certLife), BasicConstraintsValid: true,
		}, nil
	}
	ca, err := template("passbroker fake broker CA")
	if err != nil {
		return server, nil, err
	}
	ca.IsCA, ca.MaxPathLenZero, ca.KeyUsage = true, true, x509.KeyUsageCertSign
	leaf, err := template("passbroker fake broker")
	if err != nil {
		return server, nil, err
	}
	leaf.KeyUsage, leaf.ExtKeyUsage = x509.KeyUsageDigitalSignature, []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	for _, n := range names {
		if ip := net.ParseIP(n); ip != nil {
			leaf.IPAddresses = append(leaf.IPAddresses, ip)
		} else {
			leaf.DNSNames = append(leaf.DNSNames, n)
		}
	}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		return server, nil, fmt.Errorf("sign the CA: %w", err)
	}
	// The signed CA, not the template: only it has the Subject Key Id that the
	// leaf's Authority Key Id names, which strict clients require.
	signedCA, err := x509.ParseCertificate(caDER)
	if err != nil {
		return server, nil, fmt.Errorf("read the CA back: %w", err)
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, signedCA, &key.PublicKey, caKey)
	if err != nil {
		return server, nil, fmt.Errorf("sign the certificate: %w", err)
	}
	server = tls.Certificate{Certificate: [][]byte{leafDER, caDER}, PrivateKey: key}
	return server, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), nil
}

// writeCA puts the CA where a client is told to find it, and returns the path.
func writeCA(dir string, pemBytes []byte) (string, error) {
	if dir == "" {
		cache, err := os.UserCacheDir()
		if err != nil {
			return "", fmt.Errorf("find the cache directory; set --dir: %w", err)
		}
		dir = filepath.Join(cache, "passbroker-fake")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("resolve --dir: %w", err)
	}
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("make %s: %w", dir, err)
	}
	path := filepath.Join(dir, caFile)
	if err = os.WriteFile(path, pemBytes, 0o600); err != nil {
		return "", fmt.Errorf("write %s: %w", path, err)
	}
	return path, nil
}
