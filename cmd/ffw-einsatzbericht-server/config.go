package main

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
)

func origin(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Path != "" || strings.ContainsAny(raw, "?#") {
		return "", errors.New("FFW_ORIGIN must be an origin without path, credentials, query or fragment")
	}
	host := u.Hostname()
	if u.Scheme != "https" && !(u.Scheme == "http" && (host == "localhost" || net.ParseIP(host).IsLoopback())) {
		return "", errors.New("FFW_ORIGIN requires HTTPS except for loopback development")
	}
	if port := u.Port(); port != "" {
		if n, e := strconv.ParseUint(port, 10, 16); e != nil || n == 0 {
			return "", errors.New("invalid FFW_ORIGIN port")
		}
	}
	if strings.HasSuffix(u.Host, ":") {
		return "", errors.New("empty FFW_ORIGIN port")
	}
	return u.String(), nil
}

func listen(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		return errors.New("FFW_LISTEN must use a loopback IP and an explicit port")
	}
	if n, e := strconv.ParseUint(port, 10, 16); e != nil || n == 0 {
		return errors.New("FFW_LISTEN has an invalid port")
	}
	return nil
}

func readKey(path string) ([]byte, error) {
	if path == "" {
		return nil, errors.New("FFW_TOTP_KEY_FILE is required")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open TOTP key file: %w", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat TOTP key file: %w", err)
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0037 != 0 {
		return nil, errors.New("TOTP key file must be regular and have permissions no broader than 0640")
	}
	b, err := io.ReadAll(io.LimitReader(f, 129))
	if err != nil {
		return nil, fmt.Errorf("read TOTP key file: %w", err)
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(b) > 128 || len(key) != 32 {
		return nil, errors.New("TOTP key file must contain one base64-encoded 32-byte key")
	}
	return key, nil
}

func keygen(out io.Writer) error {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return err
	}
	_, err := fmt.Fprintln(out, base64.StdEncoding.EncodeToString(key))
	return err
}
