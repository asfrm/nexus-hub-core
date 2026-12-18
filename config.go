package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

func config() (string, string, error) {
	key, file := os.Getenv("NEXUS_API_KEY"), os.Getenv("NEXUS_API_KEY_FILE")
	if file != "" {
		if key != "" {
			return "", "", fmt.Errorf("configure only one API key source")
		}
		b, e := os.ReadFile(file)
		if e != nil {
			return "", "", e
		}
		key = strings.TrimRight(string(b), "\r\n")
	}
	if len(key) < 16 || strings.TrimSpace(key) != key || strings.ContainsAny(key, "\r\n") {
		return "", "", fmt.Errorf("provide at least 16 characters via NEXUS_API_KEY or NEXUS_API_KEY_FILE without surrounding whitespace")
	}
	addr := os.Getenv("NEXUS_LISTEN")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	host, port, e := net.SplitHostPort(addr)
	n, err := strconv.Atoi(port)
	if e != nil || err != nil || n < 1 || n > 65535 || host == "" || (net.ParseIP(host) == nil && host != "localhost") {
		return "", "", fmt.Errorf("NEXUS_LISTEN requires an explicit IP or localhost and port 1-65535")
	}
	return key, addr, nil
}

func healthcheck(addr, key string) error {
	host, port, _ := net.SplitHostPort(addr)
	if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		if ip.To4() != nil {
			host = "127.0.0.1"
		} else {
			host = "::1"
		}
	}
	req, err := http.NewRequest("GET", "http://"+net.JoinHostPort(host, port)+"/api/health", nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Api-Key", key)
	client := http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("health check failed: HTTP %d", resp.StatusCode)
	}
	return nil
}
