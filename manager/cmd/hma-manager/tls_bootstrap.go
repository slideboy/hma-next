package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	localTLSBundleName = "hma-next-local-server.pem"
	localTLSPublicName = "hma-next-local-server.crt"
	localTLSLockName   = ".hma-next-tls.lock"
)

// prepareServeTLS keeps externally provisioned TLS identities untouched. Only
// when neither server PEM exists does it create/reuse a local, self-signed
// server identity. The key and certificate share ONE atomic file so a crash
// cannot leave a half-generated pair. No CA signing key is stored in Docker.
// This local certificate is not publicly trusted; see deployment documentation.
func prepareServeTLS(certPath, keyPath, requestedHost string) (string, string, error) {
	if strings.TrimSpace(certPath) == "" || strings.TrimSpace(keyPath) == "" {
		return "", "", errors.New("TLS certificate and private key paths are required")
	}
	if requestedHost != "" {
		if err := validateTLSHost(requestedHost); err != nil {
			return "", "", err
		}
	}

	certPresent, err := regularFilePresent(certPath)
	if err != nil {
		return "", "", err
	}
	keyPresent, err := regularFilePresent(keyPath)
	if err != nil {
		return "", "", err
	}
	if certPresent && keyPresent {
		if _, err := tls.LoadX509KeyPair(certPath, keyPath); err != nil {
			return "", "", fmt.Errorf("invalid supplied TLS certificate/key: %w", err)
		}
		return certPath, keyPath, nil
	}
	if certPresent || keyPresent {
		return "", "", errors.New("TLS certificate/key is incomplete; refusing to replace an existing identity")
	}
	if filepath.Dir(certPath) != filepath.Dir(keyPath) {
		return "", "", errors.New("automatic local TLS requires certificate and key in the same directory")
	}

	directory := filepath.Dir(certPath)
	if err := os.MkdirAll(directory, 0700); err != nil {
		return "", "", fmt.Errorf("create TLS directory: %w", err)
	}
	// Use a cross-process file lock: concurrent starts on the same volume must
	// not generate two independent identities. A lock is released after a crash.
	lockPath := filepath.Join(directory, localTLSLockName)
	fd, err := unix.Open(lockPath, unix.O_CREAT|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if err != nil {
		return "", "", fmt.Errorf("lock local TLS directory: %w", err)
	}
	defer unix.Close(fd)
	if err := unix.Flock(fd, unix.LOCK_EX); err != nil {
		return "", "", fmt.Errorf("lock local TLS initialization: %w", err)
	}
	defer unix.Flock(fd, unix.LOCK_UN)

	// Recheck after obtaining the lock to avoid replacing another process's
	// already imported certificate.
	certPresent, err = regularFilePresent(certPath)
	if err != nil {
		return "", "", err
	}
	keyPresent, err = regularFilePresent(keyPath)
	if err != nil {
		return "", "", err
	}
	if certPresent && keyPresent {
		if _, err := tls.LoadX509KeyPair(certPath, keyPath); err != nil {
			return "", "", fmt.Errorf("invalid supplied TLS certificate/key: %w", err)
		}
		return certPath, keyPath, nil
	}
	if certPresent || keyPresent {
		return "", "", errors.New("TLS certificate/key is incomplete; refusing to replace an existing identity")
	}

	bundlePath := filepath.Join(directory, localTLSBundleName)
	publicPath := filepath.Join(directory, localTLSPublicName)
	bundlePresent, err := regularFilePresent(bundlePath)
	if err != nil {
		return "", "", err
	}
	if !bundlePresent {
		bundle, err := createLocalTLSBundle(requestedHost, time.Now())
		if err != nil {
			return "", "", err
		}
		if err := writeTLSFileAtomically(bundlePath, bundle, 0600); err != nil {
			return "", "", fmt.Errorf("persist local TLS identity: %w", err)
		}
	}
	bundle, err := os.ReadFile(bundlePath)
	if err != nil {
		return "", "", fmt.Errorf("read local TLS identity: %w", err)
	}
	pair, err := tls.X509KeyPair(bundle, bundle)
	if err != nil {
		return "", "", fmt.Errorf("invalid persistent local TLS identity (not overwritten): %w", err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return "", "", fmt.Errorf("parse local TLS certificate: %w", err)
	}
	now := time.Now()
	if now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
		return "", "", errors.New("local TLS certificate is expired or not yet valid; refusing silent replacement")
	}
	if err := leaf.VerifyHostname("localhost"); err != nil {
		return "", "", fmt.Errorf("local TLS certificate lacks localhost: %w", err)
	}
	if requestedHost != "" {
		if err := leaf.VerifyHostname(requestedHost); err != nil {
			return "", "", fmt.Errorf("persistent local TLS identity does not contain %q; refusing to silently rotate: %w", requestedHost, err)
		}
	}
	public, err := regularFilePresent(publicPath)
	if err != nil {
		return "", "", err
	}
	publicPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]})
	if public {
		existing, err := os.ReadFile(publicPath)
		if err != nil {
			return "", "", err
		}
		if !bytes.Equal(existing, publicPEM) {
			return "", "", errors.New("local TLS public certificate differs from private identity; refusing overwrite")
		}
	} else if err := writeTLSFileAtomically(publicPath, publicPEM, 0644); err != nil {
		return "", "", fmt.Errorf("persist public local TLS certificate: %w", err)
	}
	return bundlePath, bundlePath, nil
}

func regularFilePresent(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("TLS path must be a regular file, without symbolic links: %s", path)
	}
	return true, nil
}

func validateTLSHost(host string) error {
	if host == "" || host != strings.TrimSpace(host) || len(host) > 253 || strings.ContainsAny(host, "/\\:* \t\r\n") {
		return fmt.Errorf("invalid TLS host %q: use an IPv4/IPv6 address or DNS name without port", host)
	}
	if net.ParseIP(host) != nil {
		return nil
	}
	if strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return fmt.Errorf("invalid TLS DNS name %q", host)
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return fmt.Errorf("invalid TLS DNS name %q", host)
		}
		for _, char := range label {
			if !((char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || (char >= '0' && char <= '9') || char == '-') {
				return fmt.Errorf("invalid TLS DNS name %q", host)
			}
		}
	}
	return nil
}

func createLocalTLSBundle(requestedHost string, now time.Time) ([]byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("generate local TLS private key: %w", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, fmt.Errorf("generate TLS serial: %w", err)
	}
	cert := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "HMA Next Local Manager"},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.AddDate(5, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  false,
		DNSNames:              []string{"localhost", "hma-next-manager"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	if requestedHost != "" {
		if ip := net.ParseIP(requestedHost); ip != nil {
			cert.IPAddresses = append(cert.IPAddresses, ip)
		} else {
			cert.DNSNames = append(cert.DNSNames, requestedHost)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		return nil, fmt.Errorf("create local TLS certificate: %w", err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, fmt.Errorf("marshal local TLS key: %w", err)
	}
	bundle := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	bundle = append(bundle, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})...)
	return bundle, nil
}

func writeTLSFileAtomically(dest string, content []byte, mode os.FileMode) error {
	if present, err := regularFilePresent(dest); err != nil {
		return err
	} else if present {
		return fmt.Errorf("TLS file already exists: %s", dest)
	}
	file, err := os.CreateTemp(filepath.Dir(dest), ".hma-tls-stage-*")
	if err != nil {
		return err
	}
	tmp := file.Name()
	defer os.Remove(tmp)
	if err := file.Chmod(mode); err != nil {
		file.Close()
		return err
	}
	_, writeErr := file.Write(content)
	if writeErr == nil {
		writeErr = file.Sync()
	}
	closeErr := file.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	// Rename under the process lock: crash-safe, no partially written key.
	if err := os.Rename(tmp, dest); err != nil {
		return err
	}
	directory, err := os.Open(filepath.Dir(dest))
	if err != nil {
		return err
	}
	defer directory.Close()
	return directory.Sync()
}
